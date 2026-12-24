package bqfixture

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/bigquery"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
)

const (
	// label is on every dataset that the fixture creates. Its value is the
	// state of the build: stateBuilding, or stateComplete followed by the hash
	// of the Sakila files.
	label         = "sq_test_fixture"
	stateBuilding = "building"
	stateComplete = "complete_"

	// runExpiry is how long a run dataset's tables live, and how old a run
	// dataset must be for Sweep to delete it.
	runExpiry = 24 * time.Hour

	// requestTimeout limits the requests outside a build that read or delete a
	// single dataset. Google's client retries a failed request until its context
	// is done.
	requestTimeout = 30 * time.Second

	// buildTimeout limits a build, which takes seconds, up to and including the
	// change of its label. lockTimeout is longer than requestTimeout and
	// buildTimeout together, which is the longest that a process holds the lock,
	// so that a process that waits for a slow build doesn't give up on it.
	buildTimeout = 3 * time.Minute
	lockTimeout  = 4 * time.Minute

	sweepTimeout = time.Minute
)

// errNotFixture means that a dataset doesn't have the fixture's label.
var errNotFixture = errors.New("isn't a fixture dataset")

// Fixture builds and deletes Sakila datasets in one project.
type Fixture struct {
	cfg    *Config
	client *bigquery.Client
	sakila *sakilaFiles
	now    func() time.Time

	// lockDir holds the lock files, one per dataset.
	lockDir string

	// requestTimeout is the constant of that name, except in tests.
	requestTimeout time.Duration
}

// New returns a Fixture for cfg, which the caller must close. It makes no
// request.
func New(ctx context.Context, cfg *Config) (*Fixture, error) {
	creds, err := cfg.credentials()
	if err != nil {
		return nil, err
	}
	client, err := bigquery.NewClient(ctx, cfg.BillingProject, creds)
	if err != nil {
		// The cause isn't shown, because it can quote the file.
		return nil, errz.Errorf("credentials file {%s} is not valid", cfg.CredentialsFile)
	}
	return newFixture(cfg, client)
}

// newFixture returns a Fixture that uses client. Outside tests, only New calls
// it, so that the client always uses the config's credentials file.
func newFixture(cfg *Config, client *bigquery.Client) (*Fixture, error) {
	sak, err := loadSakila()
	if err != nil {
		return nil, err
	}
	return &Fixture{
		cfg:            cfg,
		client:         client,
		sakila:         sak,
		now:            time.Now,
		lockDir:        os.TempDir(),
		requestTimeout: requestTimeout,
	}, nil
}

// Close closes the Fixture's client.
func (f *Fixture) Close() error {
	return errz.Err(f.client.Close())
}

// ensure builds the config's dataset, or verifies that it's there and complete.
// If another process on this host is building it, ensure waits. After a build,
// ensure sweeps old run datasets. It must not be called concurrently within a
// process, because the lock excludes only other processes.
//
// If the build fails, the dataset is left marked as building, so that the
// other processes of the test run fail at once, instead of each trying again.
func (f *Fixture) ensure(ctx context.Context) error {
	name := f.cfg.Dataset
	built, err := f.ensureLocked(ctx, name)
	if err != nil {
		return errz.Wrapf(err, "dataset {%s}", name)
	}
	if built {
		sweepCtx, cancel := context.WithTimeout(ctx, sweepTimeout)
		defer cancel()
		if _, err = f.Sweep(sweepCtx); err != nil {
			slog.Default().Warn("Sweep of fixture datasets failed", "error", err)
		}
	}
	return nil
}

// ensureLocked implements ensure for dataset name, holding its lock file. It
// reports whether it built the dataset.
func (f *Fixture) ensureLocked(ctx context.Context, name string) (built bool, err error) {
	lock, err := lockfile.New(filepath.Join(f.lockDir, "sq-test-bq-"+name+".lock"))
	if err != nil {
		return false, err
	}
	if err = lock.Lock(ctx, lockTimeout); err != nil {
		return false, err
	}
	defer func() {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			slog.Default().Warn("Unlock of fixture dataset failed", "error", unlockErr)
		}
	}()

	readCtx, cancel := context.WithTimeout(ctx, f.requestTimeout)
	defer cancel()
	md, err := f.dataset(name).Metadata(readCtx)
	switch {
	case isNotFound(err):
		return true, f.build(ctx, name)
	case err != nil:
		return false, errz.Err(err)
	}

	state, ok := md.Labels[label]
	switch {
	case !ok:
		return false, errz.Err(errNotFixture)
	case IsRunDataset(name) && f.isOlder(md, runExpiry):
		return false, errz.Errorf("is a run dataset at least %s old: its tables have expired", runExpiry)
	case state == stateBuilding:
		return false, errz.New("its build failed, was interrupted or is still running")
	case state != stateComplete+f.sakila.hash:
		return false, errz.Errorf("was built from different Sakila files: state {%s}, want {%s}",
			state, stateComplete+f.sakila.hash)
	}
	return false, nil
}

// build creates dataset name and fills it with Sakila.
func (f *Fixture) build(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()

	ds := f.dataset(name)
	md := &bigquery.DatasetMetadata{Location: "US", Labels: map[string]string{label: stateBuilding}}
	if IsRunDataset(name) {
		md.DefaultTableExpiration = runExpiry
	}
	if err := ds.Create(ctx, md); err != nil {
		return errz.Wrap(err, "create")
	}

	// A foreign key needs both of its tables.
	for _, stmts := range [][]string{f.sakila.tables, f.sakila.constraints} {
		g, gCtx := errgroup.WithContext(ctx)
		f.goExec(gCtx, g, ds, stmts)
		if err := g.Wait(); err != nil {
			return err
		}
	}
	g, gCtx := errgroup.WithContext(ctx)
	f.goExec(gCtx, g, ds, f.sakila.views)
	for tbl, rows := range f.sakila.data {
		g.Go(func() error { return load(gCtx, ds.Table(tbl), rows) })
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return f.markComplete(ctx, ds)
}

// goExec starts each of stmts in g. They can run in any order.
func (f *Fixture) goExec(ctx context.Context, g *errgroup.Group, ds *bigquery.Dataset, stmts []string) {
	// Only views have the placeholder.
	qualify := strings.NewReplacer("{ds}", "`"+ds.ProjectID+"."+ds.DatasetID+"`")
	for _, stmt := range stmts {
		g.Go(func() error {
			q := f.client.Query(qualify.Replace(stmt))
			q.DefaultProjectID, q.DefaultDatasetID = ds.ProjectID, ds.DatasetID
			job, err := q.Run(ctx)
			firstLine, _, _ := strings.Cut(stmt, "\n")
			return errz.Wrap(wait(ctx, job, err), firstLine)
		})
	}
}

// load loads rows, which is gzipped newline-delimited JSON, into tbl. It appends
// them, because a load job with WRITE_EMPTY removes the table's constraints.
func load(ctx context.Context, tbl *bigquery.Table, rows []byte) error {
	src := bigquery.NewReaderSource(bytes.NewReader(rows))
	src.SourceFormat = bigquery.JSON
	loader := tbl.LoaderFrom(src)
	loader.CreateDisposition = bigquery.CreateNever
	job, err := loader.Run(ctx)
	return errz.Wrapf(wait(ctx, job, err), "load table {%s}", tbl.TableID)
}

// wait waits for job, and returns its error. The args job and startErr are
// the results of starting the job.
func wait(ctx context.Context, job *bigquery.Job, startErr error) error {
	if startErr != nil {
		return errz.Err(startErr)
	}
	status, err := job.Wait(ctx)
	if err != nil {
		return errz.Err(err)
	}
	return errz.Err(status.Err())
}

// markComplete changes the label of ds from building to complete. The ETag
// makes sure that no other dataset gets the label, since that would allow the
// dataset to be deleted.
func (f *Fixture) markComplete(ctx context.Context, ds *bigquery.Dataset) error {
	md, err := ds.Metadata(ctx)
	if err != nil {
		return errz.Err(err)
	}
	if md.Labels[label] != stateBuilding {
		return errz.New("was replaced or changed during the build")
	}
	var update bigquery.DatasetMetadataToUpdate
	update.SetLabel(label, stateComplete+f.sakila.hash)
	_, err = ds.Update(ctx, update, md.ETag)
	return errz.Wrap(err, "mark as complete")
}

// Sweep deletes the run datasets that are more than 24 hours old, and returns
// their names. It never deletes a pinned dataset. If a dataset can't be
// deleted, Sweep still tries the others.
func (f *Fixture) Sweep(ctx context.Context) (deleted []string, err error) {
	it := f.client.Datasets(ctx)
	it.ProjectID = f.cfg.Project
	it.Filter = "labels." + label

	var errs []error
	for {
		ds, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			errs = append(errs, errz.Wrap(err, "list datasets"))
			break
		}
		if !IsRunDataset(ds.DatasetID) {
			continue
		}

		ok, err := f.deleteFixture(ctx, ds.DatasetID, runExpiry)
		switch {
		case ok:
			deleted = append(deleted, ds.DatasetID)
		case err != nil && !errors.Is(err, errNotFixture):
			errs = append(errs, err)
		}
	}
	return deleted, errors.Join(errs...)
}

// Drop deletes dataset name, of any age, and returns true. If there's no such
// dataset, it returns false. It's an error if the dataset isn't the fixture's.
func (f *Fixture) Drop(ctx context.Context, name string) (deleted bool, err error) {
	return f.deleteFixture(ctx, name, 0)
}

// deleteFixture deletes dataset name, with its tables, if it's at least minAge
// old, and reports whether it did. No other code deletes a dataset. It reads
// the dataset first, and returns an error if the name or the label isn't the
// fixture's.
func (f *Fixture) deleteFixture(ctx context.Context, name string, minAge time.Duration) (deleted bool, err error) {
	if !datasetRe.MatchString(name) {
		return false, errz.Errorf("invalid fixture dataset name {%s}: must match %s", name, datasetRe)
	}

	ctx, cancel := context.WithTimeout(ctx, f.requestTimeout)
	defer cancel()
	ds := f.dataset(name)
	md, err := ds.Metadata(ctx)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, errz.Wrapf(err, "dataset {%s}", name)
	}
	if _, ok := md.Labels[label]; !ok {
		return false, errz.Wrapf(errNotFixture, "dataset {%s}", name)
	}
	if minAge > 0 && !f.isOlder(md, minAge) {
		return false, nil
	}

	err = ds.DeleteWithContents(ctx)
	if isNotFound(err) {
		return false, nil // Another process deleted it.
	}
	return err == nil, errz.Wrapf(err, "delete dataset {%s}", name)
}

// isOlder reports whether a dataset is at least age old. It returns false if the
// dataset's age isn't known.
func (f *Fixture) isOlder(md *bigquery.DatasetMetadata, age time.Duration) bool {
	return !md.CreationTime.IsZero() && f.now().Sub(md.CreationTime) >= age
}

// dataset returns dataset name of the config's project.
func (f *Fixture) dataset(name string) *bigquery.Dataset {
	return f.client.DatasetInProject(f.cfg.Project, name)
}

// isNotFound reports whether err is the API's response for a dataset that
// doesn't exist.
func isNotFound(err error) bool {
	var apiErr *googleapi.Error
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound
}

// ensureOnce calls Fixture.ensure for the envar's config. It ignores the caller's context,
// because its result is for every test in the process.
var ensureOnce = sync.OnceValues(func() (location string, err error) {
	cfg, skipReason, err := LoadConfig()
	if err != nil {
		return "", err
	}
	if skipReason != "" {
		return "", errz.New(skipReason)
	}
	ctx := context.Background()
	f, err := New(ctx, cfg)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return cfg.Location, f.ensure(ctx)
})

// Ensure returns sq's location for the Sakila dataset that the envar selects.
// The first call in a process builds the dataset if it doesn't exist, and every
// call returns the first call's result. The envar must be set. Ensure returns
// early if ctx is done, but the build goes on, for the process's other tests.
func Ensure(ctx context.Context) (location string, err error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = ensureOnce()
	}()
	select {
	case <-done:
		return ensureOnce()
	case <-ctx.Done():
		return "", errz.Err(ctx.Err())
	}
}
