package dbxfixture

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
)

// backend is the part of the Databricks API the fixture uses. *client
// implements it; tests use a fake.
type backend interface {
	getCatalog(ctx context.Context, name string) (*catalogInfo, error)
	listCatalogs(ctx context.Context) ([]catalogInfo, error)
	createCatalog(ctx context.Context, name, comment string) error
	setComment(ctx context.Context, name, comment string) error
	deleteCatalog(ctx context.Context, name string) error
	exec(ctx context.Context, catalog, schema, stmt string, onFail func()) ([][]*string, error)
}

// Fixture builds and manages Sakila catalogs in one Databricks workspace.
type Fixture struct {
	cfg    *Config
	be     backend
	stages *stages
	now    func() time.Time
	log    *slog.Logger

	// hash is the fixture hash of the embedded SQL files.
	hash string

	// lockDir holds the per-catalog lock files.
	lockDir string

	// lockTimeout bounds waiting for the lock, and waiting for another
	// process's build of the same catalog. It is at least the most a build
	// can take (buildTimeout, plus the client's submit and drain timeouts),
	// so a healthy slow build is waited for.
	lockTimeout time.Duration

	// abandonAfter is how old a build may be before it is considered
	// abandoned.
	abandonAfter time.Duration

	// pollEvery is how often a catalog that another process is building is
	// re-read.
	pollEvery time.Duration

	// buildTimeout bounds a build, from CREATE CATALOG to the complete
	// marker. With the client's submit and drain timeouts, a build ends
	// well before abandonAfter.
	buildTimeout time.Duration

	// sweepAge is how old a run catalog must be for the post-Ensure sweep to
	// delete it, and sweepTimeout bounds that sweep.
	sweepAge     time.Duration
	sweepTimeout time.Duration

	// parallelism is how many statements run at once.
	parallelism int
}

// New returns a Fixture for the workspace in cfg.
func New(cfg *Config) (*Fixture, error) {
	return newFixture(cfg, newClient(cfg, nil))
}

// newFixture returns a Fixture that uses be.
func newFixture(cfg *Config, be backend) (*Fixture, error) {
	st, err := loadStages()
	if err != nil {
		return nil, err
	}
	if len(st.expectedRows) == 0 {
		return nil, errz.Errorf("%s: no row counts: the data file was not generated", fileData)
	}
	hash, err := sakilaHash()
	if err != nil {
		return nil, err
	}
	return &Fixture{
		cfg:          cfg,
		be:           be,
		stages:       st,
		now:          time.Now,
		log:          slog.Default(),
		hash:         hash,
		lockDir:      os.TempDir(),
		lockTimeout:  10 * time.Minute,
		abandonAfter: 10 * time.Minute,
		pollEvery:    5 * time.Second,
		buildTimeout: 7 * time.Minute,
		sweepAge:     6 * time.Hour,
		sweepTimeout: time.Minute,
		parallelism:  8,
	}, nil
}

// CatalogName returns the catalog the fixture uses: the location's catalog
// query parameter if set, else this "go test" invocation's run catalog.
func (f *Fixture) CatalogName() string {
	if f.cfg.Catalog != "" {
		return f.cfg.Catalog
	}
	return RunCatalogName()
}

// ensureSem serializes Fixture.Ensure calls within the process. The lock
// file is per process (it records the PID), so it cannot order two callers
// in the same process: without ensureSem, a second caller could take a run
// catalog that the first is still building for an interrupted build. It is
// a channel, not a mutex, so that a waiting caller can give up when its ctx
// ends.
var ensureSem = make(chan struct{}, 1)

// Ensure returns the Sakila catalog and schema, building the catalog if it
// does not exist. If the catalog exists but is not the fixture's, was built
// from different Sakila SQL, or is an abandoned build, Ensure returns an
// error and changes nothing. If another process is building a pinned
// catalog, Ensure waits for it. A run catalog found mid-build is an error:
// only this host builds it, so its build failed or was interrupted.
//
// After a successful Ensure, run catalogs older than 6 hours are swept.
// Ensure is safe for concurrent use.
func (f *Fixture) Ensure(ctx context.Context) (catalog, schema string, err error) {
	name := f.CatalogName()
	if err = ValidateCatalogName(name); err != nil {
		return "", "", err
	}

	if err = f.ensureExclusive(ctx, name); err != nil {
		return "", "", err
	}

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.sweepTimeout)
	defer cancel()
	if _, serr := f.Sweep(sctx, f.sweepAge, name); serr != nil {
		f.log.Warn("Sweep fixture run catalogs", "error", serr)
	}
	return name, Schema, nil
}

// ensureExclusive runs ensureLocked holding ensureSem and the catalog's
// lock file.
func (f *Fixture) ensureExclusive(ctx context.Context, name string) error {
	select {
	case ensureSem <- struct{}{}:
	case <-ctx.Done():
		return errz.Err(ctx.Err())
	}
	defer func() { <-ensureSem }()

	lf, err := lockfile.New(filepath.Join(f.lockDir, "sq-test-dbx-"+name+".lock"))
	if err != nil {
		return err
	}
	if err = lf.Lock(ctx, f.lockTimeout); err != nil {
		return errz.Wrapf(err, "lock catalog {%s}", name)
	}
	err = f.ensureLocked(ctx, name)
	if uerr := lf.Unlock(); uerr != nil {
		f.log.Warn("Unlock fixture lock file", "catalog", name, "error", uerr)
	}
	return err
}

// ensureLocked implements Ensure's state machine, with the lock held.
func (f *Fixture) ensureLocked(ctx context.Context, name string) error {
	// Waiting for another process's build, including each catalog read, is
	// bounded by the lock timeout.
	wctx, cancel := context.WithTimeout(ctx, f.lockTimeout)
	defer cancel()
	createRaces := 0
	sawBuilding := false
	for {
		info, err := f.be.getCatalog(wctx, name)
		if err != nil {
			if sawBuilding && wctx.Err() != nil && ctx.Err() == nil {
				return errz.Errorf("catalog {%s} is still being built by another process after %s",
					name, f.lockTimeout)
			}
			return err
		}

		if info == nil {
			created, err := f.createAndBuild(ctx, name)
			if created {
				return err
			}
			// Another process created it between the read and the create:
			// read it again, once. A catalog that keeps reading as missing
			// but cannot be created is not visible to this token.
			if createRaces++; createRaces > 1 {
				return errz.Errorf("catalog {%s} exists but cannot be read", name)
			}
			continue
		}

		m := parseMarker(info.Comment)
		switch m.state {
		case markerComplete:
			if m.hash == f.hash {
				return nil
			}
			return errz.Errorf("catalog {%s} was built from different Sakila SQL: catalog hash %s, fixture hash %s",
				name, m.hash, f.hash)

		case markerBuilding:
			sawBuilding = true
			if f.buildAbandoned(info.CreatedAt, m.since) {
				// Report the time that decided it: the marker's, unless it is
				// in the future, when only created_at counts.
				at := m.since
				if at.After(f.now()) {
					at = info.CreatedAt
				}
				return errz.Errorf("catalog {%s} is an abandoned build: building since %s (%s ago)",
					name, at.Format(time.RFC3339), f.now().Sub(at).Round(time.Second))
			}
			if strings.HasPrefix(name, runCatalogPref) {
				// A run catalog is built only on this host, and this process
				// holds the host's lock: nobody is building it, so the build
				// failed or was interrupted.
				return errz.Errorf("catalog {%s}: build failed or was interrupted (building since %s)",
					name, m.since.Format(time.RFC3339))
			}
			select {
			case <-wctx.Done():
				if ctx.Err() != nil {
					return errz.Err(ctx.Err())
				}
				return errz.Errorf("catalog {%s} is still being built by another process after %s",
					name, f.lockTimeout)
			case <-time.After(f.pollEvery):
			}

		case markerNone:
			return errz.Errorf("catalog {%s} exists but is not a fixture catalog", name)
		}
	}
}

// createAndBuild creates catalog name with a building marker and builds it,
// all under the build deadline. It reports created false, with a nil error,
// if the catalog already exists. A failed build leaves the catalog marked as
// building, so that the other test processes of the invocation, which share
// a run catalog's name, fail fast on it instead of rebuilding it.
func (f *Fixture) createAndBuild(ctx context.Context, name string) (created bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, f.buildTimeout)
	defer cancel()

	comment := buildingComment(f.now())
	err = f.be.createCatalog(ctx, name, comment)
	if errors.Is(err, errCatalogExists) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	return true, f.build(ctx, name, comment)
}

// build runs the build stages in catalog name, which this process has just
// created with the building marker comment, then verifies it and marks it
// complete. On failure, it leaves the catalog marked as building.
func (f *Fixture) build(ctx context.Context, name, comment string) error {
	// The catalog must be the one this build created: its exact marker, and
	// a known creation time, which identifies it from here on.
	info, err := f.be.getCatalog(ctx, name)
	if err != nil {
		return err
	}
	if info == nil || info.Comment != comment || info.CreatedAt.IsZero() {
		return errz.Errorf("catalog {%s} was replaced or changed after it was created", name)
	}
	identity := info.CreatedAt

	if _, err = f.be.exec(ctx, name, "", "CREATE SCHEMA "+Schema, nil); err != nil {
		return errz.Wrapf(err, "catalog {%s}: create schema", name)
	}

	st := f.stages
	steps := []struct {
		run  func() error
		name string
	}{
		{name: "tables", run: func() error { return f.runParallel(ctx, name, st.tables) }},
		{name: "data", run: func() error { return f.runParallel(ctx, name, st.data) }},
		{name: "constraints", run: func() error { return f.runConstraints(ctx, name, st.constraints) }},
		{name: "views", run: func() error { return f.runParallel(ctx, name, st.views) }},
		{name: "verify", run: func() error { return f.verify(ctx, name, comment, identity) }},
	}
	for _, step := range steps {
		if err = step.run(); err != nil {
			return errz.Wrapf(err, "catalog {%s}: build %s", name, step.name)
		}
	}

	return f.markComplete(ctx, name)
}

// runParallel runs stmts in catalog name, f.parallelism at a time.
func (f *Fixture) runParallel(ctx context.Context, name string, stmts []stmt) error {
	groups := make([][]stmt, len(stmts))
	for i, s := range stmts {
		groups[i] = []stmt{s}
	}
	return f.runGroups(ctx, name, groups)
}

// runConstraints runs the constraint statements of each table one after
// another, and different tables in parallel: several ALTER TABLE statements
// on one Delta table at once can fail with concurrent metadata changes.
func (f *Fixture) runConstraints(ctx context.Context, name string, byTable map[string][]stmt) error {
	var groups [][]stmt
	for _, tbl := range slices.Sorted(maps.Keys(byTable)) {
		groups = append(groups, byTable[tbl])
	}
	return f.runGroups(ctx, name, groups)
}

// runGroups runs groups of statements in catalog name: a group's statements
// one after another, groups f.parallelism at a time. The first failure
// stops scheduling at once, before the failed statement's cleanup finishes,
// and cancels the statements still running. The returned error is the first
// failure, joined with any statement that could not be confirmed finished
// after it was canceled.
func (f *Fixture) runGroups(ctx context.Context, name string, groups [][]stmt) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(f.parallelism)
	sctx, stop := context.WithCancel(gctx)
	defer stop()

	// The cause is the error of the group that failed first: the one whose
	// fail hook ran first. Its siblings, stopped because of it, may return
	// their own errors before it does, so errgroup's first error is not
	// necessarily the cause.
	var (
		mu       sync.Mutex
		first    = -1
		errs     = make([]error, len(groups))
		cleanups []error
	)
	scheduled := 0
	for i, group := range groups {
		if sctx.Err() != nil {
			break
		}
		scheduled++
		fail := func() {
			mu.Lock()
			if first < 0 {
				first = i
			}
			mu.Unlock()
			stop()
		}
		g.Go(func() error {
			for _, s := range group {
				err := f.execStmt(sctx, name, s, fail)
				if err == nil {
					continue
				}
				mu.Lock()
				errs[i] = err
				if errors.Is(err, errCleanupFailed) {
					cleanups = append(cleanups, err)
				}
				mu.Unlock()
				return err
			}
			return nil
		})
	}

	err := g.Wait()
	if err == nil {
		if scheduled < len(groups) {
			// Stopped before any statement failed: ctx is done.
			return errz.Wrapf(sctx.Err(), "%d of %d statement groups not run",
				len(groups)-scheduled, len(groups))
		}
		return nil
	}
	cause := err
	if first >= 0 && errs[first] != nil {
		cause = errs[first]
	}
	out := []error{cause}
	for _, c := range cleanups {
		if c != cause { //nolint:errorlint // Identity: skip the error already first.
			out = append(out, c)
		}
	}
	return errors.Join(out...)
}

// execStmt runs s in catalog name. It submits nothing if ctx is done, and
// calls onFail as soon as s fails, before its cleanup.
func (f *Fixture) execStmt(ctx context.Context, name string, s stmt, onFail func()) error {
	if err := ctx.Err(); err != nil {
		return errz.Err(err)
	}
	if _, err := f.be.exec(ctx, name, Schema, s.SQL, onFail); err != nil {
		onFail()
		return errz.Wrapf(err, "%s", s)
	}
	return nil
}

// verify checks that every table has the row count the data file records,
// and that the catalog is still the one this build created, with its
// building marker.
func (f *Fixture) verify(ctx context.Context, name, comment string, identity time.Time) error {
	tables := slices.Sorted(maps.Keys(f.stages.expectedRows))
	parts := make([]string, len(tables))
	for i, tbl := range tables {
		parts[i] = "SELECT '" + tbl + "', count(*) FROM " + tbl
	}
	rows, err := f.be.exec(ctx, name, Schema, strings.Join(parts, " UNION ALL "), nil)
	if err != nil {
		return err
	}

	got := map[string]string{}
	for _, row := range rows {
		if len(row) == 2 && row[0] != nil && row[1] != nil {
			got[*row[0]] = *row[1]
		}
	}
	for _, tbl := range tables {
		want := f.stages.expectedRows[tbl]
		if got[tbl] != strconv.Itoa(want) {
			return errz.Errorf("table {%s} has %s rows, want %d", tbl, got[tbl], want)
		}
	}

	info, err := f.be.getCatalog(ctx, name)
	if err != nil {
		return err
	}
	if info == nil || !info.CreatedAt.Equal(identity) || info.Comment != comment {
		return errz.New("catalog was replaced or changed during the build")
	}
	return nil
}

// markComplete writes the complete marker. If the write fails, the catalog
// is re-read: a write that took effect despite the error is success.
func (f *Fixture) markComplete(ctx context.Context, name string) error {
	err := f.be.setComment(ctx, name, completeComment(f.hash))
	if err == nil {
		return nil
	}

	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	info, rerr := f.be.getCatalog(rctx, name)
	if rerr == nil && info != nil {
		if m := parseMarker(info.Comment); m.state == markerComplete && m.hash == f.hash {
			return nil
		}
	}
	return errz.Wrapf(err, "catalog {%s}: mark complete", name)
}

// Query runs q, a statement that returns a small result (a single result
// chunk), in schema sakila of catalog, and returns its rows. A NULL value is
// nil.
func (f *Fixture) Query(ctx context.Context, catalog, q string) ([][]*string, error) {
	if err := ValidateCatalogName(catalog); err != nil {
		return nil, err
	}
	return f.be.exec(ctx, catalog, Schema, q, nil)
}

// Sweep deletes run catalogs (named sq_test_run_*, with the fixture's
// marker) created more than olderThan ago, except those named in exclude,
// and returns the names it deleted. Catalogs that are not the fixture's are
// skipped silently. A catalog still marked as building is kept until it is
// old enough to be abandoned, whatever olderThan is: its build may be
// running. Each candidate is re-read before deletion, and deleted only if
// it is still the catalog that was listed.
func (f *Fixture) Sweep(ctx context.Context, olderThan time.Duration, exclude ...string) (deleted []string, err error) {
	infos, err := f.be.listCatalogs(ctx)
	if err != nil {
		return nil, err
	}

	var errs []error
	for _, info := range infos {
		m := parseMarker(info.Comment)
		if !strings.HasPrefix(info.Name, runCatalogPref) || slices.Contains(exclude, info.Name) ||
			ValidateCatalogName(info.Name) != nil || m.state == markerNone ||
			info.CreatedAt.IsZero() || f.now().Sub(info.CreatedAt) < olderThan ||
			(m.state == markerBuilding && !f.buildAbandoned(info.CreatedAt, m.since)) {
			continue
		}

		cur, gerr := f.be.getCatalog(ctx, info.Name)
		if gerr != nil {
			errs = append(errs, gerr)
			continue
		}
		if cur == nil || !cur.CreatedAt.Equal(info.CreatedAt) || parseMarker(cur.Comment).state == markerNone {
			continue
		}
		if derr := f.be.deleteCatalog(ctx, info.Name); derr != nil {
			errs = append(errs, derr)
			continue
		}
		deleted = append(deleted, info.Name)
	}
	return deleted, errors.Join(errs...)
}

// buildAbandoned reports whether a build that created its catalog at
// created (by the server's clock) and wrote its marker at since (by its own
// host's clock) is old enough to be abandoned, judged by this host's clock.
// It must be old by both times, so that a clock that runs slow on either
// the server or the builder cannot make a live build look abandoned. A
// since further in the future than the threshold comes from a clock that
// is plainly wrong, and only created counts: otherwise the catalog would
// never look abandoned. A zero created is unknown, and only since counts.
// A skew of this host's own clock still shifts both.
func (f *Fixture) buildAbandoned(created, since time.Time) bool {
	now := f.now()
	sinceAge := now.Sub(since)
	if created.IsZero() {
		return sinceAge >= f.abandonAfter
	}
	byCreated := now.Sub(created) >= f.abandonAfter
	if sinceAge < -f.abandonAfter {
		return byCreated
	}
	return byCreated && sinceAge >= f.abandonAfter
}

// Drop deletes the named fixture catalog. A catalog that does not exist is
// not an error; one that is not the fixture's is.
func (f *Fixture) Drop(ctx context.Context, name string) error {
	if err := ValidateCatalogName(name); err != nil {
		return err
	}
	info, err := f.be.getCatalog(ctx, name)
	if err != nil {
		return err
	}
	if info == nil {
		return nil
	}
	if parseMarker(info.Comment).state == markerNone {
		return errz.Errorf("catalog {%s} is not a fixture catalog", name)
	}
	return f.be.deleteCatalog(ctx, name)
}

// gate runs one Ensure per process and gives every caller its result.
type gate struct {
	done    chan struct{}
	err     error
	catalog string
	schema  string
	mu      sync.Mutex
}

// defaultGate is the gate of the package-level Ensure.
var defaultGate gate

// ensure starts mk's Fixture's Ensure on first use, under a context
// detached from ctx so that one caller giving up does not fail the others,
// and memoizes its result, success or error. Every caller returns early if
// its own ctx ends first.
func (g *gate) ensure(ctx context.Context, mk func() (*Fixture, error)) (catalog, schema string, err error) {
	g.mu.Lock()
	if g.done == nil {
		g.done = make(chan struct{})
		bctx := context.WithoutCancel(ctx)
		go func() {
			defer close(g.done)
			fx, ferr := mk()
			if ferr != nil {
				g.err = ferr
				return
			}
			g.catalog, g.schema, g.err = fx.Ensure(bctx)
		}()
	}
	done := g.done
	g.mu.Unlock()

	select {
	case <-done:
		return g.catalog, g.schema, g.err
	case <-ctx.Done():
		return "", "", errz.Err(ctx.Err())
	}
}

// Ensure returns the Sakila catalog and schema for this process, building
// the catalog if needed, using the location in envar SQ_TEST_SRC__SAKILA_DBX.
// It runs once per process; every call returns the first call's result,
// success or error. The envar must be configured.
func Ensure(ctx context.Context) (catalog, schema string, err error) {
	return defaultGate.ensure(ctx, func() (*Fixture, error) {
		cfg, skip, err := LoadConfig()
		if err != nil {
			return nil, err
		}
		if skip != "" {
			return nil, errz.New(skip)
		}
		return New(cfg)
	})
}
