// Package testh (test helper) contains functionality
// for testing.
package testh

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/bigquery"
	"github.com/neilotoole/sq/drivers/bigquery/bqfixture"
	"github.com/neilotoole/sq/drivers/cassandra"
	"github.com/neilotoole/sq/drivers/clickhouse"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/json"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/drivers/oracle"
	"github.com/neilotoole/sq/drivers/parquet"
	"github.com/neilotoole/sq/drivers/postgres"
	"github.com/neilotoole/sq/drivers/rqlite"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/drivers/sqlserver"
	"github.com/neilotoole/sq/drivers/userdriver"
	"github.com/neilotoole/sq/drivers/userdriver/xmlud"
	"github.com/neilotoole/sq/drivers/xlsx"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/env"
	"github.com/neilotoole/sq/libsq/core/secret/file"
	"github.com/neilotoole/sq/libsq/core/secret/keyring"
	"github.com/neilotoole/sq/libsq/core/secret/op"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/mdcache"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/diffdb"
	"github.com/neilotoole/sq/testh/fixtsrv"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

// Option is a functional option type used with New to
// configure the helper.
type Option func(h *Helper)

// OptCaching enables or disables ingest caching.
func OptCaching(enable bool) Option {
	return func(h *Helper) {
		o := options.FromContext(h.Context)
		if o == nil {
			o = options.Options{driver.OptIngestCache.Key(): enable}
			h.Context = options.NewContext(h.Context, o)
			return
		}

		o[driver.OptIngestCache.Key()] = enable
	}
}

// OptJoinEngine sets the engine of the databases that execute joins. The default
// is SQLite.
func OptJoinEngine(engine driver.ScratchEngine) Option {
	return func(h *Helper) { h.joinEngine = engine }
}

// OptNoLog disables the test logger.
func OptNoLog() Option {
	return func(h *Helper) {
		if h.Context == nil {
			h.Context = context.Background()
		}
		h.Context = lg.NewContext(h.Context, lg.Discard())
	}
}

// Helper encapsulates a test helper session.
type Helper struct {
	T testing.TB

	Context context.Context

	registry  *driver.Registry
	files     *files.Files
	grips     *driver.Grips
	secretReg *secret.Registry
	// joinEngine is set by OptJoinEngine.
	joinEngine driver.ScratchEngine
	run        *run.Run

	coll     *source.Collection
	srcCache map[string]*source.Source

	// createdTbls maps source handle to the names of tables created on
	// that source via this Helper (Helper.CreateTable, Helper.CopyTable).
	// DiffDB uses it to verify that the test dropped its own tables (see
	// diffdb.Config.Created).
	createdTbls map[string][]string

	cancelFn context.CancelFunc

	Cleanup *cleanup.Cleanup

	// dbxCatalog is the catalog that dbxfixture.Ensure returned for
	// sakila.DBX. loadSource sets it. Guarded by mu.
	dbxCatalog string

	// bqLocation is the location that bqfixture.Ensure returned for sakila.BQ.
	// loadSource sets it. Guarded by mu.
	bqLocation string

	initOnce sync.Once

	closeOnce sync.Once

	mu sync.Mutex

	// createdTblsMu guards createdTbls.
	createdTblsMu sync.Mutex

	// readOnly is set by OptReadOnly.
	readOnly bool
}

// New returns a new Helper. The helper's Close func will be
// automatically invoked via t.Cleanup. The Helper's temp dirs, such as
// its per-test fixture copies, are removed after Close runs, unless the
// test failed: see tu.TempDir.
func New(tb testing.TB, opts ...Option) *Helper { //nolint:thelper
	// Register temp dir removal before h.Close, so that removal runs after
	// h.Close has closed the grips and files that use those dirs.
	tu.RegisterTempDirCleanup(tb)

	h := &Helper{
		T:          tb,
		Cleanup:    cleanup.New(),
		joinEngine: sqlite3.ScratchEngine{},
	}

	ctx, cancelFn := context.WithCancel(context.Background())
	h.cancelFn = cancelFn

	h.Context = lg.NewContext(ctx, lgt.New(tb))
	tb.Cleanup(h.Close)

	for _, opt := range opts {
		opt(h)
	}

	return h
}

// NewWith is a convenience wrapper for New, that also returns
// the source.Source for handle, the driver.SQLDriver, driver.Grip,
// and the *sql.DB.
func NewWith(tb testing.TB, handle string) (*Helper, *source.Source, //nolint:revive,thelper
	driver.SQLDriver, driver.Grip, *sql.DB,
) {
	th := New(tb)
	src := th.Source(handle)
	grip := th.Open(src)
	drvr := grip.SQLDriver()
	db, err := grip.DB(th.Context)
	require.NoError(tb, err)

	return th, src, drvr, grip, db
}

func (h *Helper) Log() *slog.Logger {
	return lg.FromContext(h.Context)
}

func (h *Helper) init() {
	h.initOnce.Do(func() {
		optRegistry := &options.Registry{}
		cli.RegisterDefaultOpts(optRegistry)
		h.registry = driver.NewRegistry(h.Log())

		cfg := config.New()
		var err error

		h.files, err = files.New(
			h.Context,
			optRegistry,
			TempLockFunc(h.T),
			tu.TempDir(h.T, "temp"),
			tu.TempDir(h.T, "cache"),
		)
		require.NoError(h.T, err)

		h.Cleanup.Add(func() {
			lg.FromContext(h.Context).Debug("Executing outer Files cleanup")
			err := h.files.Close()
			assert.NoError(h.T, err)
		})

		// Secret registry mirrors the production CLI (see newSecretRegistry /
		// cli/run.go). Stored on the Helper so the same instance resolves
		// ${scheme:path} placeholders both in Grips (at connect time) and in
		// Helper.Source (for harness helpers that bypass Grips, e.g. the
		// file-copy logic and openNew).
		h.secretReg = newSecretRegistry()
		h.grips = driver.NewGrips(h.registry, h.files, h.secretReg,
			driver.ScratchEngines{Ingest: sqlite3.ScratchEngine{}, Join: h.joinEngine})
		h.Cleanup.AddC(h.grips)

		h.registry.AddProvider(drivertype.SQLite, &sqlite3.Provider{Log: h.Log()})
		h.registry.AddProvider(drivertype.Rqlite, &rqlite.Provider{Log: h.Log()})
		h.registry.AddProvider(drivertype.DuckDB, &duckdb.Provider{Log: h.Log()})
		h.registry.AddProvider(drivertype.Pg, &postgres.Provider{Log: h.Log(), Scrubber: h.secretReg.Scrubber()})
		h.registry.AddProvider(drivertype.MSSQL, &sqlserver.Provider{Log: h.Log(), Scrubber: h.secretReg.Scrubber()})
		h.registry.AddProvider(drivertype.MySQL, &mysql.Provider{Log: h.Log(), Scrubber: h.secretReg.Scrubber()})
		h.registry.AddProvider(drivertype.ClickHouse, &clickhouse.Provider{Log: h.Log(), Scrubber: h.secretReg.Scrubber()})
		h.registry.AddProvider(drivertype.Oracle, &oracle.Provider{Log: h.Log(), Scrubber: h.secretReg.Scrubber()})
		h.registry.AddProvider(drivertype.Databricks, &databricks.Provider{Log: h.Log()})
		h.registry.AddProvider(drivertype.Cassandra, &cassandra.Provider{Log: h.Log()})
		h.registry.AddProvider(drivertype.BigQuery, &bigquery.Provider{Log: h.Log()})

		csvp := &csv.Provider{Log: h.Log(), Ingester: h.grips, Files: h.files}
		h.registry.AddProvider(drivertype.CSV, csvp)
		h.registry.AddProvider(drivertype.TSV, csvp)
		h.files.AddDriverDetectors(csv.DetectCSVOrTSV)

		jsonp := &json.Provider{Log: h.Log(), Ingester: h.grips, Files: h.files}
		h.registry.AddProvider(drivertype.JSON, jsonp)
		h.registry.AddProvider(drivertype.JSONA, jsonp)
		h.registry.AddProvider(drivertype.JSONL, jsonp)
		h.files.AddDriverDetectors(
			json.DetectJSON(driver.OptIngestSampleSize.Get(nil)),
			json.DetectJSONA(driver.OptIngestSampleSize.Get(nil)),
			json.DetectJSONL(driver.OptIngestSampleSize.Get(nil)),
		)

		h.registry.AddProvider(drivertype.XLSX, &xlsx.Provider{Log: h.Log(), Ingester: h.grips, Files: h.files})
		h.files.AddDriverDetectors(xlsx.DetectXLSX)
		h.registry.AddProvider(drivertype.Parquet, &parquet.Provider{
			Log:      h.Log(),
			Registry: h.registry,
			Files:    h.files,
		})
		h.files.AddDriverDetectors(parquet.DetectParquet)

		h.addUserDrivers()

		h.run = &run.Run{
			Stdin:           os.Stdin,
			Out:             os.Stdout,
			Stdout:          os.Stdout,
			ErrOut:          os.Stderr,
			Stderr:          os.Stderr,
			Config:          cfg,
			ConfigStore:     config.DiscardStore{},
			OptionsRegistry: optRegistry,
			DriverRegistry:  h.registry,
			MDCache:         mdcache.New(h.Log(), cfg.Collection, h.grips),
		}

		if h.run.Writers == nil {
			h.run.Writers = &output.Writers{
				PrOut: output.NewPrinting(),
				PrErr: output.NewPrinting(),
			}
		}

		h.Cleanup.AddC(h.run)
	})
}

// Close runs any cleanup tasks, failing h's testing.T if any cleanup
// error occurs. Close is automatically invoked via t.Cleanup, it does
// not need to be explicitly invoked unless desired.
func (h *Helper) Close() {
	h.closeOnce.Do(func() {
		err := h.Cleanup.Run()
		lg.WarnIfError(h.Log(), "helper cleanup", err)
		assert.NoError(h.T, err)
		h.cancelFn()
	})
}

// Add adds src to the helper's collection.
func (h *Helper) Add(src *source.Source) *source.Source {
	// This is a bit of a hack to ensure that internals are loaded: we
	// load a known source. The loading mechanism should be refactored
	// to not require this.
	_ = h.Source(sakila.SL3)

	h.mu.Lock()
	defer h.mu.Unlock()

	require.False(h.T, h.coll.IsExistingSource(src.Handle),
		"source {%s} already exists", src.Handle)

	// Resolve ${scheme:path} placeholders before storing, so the collection
	// and cache both hold a concrete location; mirrors the resolution in
	// Source for collection-loaded sources. init() must have run (via the
	// h.Source(sakila.SL3) call above) before we reach here, so h.secretReg
	// is set.
	var err error
	src, err = driver.ResolveSourceSecrets(h.Context, h.secretReg, src)
	require.NoError(h.T, err, "resolve placeholders for %s", src.Handle)

	// Unlike Source, Add does not make a per-test copy of file-based
	// (SQLite/DuckDB) fixtures. A writable file source added here points at
	// the original on-disk file, so a test that mutates it dirties the
	// version-controlled fixture. Add a placeholder/path source only for
	// read access, or copy the file yourself first.
	require.NoError(h.T, h.coll.Add(src))
	h.srcCache[src.Handle] = src

	h.maybeDiffDB(src)

	return src
}

// Source returns a test Source with the given handle. The standard test
// source collection is loaded from testh/testdata/test.sq.yml (but additional
// sources can be added via Helper.Add). Placeholders such as ${env:SQ_ROOT}
// in the config file are resolved. The same instance of *source.Source will
// be returned for multiple invocations of this method on the same Helper instance.
//
// For certain file-based driver types, the returned src's Location
// may point to a copy of the file. This helps avoid tests dirtying
// a version-controlled data file.
//
// Any external database source (that is, any SQL source other than SQLite3)
// has its location supplied by an envar. The envar holds the complete DSN for
// the source: host, port, credentials, database name, and any parameters.
// test.sq.yml references it as the entire location via ${env:SQ_TEST_SRC__<HANDLE>}.
// For example, @sakila_pg reads its location from SQ_TEST_SRC__SAKILA_PG,
// which should be set to a value like postgres://sakila:p_ssW0rd@localhost:5432/sakila.
// Similarly, @sakila_or reads from SQ_TEST_SRC__SAKILA_OR, set to a value
// like oracle://sakila:p_ssW0rd@localhost:1521/SAKILA.
// If the envar is not set, or under go test -short, the test calling this
// method will be skipped.
//
// If envar SQ_TEST_DIFFDB is true, DiffDB is run on each shared
// container-backed source returned by Source (see externalHandles).
func (h *Helper) Source(handle string) *source.Source {
	src, cached := h.loadSource(handle)

	if stringz.InSlice(externalHandles(), handle) {
		// The handle refers to one of the known container-backed test
		// sources (never a user-configured source): sweep any stale
		// scratch tables left behind by killed test processes. The sweep
		// performs database I/O, so it runs after loadSource has released
		// h.mu: a sweep on one handle must not block concurrent Source
		// calls for other handles. This is invoked even on a cache hit:
		// the sweep runs at most once per process per handle, but a
		// concurrent caller must block until the in-flight sweep
		// completes, so that no Source call returns src while its sweep
		// is still running. After the sweep has completed, this is a
		// cheap no-op.
		h.sweepStaleScratchTables(src)
	}

	if cached {
		return src
	}

	h.maybeDiffDB(src)

	return src
}

// loadSource returns the source for handle, loading it from the test config
// (and copying the data file for file-based sources) on first use. The
// returned cached is true if the source was already in h.srcCache (in which
// case Source skips DiffDB, which already ran on first load). loadSource
// holds h.mu for the duration; anything that performs database I/O belongs
// in Source, after the mutex is released.
func (h *Helper) loadSource(handle string) (src *source.Source, cached bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.T

	// invoke h.init to ensure that its cleanup side effects
	// happen in the correct order (files get cleaned after
	// databases, etc.).
	h.init()

	// Skip the test if handle refers to an external database that isn't
	// available to this run: under -short, or when its envar is unset.
	if reason := externalSkipReason(handle, testing.Short()); reason != "" {
		h.T.Skipf("Skip test %s because %s", h.T.Name(), reason)
	}

	if h.coll == nil {
		// It might be expected that we would simply use the
		// collection (h.coll) to return the source, but this
		// method also uses a cache. This is because this
		// method makes a copy of the data file of file-based sources
		// as mentioned in the method godoc.
		h.coll = mustLoadCollection(h.Context, t)
		h.srcCache = map[string]*source.Source{}
	}

	// If it's already in the cache, return it.
	src, ok := h.srcCache[handle]
	if ok {
		return src, true
	}

	src, err := h.coll.Get(handle)
	require.NoError(t, err,
		"source %s was not found in %s", handle, testsrc.PathTestConfig)

	// collSrc is the collection's own entry, kept so the copy made below can
	// be written back to it.
	collSrc := src

	// Resolve ${scheme:path} placeholders (e.g. ${env:SQ_ROOT},
	// ${env:SQ_TEST_SRC__*}) before the file-copy logic and caching, so every
	// downstream path (file copy, openNew, RowCount) sees a concrete location.
	// External sources with an unset envar were already skipped above, so this
	// never errors on a missing ${env:SQ_TEST_SRC__*}.
	src, err = driver.ResolveSourceSecrets(h.Context, h.secretReg, src)
	require.NoError(t, err, "resolve placeholders for %s", handle)

	if handle == sakila.DBX {
		h.loadDBXFixture(src, collSrc)
	}
	if handle == sakila.BQ {
		h.loadBQFixture(src, collSrc)
	}

	if src.Type() == drivertype.SQLite {
		// This could be easily generalized for CSV/XLSX etc.
		srcPath, err := sqlite3.PathFromLocation(src)
		require.NoError(t, err)

		if h.readOnly {
			// One read-only copy per process; see OptReadOnly.
			src.Location = src.Location.WithText(sqlite3.Prefix + sharedFixtureCopy(t, srcPath) + "?_query_only=true")
		} else {
			dstPath := filepath.Join(tu.TempDir(t), filepath.Base(srcPath))
			require.NoError(t, ioz.CopyFile(dstPath, srcPath, true))
			src.Location = src.Location.WithText(sqlite3.Prefix + dstPath)
		}

		// Write the copy's location back to the Helper's own collection
		// entry. The collection is loaded per Helper, so this stays
		// test-local. Consumers that resolve handles through the collection
		// (Helper.QuerySLQ -> libsq.ExecSLQ) must see the copy, or they open
		// the original read-write, which blocks other packages' copies on
		// Windows.
		//
		// This mutates collSrc without holding Collection.mu, but that's
		// safe here: this method holds h.mu for its duration; the
		// h.srcCache check above means each handle's entry reaches this
		// point at most once; and Helper.QuerySLQ pre-loads every handle in
		// the query via h.Source before handing the collection to
		// libsq.ExecSLQ, so no reader can observe a torn write.
		collSrc.Location = src.Location
	}

	if src.Type() == drivertype.DuckDB {
		// DuckDB takes a process-exclusive lock on a file opened read-write.
		// Multiple parallel tests opening the same fixture cause "file in use"
		// errors on Windows (POSIX is more forgiving). Copy the fixture per
		// test, mirroring the SQLite pattern above, or, under OptReadOnly,
		// share one copy per process, opened read-only.
		//
		// Skip when there is no on-disk file (e.g. duckdb://:memory: sources
		// registered in test.sq.yml): in-memory DBs are inherently per-
		// connection so each test already gets its own.
		srcPath, err := duckdb.PathFromLocation(src)
		if err == nil {
			if h.readOnly {
				// One read-only copy per process; see OptReadOnly.
				src.Location = src.Location.WithText(duckdb.Prefix + sharedFixtureCopy(t, srcPath) + "?access_mode=READ_ONLY")
			} else {
				dstPath := filepath.Join(tu.TempDir(t), filepath.Base(srcPath))
				require.NoError(t, ioz.CopyFile(dstPath, srcPath, true))
				src.Location = src.Location.WithText(duckdb.Prefix + dstPath)
			}

			// Write back to the collection entry, as in the SQLite branch
			// above.
			collSrc.Location = src.Location
		}
	}

	h.srcCache[handle] = src
	return src, false
}

// loadDBXFixture points src, the source sakila.DBX, at the Sakila catalog
// and schema returned by dbxfixture.Ensure, which builds the catalog if
// needed, and records the catalog for DBXCatalog. As for the fixture copies
// in loadSource, it writes the location back to collSrc, the collection's
// own entry. The caller holds h.mu.
func (h *Helper) loadDBXFixture(src, collSrc *source.Source) {
	cfg, skip, err := dbxfixture.LoadConfig()
	require.NoError(h.T, dbxfixture.Redact(err))
	if skip != "" {
		h.T.Skip(skip)
	}

	catalog, schma, err := dbxfixture.Ensure(h.Context)
	require.NoError(h.T, dbxfixture.Redact(err))

	src.Location = src.Location.WithText("databricks://" + cfg.DriverDSN(catalog, schma))
	collSrc.Location = src.Location
	h.dbxCatalog = catalog
}

// DBXCatalog returns the catalog that sakila.DBX points at: the catalog
// that dbxfixture.Ensure returned. It loads sakila.DBX if needed, so, like
// Helper.Source, it skips the test if the source isn't available.
func (h *Helper) DBXCatalog() string {
	_ = h.Source(sakila.DBX)
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dbxCatalog
}

// DBXWritable skips the test unless sakila.DBX connects to a catalog that
// this test run owns (see dbxfixture.IsRunCatalog): the catalog that
// dbxfixture.Ensure returned, which the source's own catalog, if set,
// mustn't override. A test that writes to sakila.DBX calls it first, so that
// it never writes to a pinned catalog. The harness's write helpers, and
// ExecSQL, call it themselves.
func (h *Helper) DBXWritable() {
	h.T.Helper()
	ensured := h.DBXCatalog()
	src := h.Source(sakila.DBX)
	if reason := dbxNotWritable(src, ensured); reason != "" {
		h.T.Skipf("%s", reason)
	}
}

// dbxNotWritable returns why a test mustn't write to src, the loaded
// sakila.DBX source, or empty if it may. The catalog that src connects to is
// its own Catalog if set, as that overrides the location's at connect, or
// else the location's catalog parameter. It must be ensured, the catalog
// that dbxfixture.Ensure returned, and a run catalog.
func dbxNotWritable(src *source.Source, ensured string) string {
	catalog := src.Catalog
	if catalog == "" {
		// Not dbxfixture.ParseLocation, which refuses a run catalog in the
		// location. The url.Parse error isn't shown: it holds the location.
		u, err := url.Parse(src.Location.Reveal())
		if err != nil {
			return fmt.Sprintf("source %s: invalid location", sakila.DBX)
		}
		catalog = u.Query().Get("catalog")
	}

	switch {
	case !dbxfixture.IsRunCatalog(catalog):
		return fmt.Sprintf("source %s connects to catalog {%s}, which isn't a run catalog",
			sakila.DBX, catalog)
	case catalog != ensured:
		return fmt.Sprintf("source %s connects to catalog {%s}, not the run catalog {%s}",
			sakila.DBX, catalog, ensured)
	default:
		return ""
	}
}

// loadBQFixture points src, the source sakila.BQ, at the Sakila dataset that
// bqfixture.Ensure returned, which it builds if needed. As for the fixture
// copies in loadSource, it writes the location back to collSrc, the
// collection's own entry. The caller holds h.mu.
func (h *Helper) loadBQFixture(src, collSrc *source.Source) {
	_, skip, err := bqfixture.LoadConfig()
	require.NoError(h.T, err)
	if skip != "" {
		h.T.Skip(skip)
	}

	loc, err := bqfixture.Ensure(h.Context)
	require.NoError(h.T, err)

	src.Location = src.Location.WithText(loc)
	collSrc.Location = src.Location
	h.bqLocation = loc
}

// BQDataset returns the project and dataset that bqfixture.Ensure returned for
// sakila.BQ. It loads sakila.BQ if needed, so, like Helper.Source, it skips the
// test if the source isn't available.
func (h *Helper) BQDataset() (project, dataset string) {
	h.T.Helper()
	_ = h.Source(sakila.BQ)
	h.mu.Lock()
	defer h.mu.Unlock()
	project, dataset, _, err := location.SplitBigQuery(h.bqLocation)
	require.NoError(h.T, err)
	return project, dataset
}

// BQWritable skips the test unless sakila.BQ connects to a dataset that this
// test run owns: the run dataset that bqfixture.Ensure returned (see
// bqfixture.IsRunDataset), and not a pinned one. A test that writes to sakila.BQ
// calls it first. The harness's write helpers, and ExecSQL, call it themselves.
func (h *Helper) BQWritable() {
	h.T.Helper()
	src := h.Source(sakila.BQ)
	h.mu.Lock()
	ensured := h.bqLocation
	h.mu.Unlock()
	if reason := bqNotWritable(src, ensured); reason != "" {
		h.T.Skipf("%s", reason)
	}
}

// bqNotWritable returns why a test mustn't write to src, the loaded sakila.BQ
// source, or empty if it may. The dataset that src connects to must be a run
// dataset, and the one at ensured, the location that bqfixture.Ensure returned.
func bqNotWritable(src *source.Source, ensured string) string {
	project, dataset, _, err := location.SplitBigQuery(src.Location.Reveal())
	ensuredProject, ensuredDataset, _, ensuredErr := location.SplitBigQuery(ensured)
	if err != nil || ensuredErr != nil {
		return fmt.Sprintf("source %s: invalid location", sakila.BQ)
	}
	// As at connect, src's own catalog and schema override the location's. A
	// catalog alone leaves no default dataset.
	if src.Catalog != "" {
		project, dataset = src.Catalog, ""
	}
	if src.Schema != "" {
		dataset = src.Schema
	}

	switch {
	case !bqfixture.IsRunDataset(dataset):
		return fmt.Sprintf("source %s connects to dataset {%s.%s}, which isn't a run dataset",
			sakila.BQ, project, dataset)
	case project != ensuredProject || dataset != ensuredDataset:
		return fmt.Sprintf("source %s connects to dataset {%s.%s}, not the run dataset {%s.%s}",
			sakila.BQ, project, dataset, ensuredProject, ensuredDataset)
	default:
		return ""
	}
}

// externalHandles returns the handles of the external test sources: the
// sakila SQL sources plus ClickHouse. All are container-backed except
// sakila.DBX, whose catalog dbxfixture builds in a Databricks workspace, and
// sakila.BQ, whose dataset bqfixture builds in a Google Cloud project.
func externalHandles() []string {
	return append(sakila.SQLAllExternal(), "@clickhouse_test")
}

// externalSkipReason returns why the external test source handle is
// unavailable to the test run, or empty if it is available. A handle that
// isn't one of externalHandles is always available. An external handle is
// unavailable if short is true (that is, under go test -short), or if the
// handle's SQ_TEST_SRC__* envar is unset or blank.
func externalSkipReason(handle string, short bool) string {
	if !stringz.InSlice(externalHandles(), handle) {
		return ""
	}

	if short {
		return fmt.Sprintf("{%s} is an external database and -short is true", handle)
	}

	handleEnvar := "SQ_TEST_SRC__" + strings.ToUpper(strings.TrimPrefix(handle, "@"))
	if envar, ok := os.LookupEnv(handleEnvar); !ok || strings.TrimSpace(envar) == "" {
		return fmt.Sprintf("envar {%s} for {%s} is not set", handleEnvar, handle)
	}

	return ""
}

// envDiffDB is the envar that, if true, makes Helper.Source run DiffDB on
// each shared container-backed test source (see externalHandles).
const envDiffDB = "SQ_TEST_DIFFDB"

// maybeDiffDB runs DiffDB on src if envDiffDB is true and src is one of the
// shared container-backed test sources. Other sources, such as the per-test
// copies of SQLite and DuckDB fixtures, are discarded after the test, so
// tables a test leaves in them don't outlive it. Call Helper.DiffDB directly
// to check one of those. The copies that OptReadOnly shares are read-only.
func (h *Helper) maybeDiffDB(src *source.Source) {
	if !proj.BoolEnvar(envDiffDB) || !stringz.InSlice(externalHandles(), src.Handle) {
		return
	}
	h.DiffDB(src)
}

// SourceConfigured returns true if the source is available to the test
// run. Helper.Source skips the test if it is not. Embedded and file-based
// sources are always available. An external database source is not
// available under go test -short, or if its location envar is not set. For
// example, the PostgreSQL source @sakila_pg requires the envar
// SQ_TEST_SRC__SAKILA_PG. See also Helper.SourceSkipReason.
func (h *Helper) SourceConfigured(handle string) bool {
	return h.SourceSkipReason(handle) == ""
}

// SourceSkipReason returns why the source is not available to the test run,
// for use in a skip or log message, or empty if it is available. See
// Helper.SourceConfigured.
func (h *Helper) SourceSkipReason(handle string) string {
	return externalSkipReason(handle, testing.Short())
}

// NewCollection is a convenience function for building a
// new *source.Collection incorporating the supplied handles. See
// Helper.Source for more on the behavior.
func (h *Helper) NewCollection(handles ...string) *source.Collection {
	coll := &source.Collection{}
	for _, handle := range handles {
		require.NoError(h.T, coll.Add(h.Source(handle)))
	}
	return coll
}

// Open opens a driver.Grip for src via h's internal Grips
// instance: thus subsequent calls to Open may return the
// same driver.Grip instance. The opened driver.Grip will be closed
// during h.Close.
func (h *Helper) Open(src *source.Source) driver.Grip {
	ctx := h.Context
	grip, err := h.Grips().Open(ctx, src, driver.ModeReadWrite)
	require.NoError(h.T, err)

	db, err := grip.DB(ctx)
	require.NoError(h.T, err)

	require.NoError(h.T, db.PingContext(ctx))
	h.requireEngineMatchesHandle(grip, src.Handle)
	return grip
}

// requireEngineMatchesHandle fails the test if a mysql-driver handle points at
// the wrong engine: sakila.My at MariaDB, or sakila.Maria at MySQL. The two
// engines share the mysql driver, so a misconfigured DSN would otherwise run
// one engine's expectations against the other and fail confusingly. The
// engine is told from the server's version string (see mysql.IsMariaDB).
func (h *Helper) requireEngineMatchesHandle(grip driver.Grip, handle string) {
	h.T.Helper()
	if handle != sakila.My && handle != sakila.Maria {
		return
	}

	db, err := grip.DB(h.Context)
	require.NoError(h.T, err)
	var version string
	require.NoError(h.T, db.QueryRowContext(h.Context, "SELECT @@GLOBAL.version").Scan(&version))
	isMariaDB := mysql.IsMariaDB(version)
	switch {
	case handle == sakila.My && isMariaDB:
		require.FailNow(h.T, "MariaDB server behind MySQL handle",
			"%s points at a MariaDB server, version %s", handle, version)
	case handle == sakila.Maria && !isMariaDB:
		require.FailNow(h.T, "MySQL server behind MariaDB handle",
			"%s points at a MySQL server, version %s", handle, version)
	}
}

// DBSemverAtLeast reports whether the source at handle is running a server whose
// canonical semver is >= minSemver (e.g. "v8.0.13"). It opens the source's grip
// and reads DBSemver. Fails the test if the version cannot be determined. Use it
// to version-guard tests that rely on features added in a specific server
// version.
func (h *Helper) DBSemverAtLeast(handle, minSemver string) bool {
	h.T.Helper()
	require.True(h.T, semver.IsValid(minSemver),
		"DBSemverAtLeast: minSemver %q is not a valid canonical semver (e.g. \"v8.0.13\")", minSemver)
	grip := h.Open(h.Source(handle))
	v, err := grip.DBSemver(h.Context)
	require.NoError(h.T, err)
	require.True(h.T, semver.IsValid(v),
		"DBSemverAtLeast: %s returned an invalid server semver %q", handle, v)
	return semver.Compare(v, minSemver) >= 0
}

// OpenDB is a convenience method for getting the sql.DB for src.
// The returned sql.DB is closed during h.Close, via the closing
// of its parent driver.Grip.
func (h *Helper) OpenDB(src *source.Source) *sql.DB {
	grip := h.Open(src)
	db, err := grip.DB(h.Context)
	require.NoError(h.T, err)
	return db
}

// openNew opens a new driver.Grip. It is the caller's responsibility
// to close the returned Grip. Unlike method Open, this method
// will always invoke the driver's Open method.
//
// Some of Helper's methods (e.g. DropTable) need to use openNew rather
// than Open, as the Grip returned by Open can be closed by test code,
// potentially causing problems during Cleanup.
func (h *Helper) openNew(src *source.Source) driver.Grip {
	grip, err := h.openNewE(h.Context, src)
	require.NoError(h.T, err)
	return grip
}

// openNewE is like openNew, but returns an error instead of failing the
// test. Code that runs from h.Cleanup uses it: a require failure there
// would call FailNow and skip the remaining cleanups.
func (h *Helper) openNewE(ctx context.Context, src *source.Source) (driver.Grip, error) {
	h.Log().Debug("openNew", lga.Src, src)
	drvr, err := h.Registry().DriverFor(src.Type())
	if err != nil {
		return nil, err
	}
	return drvr.Open(ctx, src, driver.ModeReadWrite)
}

// SQLDriverFor is a convenience method to get src's driver.SQLDriver.
func (h *Helper) SQLDriverFor(src *source.Source) driver.SQLDriver {
	reg := h.Registry()
	drvr, err := reg.DriverFor(src.Type())
	require.NoError(h.T, err)
	sqlDrvr, ok := drvr.(driver.SQLDriver)
	require.True(h.T, ok,
		"driver %T is not a driver.SQLDriver: ensure that the src passed to SQLDriverFor implements driver.SQLDriver",
		drvr)
	return sqlDrvr
}

// DriverFor is a convenience method to get src's driver.Driver.
func (h *Helper) DriverFor(src *source.Source) driver.Driver {
	reg := h.Registry()
	drvr, err := reg.DriverFor(src.Type())
	require.NoError(h.T, err)
	return drvr
}

// RowCount returns the result of "SELECT COUNT(*) FROM tbl",
// failing h's test on any error.
func (h *Helper) RowCount(src *source.Source, tbl string) int64 {
	grip := h.openNew(src)
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, grip)

	query := "SELECT COUNT(*) FROM " + grip.SQLDriver().Dialect().Enquote(tbl)
	var count int64
	db, err := grip.DB(h.Context)
	require.NoError(h.T, err)

	require.NoError(h.T, db.QueryRowContext(h.Context, query).Scan(&count))
	return count
}

// CreateTable creates a new table in src, and inserts data, returning
// the number of data rows inserted. If dropAfter is true, the created
// table is dropped when t.Cleanup is run.
func (h *Helper) CreateTable(dropAfter bool, src *source.Source, tblDef *schema.Table,
	data ...[]any,
) (affected int64) {
	h.skipUnlessWritable(src)
	grip := h.openNew(src)
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, grip)

	db, err := grip.DB(h.Context)
	require.NoError(h.T, err)

	require.NoError(h.T, grip.SQLDriver().CreateTable(h.Context, db, tblDef))
	h.T.Logf("Created table %s.%s", src.Handle, tblDef.Name)
	h.recordTblCreated(src, tblDef.Name)

	if dropAfter {
		// Drop via a clone: the test may change src's Schema or Catalog
		// in place, and the drop must target where the table was created.
		dropSrc := src.Clone()
		h.Cleanup.AddE(func() error { return h.dropTableE(dropSrc, tablefq.New(tblDef.Name)) })
	}

	if len(data) == 0 {
		return 0
	}

	return h.Insert(src, tblDef.Name, tblDef.ColNames(), data...)
}

// Insert inserts records for cols into src.tbl, returning the number of
// records inserted. Note that the records arg may be mutated by src's
// driver InsertMungeFunc.
func (h *Helper) Insert(src *source.Source, tbl string, cols []string, records ...[]any) (affected int64) {
	h.skipUnlessWritable(src)
	if len(records) == 0 {
		return 0
	}

	grip := h.openNew(src)
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, grip)

	drvr := grip.SQLDriver()
	db, err := grip.DB(h.Context)
	require.NoError(h.T, err)

	conn, err := db.Conn(h.Context)
	require.NoError(h.T, err)
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, conn)

	bi, err := drvr.NewBatchInsert(
		h.Context,
		libsq.MsgIngestRecords,
		conn,
		conn,
		src,
		tbl,
		cols,
	)
	require.NoError(h.T, err)

	sendRecords(h.Context, h.T, bi, records)

	close(bi.RecordCh) // Indicate that we're finished writing records

	err = <-bi.ErrCh // Stop for bi to complete
	require.NoError(h.T, err)

	h.T.Logf("Inserted %d rows to %s.%s", bi.Written(), src.Handle, tbl)
	return bi.Written()
}

// sendRecords munges each record and sends it on bi.RecordCh. It fails tb if
// ctx is done or bi stops before every record is sent, closing bi.RecordCh
// first. On success, the caller still owns bi.RecordCh and must close it.
func sendRecords(ctx context.Context, tb testing.TB, bi *driver.BatchInsert, records [][]any) {
	tb.Helper()

	for _, rec := range records {
		require.NoError(tb, bi.Munge(rec))

		select {
		case <-ctx.Done():
			// Should not happen
			close(bi.RecordCh)
			require.NoError(tb, ctx.Err())

		case err := <-bi.ErrCh:
			// Should not happen: the inserter only finishes cleanly after
			// RecordCh is closed, so it has stopped and cannot write the
			// remaining records.
			close(bi.RecordCh)
			require.NoError(tb, err)
			require.FailNow(tb, "batch insert finished before all records were sent")

		case bi.RecordCh <- rec:
		}
	}
}

// CopyTable copies fromTable into a new table toTable. If
// toTable is empty, a unique table name is generated based on
// fromTable. The table name used is returned.
// If dropAfter is true, the table is dropped when t.Cleanup is run.
// If copyData is true, fromTable's data is also copied.
// Constraints (keys, defaults etc.) may not be copied.
//
// TODO: CopyTable should return tablefq.T instead of string.
func (h *Helper) CopyTable(
	dropAfter bool,
	src *source.Source,
	fromTable, toTable tablefq.T,
	copyData bool,
) string {
	h.skipUnlessWritable(src)
	generated := lo.IsEmpty(toTable)
	if generated {
		toTable = fromTable
		toTable.Table = stringz.UniqTableName(fromTable.Table)
	}

	// trackDest records toTable for DiffDB and registers its drop.
	trackDest := func() {
		if toTable.Schema == "" {
			// Record only tables copied into the current/default schema:
			// a table copied into another schema doesn't show up in the
			// current schema's metadata, so DiffDB couldn't verify it.
			h.recordTblCreated(src, toTable.Table)
		}
		if dropAfter {
			// Drop via a clone: the test may change src's Schema or
			// Catalog in place, and the drop must target where the table
			// was created.
			dropSrc := src.Clone()
			h.Cleanup.AddE(func() error { return h.dropTableE(dropSrc, toTable) })
		}
	}

	if generated {
		// A generated name can't belong to an existing table, so track it
		// before copying. Some drivers create the table and then copy the
		// rows in a separate statement (ClickHouse runs CREATE TABLE, then
		// INSERT ... SELECT): if the copy fails partway, the table must
		// still be dropped. The drop is if-exists, so it's harmless if the
		// table was never created.
		trackDest()
	}

	grip := h.openNew(src)
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, grip)

	db, err := grip.DB(h.Context)
	require.NoError(h.T, err)

	copied, err := grip.SQLDriver().CopyTable(
		h.Context,
		db,
		fromTable,
		toTable,
		copyData,
	)
	require.NoError(h.T, err)
	if !generated {
		// An explicitly named destination is tracked only once the copy
		// has succeeded: if the copy failed, the table may be one that
		// already existed, and must not be dropped.
		trackDest()
	}

	h.Log().Debug(
		"Copied table",
		lga.From, fromTable,
		lga.To, toTable,
		"copy_data", copyData,
		lga.Count, copied,
		"drop_after", dropAfter,
	)
	return toTable.Table
}

// DropTable drops tbl from src, if it exists.
func (h *Helper) DropTable(src *source.Source, tbl tablefq.T) {
	h.skipUnlessWritable(src)
	require.NoError(h.T, h.dropTableE(src, tbl))
}

// dropTableE drops tbl from src, if it exists. Unlike DropTable, it returns
// an error instead of failing the test, so that it can be registered with
// h.Cleanup.AddE: a failed drop is reported by Helper.Close, and the
// remaining cleanups still run.
func (h *Helper) dropTableE(src *source.Source, tbl tablefq.T) error {
	grip, err := h.openNewE(h.Context, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, grip)

	db, err := grip.DB(h.Context)
	if err != nil {
		return err
	}

	if err = grip.SQLDriver().DropTable(h.Context, db, tbl, true); err != nil {
		return err
	}
	h.Log().Debug("Dropped table", lga.Target, source.Target(src, tbl.Table))
	return nil
}

// QuerySQL uses libsq.QuerySQL to execute SQL query
// against src, returning a sink to which all records have
// been written. Typically the db arg is nil, and QuerySQL uses the
// same driver.Grip instance as returned by Helper.Open. If db
// is non-nil, it is passed to libsq.QuerySQL (e.g. the query needs to
// execute against a sql.Tx), and the caller is responsible for closing db.
func (h *Helper) QuerySQL(src *source.Source, db sqlz.DB, query string, args ...any) (*RecordSink, error) {
	grip := h.Open(src)

	sink := &RecordSink{}
	recw := output.NewRecordWriterAdapter(h.Context, sink)
	err := libsq.QuerySQL(h.Context, grip, db, recw, nil, query, args...)
	if err != nil {
		return nil, err
	}

	_, err = recw.Wait()
	if err != nil {
		return nil, err
	}
	return sink, nil
}

// ExecStmt runs text, which has one statement, with libsq.ExecStmt. It returns a sink for
// each result.
func (h *Helper) ExecStmt(grip driver.Grip, text string) (res libsq.StmtResult, sinks []*RecordSink, err error) {
	h.T.Helper()
	scripter, ok := grip.SQLDriver().(driver.Scripter)
	require.True(h.T, ok)
	stmt, err := sqlsplit.New(strings.NewReader(text), scripter.ScriptSupport().Rules).Next()
	require.NoError(h.T, err)

	res, err = libsq.ExecStmt(h.Context, grip, stmt, func(int) (libsq.RecordWriter, error) {
		sink := &RecordSink{}
		sinks = append(sinks, sink)
		return output.NewRecordWriterAdapter(h.Context, sink), nil
	})
	return res, sinks, err
}

// QuerySLQ executes the SLQ query. Args are predefined variables for
// substitution.
func (h *Helper) QuerySLQ(query string, args map[string]any) (*RecordSink, error) {
	// h.init()
	// We need to ensure that each of the handles in the query is loaded.
	a, err := ast.Parse(h.Log(), query)
	require.NoError(h.T, err)

	for _, handle := range ast.NewInspector(a).FindHandles() {
		// This triggers handle loading
		_ = h.Source(handle)
	}

	qc := &libsq.QueryContext{
		Collection: h.coll,
		Grips:      h.grips,
		Args:       args,
	}
	return h.QuerySLQWithContext(query, qc)
}

// QuerySLQWithContext executes the query using the caller's sources and options.
func (h *Helper) QuerySLQWithContext(query string, qc *libsq.QueryContext) (*RecordSink, error) {
	sink := &RecordSink{}
	recw := output.NewRecordWriterAdapter(h.Context, sink)

	if err := libsq.ExecSLQ(h.Context, qc, query, recw); err != nil {
		return nil, err
	}

	if _, err := recw.Wait(); err != nil {
		return nil, err
	}

	return sink, nil
}

// ExecSQL is a convenience wrapper for sql.DB.Exec that returns the
// rows affected, failing on any error. Note that ExecSQL uses the
// same Grip instance as returned by h.Open. For sakila.DBX and sakila.BQ, it
// first calls h.DBXWritable or h.BQWritable, so the statement never runs on a
// pinned catalog or dataset.
func (h *Helper) ExecSQL(src *source.Source, query string, args ...any) (affected int64) {
	switch src.Handle {
	case sakila.DBX:
		h.DBXWritable()
	case sakila.BQ:
		h.BQWritable()
	}
	db := h.OpenDB(src)

	res, err := db.ExecContext(h.Context, query, args...)

	require.NoError(h.T, err)

	affected, err = res.RowsAffected()
	require.NoError(h.T, err)

	return affected
}

// InsertDefaultRow executes the equivalent
// of INSERT INTO tbl DEFAULT VALUES.
// It fails if a row was not inserted.
//
// Note that for some driver types, the driver does not
// support DEFAULT values for some col types. For example
// this method may fail for a MySQL column "col_text TEXT NOT NULL",
// as TEXT and BLOB cannot have a DEFAULT value.
func (h *Helper) InsertDefaultRow(src *source.Source, tbl string) {
	h.skipUnlessWritable(src)
	drvr := h.SQLDriverFor(src)
	var query string

	if src.Type() == drivertype.MySQL {
		// One driver had to be different...
		// We could push this mysql-specific logic down to the driver impl
		// but prob not worth the effort just for one driver.
		query = "INSERT INTO " + drvr.Dialect().Enquote(tbl) + " () VALUES ()"
	} else {
		query = "INSERT INTO " + drvr.Dialect().Enquote(tbl) + " DEFAULT VALUES"
	}

	affected := h.ExecSQL(src, query)
	require.Equal(h.T, int64(1), affected)
}

// TruncateTable truncates tbl in src.
func (h *Helper) TruncateTable(src *source.Source, tbl string) (affected int64) {
	h.skipUnlessWritable(src)
	grip := h.openNew(src)
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, grip)

	drvr := h.SQLDriverFor(src)
	require.NotNil(h.T, drvr, "not a SQL driver")

	affected, err := drvr.Truncate(h.Context, src, tbl, true)
	require.NoError(h.T, err)
	return affected
}

// SkipNoTableDDL skips the test if sq can't create, copy, truncate or drop
// tables in src. That's so for Cassandra: see drivers/cassandra.
func (h *Helper) SkipNoTableDDL(src *source.Source) {
	h.T.Helper()
	tu.SkipIf(h.T, src.Type() == drivertype.Cassandra, "Cassandra: sq can't create, copy, truncate or drop tables")
}

// skipUnlessWritable skips the test unless the harness may write to src. A
// write helper calls it before it writes. For sakila.DBX and sakila.BQ, it
// calls h.DBXWritable or h.BQWritable, so that no helper writes to a pinned
// catalog or dataset. For any source, it calls skipIfReadOnly.
//
// Those gates key on the handle, not on the driver type: a source under
// another handle that points at a pinned catalog or dataset isn't gated.
func (h *Helper) skipUnlessWritable(src *source.Source) {
	h.T.Helper()
	h.SkipNoTableDDL(src)
	switch src.Handle {
	case sakila.DBX:
		h.DBXWritable()
	case sakila.BQ:
		h.BQWritable()
	}
	h.skipIfReadOnly(src)
}

// skipIfReadOnly skips the test if src's driver is read-only, because sq's
// writes to such a source return an unsupported error. The built-in
// read-only drivers are the document drivers (CSV, JSON, XLSX and the
// like); there's also the test driver of ReadOnlyProvider.
func (h *Helper) skipIfReadOnly(src *source.Source) {
	h.T.Helper()
	drvr, err := h.Registry().DriverFor(src.Type())
	require.NoError(h.T, err)
	if drvr.DriverMetadata().ReadOnly {
		h.T.Skipf("source %s is read-only: sq doesn't write to it", src.Handle)
	}
}

// ReadOnlyType is the driver type of the test-only read-only driver that
// ReadOnlyProvider provides. The built-in read-only drivers are document
// drivers, which have no SQL driver of their own, so tests of sq's
// read-only handling of a SQL source (driver.Metadata.ReadOnly) use this
// one.
const ReadOnlyType drivertype.Type = "readonly_test"

// ReadOnlyProvider is a driver.Provider for ReadOnlyType, for tests. Its
// driver is the SQL driver that Inner provides for InnerType, except that
// the driver's metadata has type ReadOnlyType and ReadOnly set. A test
// registers it with a driver.Registry, and adds a source of type
// ReadOnlyType whose location suits InnerType.
type ReadOnlyProvider struct {
	Inner     driver.Provider
	InnerType drivertype.Type
}

// DriverFor implements driver.Provider.
func (p *ReadOnlyProvider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != ReadOnlyType {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	drvr, err := p.Inner.DriverFor(p.InnerType)
	if err != nil {
		return nil, err
	}

	sqlDrvr, ok := drvr.(driver.SQLDriver)
	if !ok {
		return nil, errz.Errorf("driver {%s} is not a SQL driver", p.InnerType)
	}
	return readOnlyDriver{SQLDriver: sqlDrvr}, nil
}

// readOnlyDriver is the driver that ReadOnlyProvider provides.
type readOnlyDriver struct {
	driver.SQLDriver
}

// DriverMetadata implements driver.Driver.
func (d readOnlyDriver) DriverMetadata() driver.Metadata {
	md := d.SQLDriver.DriverMetadata()
	md.Type = ReadOnlyType
	md.Description = "Read-only test driver"
	md.ReadOnly = true
	return md
}

// Registry returns the helper's registry instance,
// configured with standard providers.
func (h *Helper) Registry() *driver.Registry {
	h.init()
	return h.registry
}

// Run returns the helper's run instance.
func (h *Helper) Run() *run.Run {
	h.init()
	return h.run
}

// addUserDrivers adds some user drivers to the registry.
func (h *Helper) addUserDrivers() {
	userDriverDefs := DriverDefsFrom(h.T, testsrc.PathDriverDefPpl, testsrc.PathDriverDefRSS)

	// One day we may have more supported user driver genres.
	userDriverImporters := map[string]userdriver.IngestFunc{
		xmlud.Genre: xmlud.Ingest,
	}

	for _, userDriverDef := range userDriverDefs {
		errs := userdriver.ValidateDriverDef(userDriverDef)
		require.Empty(h.T, errs)

		importFn, ok := userDriverImporters[userDriverDef.Genre]
		require.True(h.T, ok, "unsupported genre {%s} for user driver {%s} specified via config",
			userDriverDef.Genre, userDriverDef.Name)

		// For each user driver definition, we register a
		// distinct userdriver.Provider instance.
		udp := &userdriver.Provider{
			Log:       h.Log(),
			DriverDef: userDriverDef,
			IngestFn:  importFn,
			Ingester:  h.grips,
			Files:     h.files,
		}

		h.registry.AddProvider(drivertype.Type(userDriverDef.Name), udp)
		h.files.AddDriverDetectors(udp.Detectors()...)
	}
}

// IsMonotable returns true if src's driver is monotable.
func (h *Helper) IsMonotable(src *source.Source) bool {
	return h.DriverFor(src).DriverMetadata().Monotable
}

// Grips returns the helper's driver.Grips instance.
func (h *Helper) Grips() *driver.Grips {
	h.init()
	return h.grips
}

// Files returns the helper's source.Files instance.
func (h *Helper) Files() *files.Files {
	h.init()
	return h.files
}

// SourceMetadata returns metadata for src.
func (h *Helper) SourceMetadata(src *source.Source) (*metadata.Source, error) {
	grip, err := h.Grips().Open(h.Context, src, driver.ModeReadWrite)
	if err != nil {
		return nil, err
	}

	return grip.SourceMetadata(h.Context, false, driver.WithRowCounts)
}

// TableMetadata returns metadata for src's table.
func (h *Helper) TableMetadata(src *source.Source, tbl string) (*metadata.Table, error) {
	grip, err := h.Grips().Open(h.Context, src, driver.ModeReadWrite)
	if err != nil {
		return nil, err
	}

	return grip.TableMetadata(h.Context, tbl, driver.WithRowCounts)
}

// DiffDB fails the test if it leaves src's tables different from how it
// found them. It takes a snapshot of src's tables now, and registers a
// cleanup that checks them again after the test's own tables have been
// dropped. The checks are performed by package diffdb (see
// testh/diffdb/README.md):
//
//  1. Tables whose name doesn't match the test-generated scratch-table
//     pattern (see IsScratchTableName), such as the sakila tables and
//     views, must be identical before and after, by name and row count.
//     Other tests' scratch tables are ignored.
//  2. Tables created via this Helper (Helper.CreateTable, Helper.CopyTable)
//     must be gone.
//
// The sakila test databases are shared by every test package, and
// "go test ./..." runs those packages in parallel. Ignoring scratch tables
// absorbs other tests' table churn, but a concurrently running test that
// changes a sakila table, or creates a table with a fixed name, still fails
// the first check. Enable DiffDB only for a serial run
// (go test -p 1 -parallel 1).
//
// DiffDB is a no-op for non-SQL sources. It adds considerable overhead to
// test runtime.
//
// If envar SQ_TEST_DIFFDB is true, Helper.Source runs DiffDB on each shared
// container-backed test source (see externalHandles).
func (h *Helper) DiffDB(src *source.Source) {
	if !h.DriverFor(src).DriverMetadata().IsSQL {
		return
	}

	h.T.Logf("Executing DiffDB for %s", src.Handle)

	// Snapshot a clone: a test may change the source in place (for example,
	// setting Schema or Catalog), and the "after" snapshot must read the
	// same schema as the "before" one.
	snapSrc := src.Clone()
	checker, err := diffdb.New(h.Context, diffdb.Config{
		Name:     src.Handle,
		Snapshot: func(ctx context.Context) ([]diffdb.Table, error) { return h.diffDBSnapshot(ctx, snapSrc) },
		Ignore:   IsScratchTableName,
		Created:  func() []string { return h.createdTblsFor(src) },
	})
	require.NoError(h.T, err)

	// Registered on h.Cleanup now, before the test registers the drops for
	// its own tables, so that (LIFO) it runs after them. Verify never calls
	// FailNow, so a failure doesn't abort the rest of the cleanup chain.
	h.Cleanup.Add(func() { checker.Verify(h.Context, h.T) })
}

// diffDBSnapshot returns src's tables and their row counts, for DiffDB. It
// returns errors rather than failing the test, because it runs from the
// cleanup chain, where FailNow would skip the remaining cleanups.
func (h *Helper) diffDBSnapshot(ctx context.Context, src *source.Source) ([]diffdb.Table, error) {
	grip, err := h.openNewE(ctx, src)
	if err != nil {
		return nil, err
	}
	defer lg.WarnIfCloseError(h.Log(), lgm.CloseDB, grip)

	md, err := grip.SourceMetadata(ctx, false, driver.WithRowCounts)
	if err != nil {
		return nil, err
	}

	tbls := make([]diffdb.Table, 0, len(md.Tables))
	for _, tbl := range md.Tables {
		tbls = append(tbls, diffdb.Table{Name: tbl.Name, RowCount: tbl.RowCount})
	}
	return tbls, nil
}

// recordTblCreated records that tbl was created on src via this Helper.
// DiffDB uses the record to verify that the test dropped its own tables.
func (h *Helper) recordTblCreated(src *source.Source, tbl string) {
	h.createdTblsMu.Lock()
	defer h.createdTblsMu.Unlock()
	if h.createdTbls == nil {
		h.createdTbls = map[string][]string{}
	}
	h.createdTbls[src.Handle] = append(h.createdTbls[src.Handle], tbl)
}

// createdTblsFor returns the names of tables created on src via this
// Helper. See Helper.recordTblCreated.
func (h *Helper) createdTblsFor(src *source.Source) []string {
	h.createdTblsMu.Lock()
	defer h.createdTblsMu.Unlock()
	return slices.Clone(h.createdTbls[src.Handle])
}

// scratchTableNameRe matches table names produced by stringz.UniqTableName
// ("<base>__<8 chars>") and stringz.UniqSuffix ("<base>_<8 chars>"), where
// the 8 chars are a stringz.Uniq8 token: a leading letter from
// stringz.CharsetAlphaLower followed by 7 chars from
// stringz.CharsetAlphanumericLower (ambiguous chars such as "i", "o" and "1"
// are excluded). The character classes are built from those exported
// constants so the pattern can't silently drift if the uniq charset changes.
// No sakila table or view name matches this pattern. The match is
// case-insensitive because some backends (e.g. Oracle) store unquoted
// identifiers upper-case.
var scratchTableNameRe = regexp.MustCompile(uniqSuffixPattern("_"))

// uniqSuffixPattern returns a regex matching a name ending in sep followed by
// a stringz.Uniq8 token (leading CharsetAlphaLower letter + 7
// CharsetAlphanumericLower chars). Both charsets are pure ASCII alphanumerics,
// so they are safe to embed directly in a regex character class.
func uniqSuffixPattern(sep string) string {
	return `(?i)^.+` + regexp.QuoteMeta(sep) +
		`[` + stringz.CharsetAlphaLower + `][` + stringz.CharsetAlphanumericLower + `]{7}$`
}

// IsScratchTableName reports whether name looks like a test-generated
// scratch table name. See scratchTableNameRe.
//
// A test that checks each table of a shared source must skip these tables:
// other tests create and drop them at any time, so a table can be dropped
// while its metadata is being read.
func IsScratchTableName(name string) bool {
	return scratchTableNameRe.MatchString(name)
}

// sakilaSweepTables are the tables that isSakilaDB requires.
var sakilaSweepTables = []string{sakila.TblActor, sakila.TblFilmActor, sakila.TblPayment}

// isSakilaDB reports whether db's current schema holds the sakila tables
// listed in sakilaSweepTables. The stale scratch-table sweep uses it to
// avoid dropping tables in a database that isn't a sakila fixture.
func isSakilaDB(ctx context.Context, drvr driver.SQLDriver, db sqlz.DB) (bool, error) {
	for _, tbl := range sakilaSweepTables {
		exists, err := drvr.TableExists(ctx, db, tbl)
		if err != nil {
			return false, err
		}
		if !exists {
			return false, nil
		}
	}
	return true, nil
}

// envScratchSweep is the envar that enables the stale scratch-table sweep
// performed by Helper.Source for external test sources. The sweep is off by
// default; set the envar to true to enable it.
const envScratchSweep = "SQ_TEST_SCRATCH_SWEEP"

var (
	// staleScratchTableNameRe matches table names produced by
	// stringz.UniqTableName ("<base>__<8 chars>"). It is deliberately
	// stricter than scratchTableNameRe (it requires the double
	// underscore) because the sweep drops tables: it must never match
	// anything but the harness's own generated names. Like
	// scratchTableNameRe, its uniq-token character classes are derived
	// from the exported stringz charsets.
	staleScratchTableNameRe = regexp.MustCompile(uniqSuffixPattern("__"))

	// scratchSweeps maps source handle to the *sweepState that guards the
	// stale scratch-table sweep for that handle. The per-handle mutex
	// provides the ordering that Helper.Source relies on: a concurrent
	// caller for the same handle blocks until the in-flight sweep
	// completes, so no test proceeds while its source is still being
	// swept, while callers for other handles are unaffected.
	scratchSweeps sync.Map // handle -> *sweepState
)

// sweepState guards the stale-table sweep for a single handle so it runs at
// most once per process. Unlike sync.Once, it only latches done=true when a
// sweep actually completes its schema enumeration: a sweep that fails on
// transient I/O (a dropped connection, a context deadline) leaves done=false,
// so the next caller retries rather than the sweep being permanently skipped
// for the rest of the process.
type sweepState struct {
	mu   sync.Mutex
	done bool
}

// staleScratchTableQuery returns a query that selects the names of tables
// created more than an hour ago in the current schema, or empty string if
// typ isn't swept. "Current schema" is each backend's analogue of where
// unqualified table names resolve: MySQL and ClickHouse scope to the current
// database, MSSQL to the caller's default schema, and Databricks to the
// current catalog and schema.
//
// Each query must select exactly the tables that the driver's DropTable
// drops when given the returned name, unqualified. In particular, only base
// tables: ClickHouse lists views, materialized views and dictionaries in
// system.tables, Databricks lists views, materialized views and others in
// information_schema.tables, and DROP TABLE doesn't drop a view.
//
// Not swept:
//
//   - Postgres, SQLite, rqlite and Cassandra, which don't expose table creation
//     time.
//   - Oracle. Its DropTable upper-cases the name, and its catalog
//     comparisons follow session settings (NLS_COMP, NLS_SORT, the current
//     schema), so making the selected table provably the dropped one takes
//     several session-dependent safeguards. Leftover Oracle scratch tables
//     on a long-lived container aren't reaped.
//   - BigQuery. Tests write only to a run dataset, whose tables expire.
func staleScratchTableQuery(typ drivertype.Type) string {
	switch typ { //nolint:exhaustive
	case drivertype.MySQL:
		return `SELECT table_name FROM information_schema.tables
WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE'
AND create_time IS NOT NULL AND create_time < NOW() - INTERVAL 1 HOUR`
	case drivertype.MSSQL:
		return `SELECT name FROM sys.tables
WHERE schema_id = SCHEMA_ID() AND create_date < DATEADD(HOUR, -1, SYSDATETIME())`
	case drivertype.ClickHouse:
		return `SELECT name FROM system.tables WHERE database = currentDatabase()
AND NOT is_temporary AND engine NOT IN ('View', 'MaterializedView', 'Dictionary')
AND metadata_modification_time < now() - INTERVAL 1 HOUR`
	case drivertype.Databricks:
		return `SELECT table_name FROM information_schema.tables
WHERE table_catalog = current_catalog() AND table_schema = current_schema()
AND table_type IN ('MANAGED', 'EXTERNAL')
AND created < current_timestamp() - INTERVAL 1 HOUR`
	default:
		return ""
	}
}

// sweepStaleScratchTables drops stale scratch tables from src, which must
// be one of the external (container-backed) test sources, never a
// user-configured source.
//
// Tests create scratch tables on the shared sakila containers using names
// from stringz.UniqTableName. The drops are registered via t.Cleanup, but
// cleanup doesn't survive a killed test process (SIGKILL, Ctrl-C during
// cleanup, IDE stop button), so stray tables accumulate on long-lived
// containers. This sweep reaps them: at most once per process per handle,
// it drops tables in the current schema whose name matches the harness's
// generated-name pattern and whose creation time (per backend metadata) is
// more than an hour old. The age threshold ensures the sweep never races a
// concurrently running test process: no test keeps a scratch table alive
// for anywhere near that long. Only MySQL, SQL Server, ClickHouse and
// Databricks are swept (see staleScratchTableQuery), and Databricks only on
// a run catalog (see Helper.DBXWritable).
//
// The sweep drops tables, and the name pattern and age show only that a
// table looks harness-generated, not that the harness created it. A
// handle's location comes from an envar or a config file, so it could
// point at a database that isn't a disposable fixture. So the sweep is off
// unless envar SQ_TEST_SCRATCH_SWEEP is true, and it skips a database that
// doesn't hold the sakila tables (see isSakilaDB). That check doesn't prove
// ownership either: a sakila copy with other tables added passes it. The
// envar is for disposable sakila containers only (see docs/SAKILA.md).
//
// The sweep is best-effort housekeeping: errors are logged, never failed.
//
// sweepStaleScratchTables is called by Helper.Source without h.mu held,
// because the sweep performs slow database I/O. It synchronizes via
// scratchSweeps instead: the sweep runs at most once successfully per
// process per handle, and a concurrent call for the same handle blocks
// until the in-flight sweep completes, so the caller never returns a source
// whose sweep is still running. A sweep that fails to enumerate the schema
// is retried by the next caller (see sweepState).
func (h *Helper) sweepStaleScratchTables(src *source.Source) {
	if !proj.BoolEnvar(envScratchSweep) {
		return
	}

	query := staleScratchTableQuery(src.Type())
	if query == "" {
		return
	}

	if src.Type() == drivertype.Databricks {
		// As for the tests, only a run catalog is the harness's to write
		// to. loadSource has already set h.dbxCatalog.
		h.mu.Lock()
		catalog := h.dbxCatalog
		h.mu.Unlock()
		if !dbxfixture.IsRunCatalog(catalog) {
			return
		}
	}

	v, _ := scratchSweeps.LoadOrStore(src.Handle, &sweepState{})
	st := v.(*sweepState)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.done {
		return
	}
	// Latch done only when the sweep enumerated the schema. Individual
	// drop failures are best-effort and don't prevent latching; an
	// enumeration failure (open/query/scan) leaves done=false to retry.
	st.done = h.doSweepStaleScratchTables(src, query)
}

// doSweepStaleScratchTables performs the actual sweep I/O for
// sweepStaleScratchTables, which guards it with the once-per-process-
// per-handle scratchSweeps mechanism. It returns true once it has
// successfully enumerated the schema (whether or not any tables were
// dropped); a false return means an enumeration step failed and the sweep
// should be retried by a later caller. Individual table-drop failures are
// best-effort and logged, and do not affect the return value.
func (h *Helper) doSweepStaleScratchTables(src *source.Source, query string) bool {
	log := h.Log().With(lga.Handle, src.Handle)
	drvr := h.SQLDriverFor(src)
	grip, err := drvr.Open(h.Context, src, driver.ModeReadWrite)
	if err != nil {
		log.Warn("Scratch table sweep: failed to open source", lga.Err, err)
		return false
	}
	defer lg.WarnIfCloseError(log, lgm.CloseDB, grip)

	db, err := grip.DB(h.Context)
	if err != nil {
		log.Warn("Scratch table sweep: failed to get DB", lga.Err, err)
		return false
	}

	isSakila, err := isSakilaDB(h.Context, drvr, db)
	if err != nil {
		log.Warn("Scratch table sweep: failed to check for sakila tables", lga.Err, err)
		return false
	}
	if !isSakila {
		// Latch done: the database won't grow sakila tables mid-run.
		log.Warn("Scratch table sweep: skipped: the database doesn't hold the sakila tables")
		return true
	}

	rows, err := db.QueryContext(h.Context, query)
	if err != nil {
		log.Warn("Scratch table sweep: query failed", lga.Err, err)
		return false
	}
	defer lg.WarnIfCloseError(log, lgm.CloseDBRows, rows)

	var stale []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			log.Warn("Scratch table sweep: scan failed", lga.Err, err)
			return false
		}
		if staleScratchTableNameRe.MatchString(name) {
			stale = append(stale, name)
		}
	}
	if err = rows.Err(); err != nil {
		log.Warn("Scratch table sweep: rows error", lga.Err, err)
		return false
	}

	for _, name := range stale {
		if err = drvr.DropTable(h.Context, db, tablefq.New(name), true); err != nil {
			log.Warn("Scratch table sweep: drop failed", lga.Table, name, lga.Err, err)
			continue
		}
		h.T.Logf("Swept stale scratch table %s.%s", src.Handle, name)
	}
	return true
}

func mustLoadCollection(ctx context.Context, tb testing.TB) *source.Collection { //nolint:thelper
	// Start the fixture server before any handle is resolved, so that
	// test.sq.yml's ${env:SQ_TEST_FIXTURE_URL} placeholder has a value by the
	// time it is expanded. This is guaranteed: mustLoadCollection is the only
	// producer of h.coll, and h.Source is its only caller, so no handle can be
	// resolved before this call returns.
	fixtsrv.BaseURL()

	path := proj.Abs(testsrc.PathTestConfig)
	if override := strings.TrimSpace(os.Getenv(proj.EnvTestConfigFile)); override != "" {
		// A relative SQ_TEST_CONFIG_FILE is resolved against the test
		// process's working directory, which under `go test` is the package
		// dir (so it differs per package). Prefer an absolute path.
		abs, err := filepath.Abs(override)
		require.NoError(tb, err)
		path = abs
	}

	store := &yamlstore.Store{
		Path:            path,
		OptionsRegistry: &options.Registry{},
	}
	cli.RegisterDefaultOpts(store.OptionsRegistry)

	cfg, err := store.Load(ctx)
	require.NoError(tb, err)
	require.NotNil(tb, cfg)
	require.NotNil(tb, cfg.Collection)

	return cfg.Collection
}

// DriverDefsFrom builds DriverDef values from cfg files.
func DriverDefsFrom(tb testing.TB, cfgFiles ...string) []*userdriver.DriverDef {
	tb.Helper()
	var userDriverDefs []*userdriver.DriverDef
	for _, f := range cfgFiles {
		ext := &config.Ext{}
		require.NoError(tb, ioz.UnmarshallYAML(proj.ReadFile(f), ext))
		userDriverDefs = append(userDriverDefs, ext.UserDrivers...)
	}
	return userDriverDefs
}

// DriverDetectors returns the common set of TypeDetectorFuncs.
func DriverDetectors() []files.TypeDetectFunc {
	return []files.TypeDetectFunc{
		files.DetectMagicNumber,
		xlsx.DetectXLSX,
		csv.DetectCSVOrTSV,
		json.DetectJSON(1000),
		json.DetectJSONA(1000),
		json.DetectJSONL(1000),
		parquet.DetectParquet,
	}
}

// SetBuildVersion sets the build version for the lifecycle
// of test t.
func SetBuildVersion(tb testing.TB, vers string) {
	tb.Helper()
	prevVers := buildinfo.Version
	tb.Setenv(buildinfo.EnvOverrideVersion, vers)
	buildinfo.Version = vers
	tb.Cleanup(func() {
		buildinfo.Version = prevVers
	})
}

// TempLockfile returns a lockfile.Lockfile that uses a temp file.
func TempLockfile(tb testing.TB) lockfile.Lockfile {
	tb.Helper()
	return lockfile.Lockfile(tu.TempFile(tb, "pid.lock"))
}

// TempLockFunc returns a lockfile.LockFunc that uses a temp file.
func TempLockFunc(tb testing.TB) lockfile.LockFunc {
	tb.Helper()
	return func(ctx context.Context) (unlock func(), err error) {
		lock := TempLockfile(tb)
		timeout := config.OptConfigLockTimeout.Default()
		if err = lock.Lock(ctx, timeout); err != nil {
			return nil, err
		}

		return func() {
			if err := lock.Unlock(); err != nil {
				tb.Logf("failed to release temp lock: %v", err)
			}
		}, nil
	}
}

// ExtractHandlesFromQuery returns all handles mentioned in the query.
// If failOnErr is true, the test will fail on any parse error; otherwise,
// the test will log the error and return an empty slice.
func ExtractHandlesFromQuery(tb testing.TB, query string, failOnErr bool) []string {
	tb.Helper()
	a, err := ast.Parse(lg.Discard(), query)
	if err != nil {
		if failOnErr {
			require.NoError(tb, err)
			return nil
		}
		tb.Logf("Failed to parse query: >> %s << : %v", query, err)
		return []string{}
	}

	return ast.ExtractHandles(a)
}

// NewActorSource returns a new *source.Source for a copy of the Sakila
// actor.csv datafile, using the given handle. The copy is in a tu.TempDir,
// which governs its removal.
func NewActorSource(tb testing.TB, handle string) *source.Source {
	tb.Helper()

	require.NoError(tb, source.ValidHandle(handle))
	loc := filepath.Join(tu.TempDir(tb), "actor.csv")
	err := ioz.CopyFile(
		loc,
		proj.Abs("drivers/csv/testdata/sakila-csv/actor.csv"),
		true,
	)
	require.NoError(tb, err)

	return &source.Source{
		Handle:   handle,
		Location: location.Parse(drivertype.CSV, loc),
	}
}

// NewSakilaSource returns a new *source.Source for a copy of the Sakila
// SQLite database, using the given handle. The copy is in a tu.TempDir,
// which governs its removal.
func NewSakilaSource(tb testing.TB, handle string) *source.Source {
	tb.Helper()
	require.NoError(tb, source.ValidHandle(handle))
	loc := filepath.Join(tu.TempDir(tb), "sakila.db")
	err := ioz.CopyFile(
		loc,
		proj.Abs("drivers/sqlite3/testdata/sakila.db"),
		true,
	)
	require.NoError(tb, err)

	return &source.Source{
		Handle:   handle,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+loc),
	}
}

// DuckDBType returns the drivertype.Type value for DuckDB. Exists so
// external tests can avoid importing drivertype directly when their
// only use of it is to construct DuckDB sources.
func DuckDBType() drivertype.Type {
	return drivertype.DuckDB
}

// MakeDuckDBSource builds a *source.Source for a file-backed DuckDB
// database at path, with the given handle. Intended for tests that
// need an ad-hoc source without going through a Collection.
func MakeDuckDBSource(handle, path string) *source.Source {
	return &source.Source{
		Handle:   handle,
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+path),
	}
}

// newSecretRegistry builds the secret.Registry used by the test harness's
// Grips. It registers the same ${scheme:path} resolvers as the production
// CLI (see cli/run.go) so test source Locations resolve placeholders at
// connect time exactly as production does. Kept inline (not a shared package)
// because the test sources realistically only use ${env:...}; if a third
// consumer ever appears, extract a shared builder then.
func newSecretRegistry() *secret.Registry {
	reg := secret.NewRegistry()
	reg.Register("keyring", keyring.NewStore())
	reg.Register("env", env.NewResolver())
	reg.Register("file", file.NewResolver())
	reg.Register("op", op.NewResolver())
	return reg
}
