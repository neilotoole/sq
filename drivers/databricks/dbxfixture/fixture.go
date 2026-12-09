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
	exec(ctx context.Context, catalog, schema, stmt string) ([][]*string, error)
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
	// process's build of the same catalog.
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
		lockTimeout:  5 * time.Minute,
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

// Ensure returns the Sakila catalog and schema, building the catalog if it
// does not exist. If the catalog exists but is not the fixture's, was built
// from different Sakila SQL, or is an abandoned build, Ensure returns an
// error and changes nothing. If another process is building the catalog,
// Ensure waits for it.
//
// After a successful Ensure, run catalogs older than 6 hours are swept.
func (f *Fixture) Ensure(ctx context.Context) (catalog, schema string, err error) {
	name := f.CatalogName()
	if err = ValidateCatalogName(name); err != nil {
		return "", "", err
	}

	lf, err := lockfile.New(filepath.Join(f.lockDir, "sq-test-dbx-"+name+".lock"))
	if err != nil {
		return "", "", err
	}
	if err = lf.Lock(ctx, f.lockTimeout); err != nil {
		return "", "", errz.Wrapf(err, "lock catalog {%s}", name)
	}
	err = f.ensureLocked(ctx, name)
	if uerr := lf.Unlock(); uerr != nil {
		f.log.Warn("Unlock fixture lock file", "catalog", name, "error", uerr)
	}
	if err != nil {
		return "", "", err
	}

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.sweepTimeout)
	defer cancel()
	if _, serr := f.Sweep(sctx, f.sweepAge, name); serr != nil {
		f.log.Warn("Sweep fixture run catalogs", "error", serr)
	}
	return name, Schema, nil
}

// ensureLocked implements Ensure's state machine, with the lock held.
func (f *Fixture) ensureLocked(ctx context.Context, name string) error {
	waitUntil := f.now().Add(f.lockTimeout)
	for {
		info, err := f.be.getCatalog(ctx, name)
		if err != nil {
			return err
		}

		if info == nil {
			err = f.be.createCatalog(ctx, name, buildingComment(f.now()))
			if errors.Is(err, errCatalogExists) {
				// Another process created it between the read and the create.
				continue
			}
			if err != nil {
				return err
			}
			return f.build(ctx, name)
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
			age := f.now().Sub(m.since)
			if age >= f.abandonAfter {
				return errz.Errorf("catalog {%s} is an abandoned build: building since %s (%s ago)",
					name, m.since.Format(time.RFC3339), age.Round(time.Second))
			}
			if f.now().After(waitUntil) {
				return errz.Errorf("catalog {%s} is still being built by another process after %s",
					name, f.lockTimeout)
			}
			select {
			case <-ctx.Done():
				return errz.Err(ctx.Err())
			case <-time.After(f.pollEvery):
			}

		case markerNone:
			return errz.Errorf("catalog {%s} exists but is not a fixture catalog", name)
		}
	}
}

// build runs the build stages in catalog name, which this process has just
// created with a building marker, then verifies it and marks it complete.
// On failure, the catalog stays marked as building.
func (f *Fixture) build(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, f.buildTimeout)
	defer cancel()

	info, err := f.be.getCatalog(ctx, name)
	if err != nil {
		return err
	}
	if info == nil {
		return errz.Errorf("catalog {%s} disappeared after it was created", name)
	}
	identity := info.CreatedAt

	if _, err = f.be.exec(ctx, name, "", "CREATE SCHEMA "+Schema); err != nil {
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
		{name: "verify", run: func() error { return f.verify(ctx, name, identity) }},
	}
	for _, step := range steps {
		if err = step.run(); err != nil {
			return errz.Wrapf(err, "catalog {%s}: build %s", name, step.name)
		}
	}

	return f.markComplete(ctx, name)
}

// runParallel runs stmts in catalog name, f.parallelism at a time. After a
// failure, no further statement is submitted.
func (f *Fixture) runParallel(ctx context.Context, name string, stmts []stmt) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(f.parallelism)
	for _, s := range stmts {
		if gctx.Err() != nil {
			break
		}
		g.Go(func() error {
			return f.execStmt(gctx, name, s)
		})
	}
	return g.Wait()
}

// runConstraints runs the constraint statements of each table one after
// another, and different tables in parallel: several ALTER TABLE statements
// on one Delta table at once can fail with concurrent metadata changes.
func (f *Fixture) runConstraints(ctx context.Context, name string, byTable map[string][]stmt) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(f.parallelism)
	for _, tbl := range slices.Sorted(maps.Keys(byTable)) {
		if gctx.Err() != nil {
			break
		}
		g.Go(func() error {
			for _, s := range byTable[tbl] {
				if err := f.execStmt(gctx, name, s); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return g.Wait()
}

// execStmt runs s in catalog name. It submits nothing if ctx is done.
func (f *Fixture) execStmt(ctx context.Context, name string, s stmt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := f.be.exec(ctx, name, Schema, s.SQL); err != nil {
		return errz.Wrapf(err, "%s", s)
	}
	return nil
}

// verify checks that every table has the row count the data file records,
// and that the catalog is still the one this build created.
func (f *Fixture) verify(ctx context.Context, name string, identity time.Time) error {
	tables := slices.Sorted(maps.Keys(f.stages.expectedRows))
	parts := make([]string, len(tables))
	for i, tbl := range tables {
		parts[i] = "SELECT '" + tbl + "', count(*) FROM " + tbl
	}
	rows, err := f.be.exec(ctx, name, Schema, strings.Join(parts, " UNION ALL "))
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
	if info == nil || !info.CreatedAt.Equal(identity) {
		return errz.New("catalog was replaced during the build")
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

// Sweep deletes run catalogs (named sq_test_run_*, with the fixture's
// marker) created more than olderThan ago, except those named in exclude,
// and returns the names it deleted. Catalogs that are not the fixture's are
// skipped silently. Each candidate is re-read before deletion, and deleted
// only if it is still the catalog that was listed.
func (f *Fixture) Sweep(ctx context.Context, olderThan time.Duration, exclude ...string) (deleted []string, err error) {
	infos, err := f.be.listCatalogs(ctx)
	if err != nil {
		return nil, err
	}

	var errs []error
	for _, info := range infos {
		if !strings.HasPrefix(info.Name, runCatalogPref) || slices.Contains(exclude, info.Name) ||
			ValidateCatalogName(info.Name) != nil || parseMarker(info.Comment).state == markerNone ||
			f.now().Sub(info.CreatedAt) < olderThan {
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
