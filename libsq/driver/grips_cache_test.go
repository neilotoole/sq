package driver_test

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/tu"
)

// openRecord captures what fakeDriver.Open observed for one invocation.
type openRecord struct {
	loc      string
	readOnly bool
	explicit bool
}

// fakeDriver implements driver.Driver, recording each Open invocation
// and the access mode it was passed.
type fakeDriver struct {
	mu        sync.Mutex
	opens     []openRecord
	grips     []*fakeGrip
	failOpens int   // if >0, the next Open returns an error and decrements this.
	openErr   error // the error for failOpens; if nil, a generic error.
}

func (d *fakeDriver) Open(_ context.Context, src *source.Source, mode driver.AccessMode) (driver.Grip, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failOpens > 0 {
		d.failOpens--
		if d.openErr != nil {
			return nil, d.openErr
		}
		return nil, errors.New("fakeDriver: forced open failure")
	}
	d.opens = append(d.opens, openRecord{
		loc:      src.Location,
		readOnly: mode.IsReadOnly(),
		explicit: mode == driver.ModeReadOnlyExplicit,
	})
	g := &fakeGrip{src: src}
	d.grips = append(d.grips, g)
	return g, nil
}

func (d *fakeDriver) Ping(_ context.Context, _ *source.Source, _ driver.AccessMode) error { return nil }

func (d *fakeDriver) DriverMetadata() driver.Metadata { return driver.Metadata{} }

func (d *fakeDriver) ValidateSource(src *source.Source) (*source.Source, error) { return src, nil }

// openCount returns the number of Open invocations so far.
func (d *fakeDriver) openCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.opens)
}

// fakeProvider maps every driver type to the single fake driver.
type fakeProvider struct {
	drvr *fakeDriver
}

func (p *fakeProvider) DriverFor(_ drivertype.Type) (driver.Driver, error) {
	return p.drvr, nil
}

// fakeGrip is a minimal driver.Grip.
type fakeGrip struct {
	src    *source.Source
	mu     sync.Mutex
	closed bool
}

// errFakeGrip is returned by the fakeGrip methods the tests never invoke.
var errFakeGrip = errors.New("fakeGrip: not implemented")

func (g *fakeGrip) DB(_ context.Context) (*sql.DB, error) { return nil, errFakeGrip }

func (g *fakeGrip) SQLDriver() driver.SQLDriver { return nil }

func (g *fakeGrip) Source() *source.Source { return g.src }

func (g *fakeGrip) SourceMetadata(_ context.Context, _ bool) (*metadata.Source, error) {
	return nil, errFakeGrip
}

func (g *fakeGrip) TableMetadata(_ context.Context, _ string) (*metadata.Table, error) {
	return nil, errFakeGrip
}

func (g *fakeGrip) DBSemver(_ context.Context) (string, error) {
	return "", errFakeGrip
}

func (g *fakeGrip) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	return nil
}

func (g *fakeGrip) isClosed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}

func newFakeGrips(reg *secret.Registry) (*driver.Grips, *fakeDriver) {
	drvr := &fakeDriver{}
	return driver.NewGrips(&fakeProvider{drvr: drvr}, nil, reg, nil), drvr
}

func TestGrips_Reset(t *testing.T) {
	gs, drvr := newFakeGrips(nil)
	src := &source.Source{Handle: "@fake", Type: drivertype.Pg}
	first, err := gs.Open(t.Context(), src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.NoError(t, gs.Reset())
	require.True(t, first.(*fakeGrip).isClosed())
	second, err := gs.Open(t.Context(), src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.Equal(t, 2, drvr.openCount())
	require.False(t, second.(*fakeGrip).isClosed())
	require.NoError(t, gs.Close())
	require.True(t, second.(*fakeGrip).isClosed())
}

// TestGrips_Open_ReadOnlyModeKeysCache verifies that the Grips cache
// distinguishes read-write, implicit read-only, and explicit read-only
// opens of the same source (gh #779). Previously the cache was keyed on
// handle alone, so whichever mode opened first was silently returned to
// every subsequent caller, and correctness depended on call-site
// ordering discipline (e.g. cli/cmd_sql.go opening the RW destination
// grip before the RO query grips).
func TestGrips_Open_ReadOnlyModeKeysCache(t *testing.T) {
	newSrc := func() *source.Source {
		return &source.Source{
			Handle:   "@fake",
			Type:     drivertype.Pg,
			Location: "postgres://alice:pw@db/sakila",
		}
	}

	t.Run("ro then rw", func(t *testing.T) {
		gs, drvr := newFakeGrips(nil)
		ctx := context.Background()

		gripRO, err := gs.Open(ctx, newSrc(), driver.ModeReadOnly)
		require.NoError(t, err)
		gripRW, err := gs.Open(ctx, newSrc(), driver.ModeReadWrite)
		require.NoError(t, err)

		require.NotSame(t, gripRO, gripRW,
			"RW open after RO open must not return the RO grip")
		require.Equal(t, 2, drvr.openCount())
		require.True(t, drvr.opens[0].readOnly)
		require.False(t, drvr.opens[1].readOnly,
			"second open must reach the driver without the read-only hint")

		// Repeat opens in each mode hit the per-mode cache entries.
		again, err := gs.Open(ctx, newSrc(), driver.ModeReadOnly)
		require.NoError(t, err)
		require.Same(t, gripRO, again)
		again, err = gs.Open(ctx, newSrc(), driver.ModeReadWrite)
		require.NoError(t, err)
		require.Same(t, gripRW, again)
		require.Equal(t, 2, drvr.openCount())

		// Close must release every coexisting grip.
		require.NoError(t, gs.Close())
		for i, g := range drvr.grips {
			require.True(t, g.isClosed(), "grip %d not closed", i)
		}
	})

	t.Run("rw then ro", func(t *testing.T) {
		gs, drvr := newFakeGrips(nil)
		ctx := context.Background()

		gripRW, err := gs.Open(ctx, newSrc(), driver.ModeReadWrite)
		require.NoError(t, err)
		gripRO, err := gs.Open(ctx, newSrc(), driver.ModeReadOnly)
		require.NoError(t, err)

		require.NotSame(t, gripRW, gripRO,
			"RO open after RW open must not return the RW grip")
		require.Equal(t, 2, drvr.openCount())
		require.False(t, drvr.opens[0].readOnly)
		require.True(t, drvr.opens[1].readOnly,
			"second open must reach the driver with the read-only hint")

		require.NoError(t, gs.Close())
		for i, g := range drvr.grips {
			require.True(t, g.isClosed(), "grip %d not closed", i)
		}
	})

	t.Run("explicit ro distinct from implicit ro", func(t *testing.T) {
		// DuckDB treats an explicit --readonly hint more forcefully than
		// the implicit hint (it overrides access_mode=AUTOMATIC on the
		// location, see gh #803), so the two hints can produce different
		// connections and must not share a cache entry.
		gs, drvr := newFakeGrips(nil)
		ctx := context.Background()

		gripImplicit, err := gs.Open(ctx, newSrc(), driver.ModeReadOnly)
		require.NoError(t, err)
		gripExplicit, err := gs.Open(ctx, newSrc(), driver.ModeReadOnlyExplicit)
		require.NoError(t, err)

		require.NotSame(t, gripImplicit, gripExplicit)
		require.Equal(t, 2, drvr.openCount())
		require.False(t, drvr.opens[0].explicit)
		require.True(t, drvr.opens[1].explicit)

		require.NoError(t, gs.Close())
	})
}

func TestGrips_Open_NamespaceKeysCache(t *testing.T) {
	gs, drvr := newFakeGrips(nil)
	ctx := context.Background()
	src := &source.Source{Handle: "@fake", Type: drivertype.Pg, Location: "postgres://alice@db/sakila"}

	original, err := gs.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err)
	src.Catalog = "postgres"
	override, err := gs.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.NotSame(t, original, override)
	require.Empty(t, original.Source().Catalog)
	require.Equal(t, "postgres", override.Source().Catalog)

	src.Schema = "reports"
	withSchema, err := gs.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.NotSame(t, override, withSchema)
	require.Empty(t, override.Source().Schema)
	require.Equal(t, "reports", withSchema.Source().Schema)

	src.Schema = ""
	again, err := gs.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.Same(t, override, again)
	src.Catalog = ""
	again, err = gs.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.Same(t, original, again)
	require.Equal(t, "postgres", override.Source().Catalog)
	require.Equal(t, "reports", withSchema.Source().Schema)
	require.Equal(t, 3, drvr.openCount())

	require.NoError(t, gs.Close())
	for _, grip := range drvr.grips {
		require.True(t, grip.isClosed())
	}
}

// TestGrips_Open_CacheHitSkipsSecretResolution verifies that a Grips
// cache hit returns before secret resolution runs (gh #779). Previously
// doOpen resolved secrets before consulting the cache, so every Open of
// an already-open source (e.g. one call per table during inspect) paid
// for resolution again. The second Open below must not invoke the
// resolver again: the handle, namespace overrides, and mode identify the grip.
func TestGrips_Open_CacheHitSkipsSecretResolution(t *testing.T) {
	resolver := &captureResolver{value: "hunter2"}
	reg := secret.NewRegistry()
	reg.Register("keyring", resolver)

	gs, drvr := newFakeGrips(reg)
	src := &source.Source{
		Handle:   "@fake",
		Type:     drivertype.Pg,
		Location: "postgres://alice:${keyring:pw}@db/sakila",
	}

	ctx := context.Background()

	grip1, err := gs.Open(ctx, src, driver.ModeReadWrite)
	require.NoError(t, err)
	require.Equal(t, []string{"pw"}, resolver.calls)
	require.Equal(t, 1, drvr.openCount())
	require.Equal(t, "postgres://alice:hunter2@db/sakila", drvr.opens[0].loc,
		"driver must receive the resolved location")

	grip2, err := gs.Open(ctx, src, driver.ModeReadWrite)
	require.NoError(t, err)
	require.Same(t, grip1, grip2)
	require.Equal(t, []string{"pw"}, resolver.calls,
		"cache hit must not invoke secret resolution again")
	require.Equal(t, 1, drvr.openCount())

	require.NoError(t, gs.Close())
}

// TestGrips_Open_ErrorNotCached verifies that a failed Open does not poison
// the cache, unless it timed out (see TestGrips_Open_TimeoutRemembered): a later Open for the same cache key retries the driver rather
// than replaying the earlier error. (The secret layer tests the analogous
// "failures not cached" property; this pins it for the grip cache.)
func TestGrips_Open_ErrorNotCached(t *testing.T) {
	gs, drvr := newFakeGrips(nil)
	drvr.failOpens = 1 // fail the first Open, succeed thereafter.
	ctx := context.Background()
	newSrc := func() *source.Source {
		return &source.Source{
			Handle:   "@fake",
			Type:     drivertype.Pg,
			Location: "postgres://alice:pw@db/sakila",
		}
	}

	_, err := gs.Open(ctx, newSrc(), driver.ModeReadWrite)
	require.Error(t, err, "first open should fail")

	grip, err := gs.Open(ctx, newSrc(), driver.ModeReadWrite)
	require.NoError(t, err,
		"retry after a failed open must reach the driver again, not a cached error")
	require.NotNil(t, grip)
	require.Equal(t, 1, drvr.openCount(),
		"only the successful open is recorded; the failed one cached nothing")

	require.NoError(t, gs.Close())
}

// TestGrips_Open_TimeoutRemembered verifies that Open doesn't try again to
// connect to a source that didn't answer in time, so that each later use of an
// unreachable source doesn't wait for the full timeout (gh #1574).
func TestGrips_Open_TimeoutRemembered(t *testing.T) {
	newSrc := func() *source.Source {
		return &source.Source{Handle: "@fake", Type: drivertype.Pg, Location: "postgres://alice:pw@db/sakila"}
	}
	// failFirst returns a Grips whose first Open has failed with openErr. The
	// driver opens any source after that.
	failFirst := func(t *testing.T, ctx context.Context, openErr error) (*driver.Grips, *fakeDriver) {
		t.Helper()
		gs, drvr := newFakeGrips(nil)
		drvr.failOpens = 1
		drvr.openErr = openErr
		_, err := gs.Open(ctx, newSrc(), driver.ModeReadOnly)
		require.ErrorIs(t, err, openErr)
		return gs, drvr
	}
	ctxTimeout := errz.Wrap(context.DeadlineExceeded, "open ping @fake")

	t.Run("same source", func(t *testing.T) {
		testCases := map[string]error{
			"context": ctxTimeout,
			"network": errz.Wrap(&net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, "open ping @fake"),
		}
		for name, openErr := range testCases {
			t.Run(name, func(t *testing.T) {
				gs, drvr := failFirst(t, t.Context(), openErr)
				_, err := gs.Open(t.Context(), newSrc(), driver.ModeReadOnly)
				require.ErrorIs(t, err, openErr)
				require.Zero(t, drvr.openCount(), "the driver must not be asked to open the source again")
			})
		}
	})

	t.Run("after reset", func(t *testing.T) {
		gs, drvr := failFirst(t, t.Context(), ctxTimeout)
		require.NoError(t, gs.Reset())
		_, err := gs.Open(t.Context(), newSrc(), driver.ModeReadOnly)
		require.NoError(t, err)
		require.Equal(t, 1, drvr.openCount())
	})

	t.Run("other source", func(t *testing.T) {
		testCases := map[string]func(src *source.Source){
			"handle":   func(src *source.Source) { src.Handle = "@other" },
			"schema":   func(src *source.Source) { src.Schema = "other" },
			"location": func(src *source.Source) { src.Location = "postgres://alice:pw@other/sakila" },
		}
		for name, change := range testCases {
			t.Run(name, func(t *testing.T) {
				gs, drvr := failFirst(t, t.Context(), ctxTimeout)
				src := newSrc()
				change(src)
				_, err := gs.Open(t.Context(), src, driver.ModeReadOnly)
				require.NoError(t, err)
				require.Equal(t, 1, drvr.openCount())
			})
		}
	})

	// The caller's own deadline, rather than the source, ended the open.
	t.Run("caller deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 0)
		defer cancel()
		gs, drvr := failFirst(t, ctx, ctxTimeout)
		_, err := gs.Open(t.Context(), newSrc(), driver.ModeReadOnly)
		require.NoError(t, err)
		require.Equal(t, 1, drvr.openCount())
	})
}

// TestGrips_ScratchSourceSecretsResolved verifies that a configured scratch
// source ("sq scratch @handle") has the placeholders in its location
// resolved before the driver opens it, as Open does for any source (gh
// #1792), and that a placeholder that can't be resolved fails the open.
func TestGrips_ScratchSourceSecretsResolved(t *testing.T) {
	ctx := context.Background()
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })

	scratchDir := tu.TempDir(t, "scratch")
	scratchDSN := "sqlite3://" + filepath.ToSlash(filepath.Join(scratchDir, "scratch.db"))
	resolver := &captureResolver{value: scratchDSN}
	reg := secret.NewRegistry()
	reg.Register("keyring", resolver)

	scratchLoc := "${keyring:scratch_dsn}"
	scratchSrcFn := func(_ context.Context, _ string) (*source.Source, func() error, error) {
		return &source.Source{Handle: "@scratch", Type: drivertype.SQLite, Location: scratchLoc}, nil, nil
	}
	drvr := &fakeDriver{}
	gs := driver.NewGrips(&fakeProvider{drvr: drvr}, fs, reg, scratchSrcFn)
	t.Cleanup(func() { require.NoError(t, gs.Close()) })

	_, err = gs.OpenEphemeral(ctx)
	require.NoError(t, err)
	_, err = gs.OpenJoin(ctx, &source.Source{
		Handle:   "@a",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + filepath.ToSlash(filepath.Join(scratchDir, "a.db")),
	})
	require.NoError(t, err)

	csvPath := filepath.Join(tu.TempDir(t, "csv"), "data.csv")
	csvSrc := &source.Source{Handle: "@csv", Type: drivertype.CSV, Location: csvPath}
	require.NoError(t, os.WriteFile(csvSrc.Location, []byte("a\n1\n"), 0o600))
	ingestGrip, err := gs.OpenIngest(ctx, csvSrc, driver.ModeReadOnly, false,
		func(context.Context, driver.Grip) error { return nil })
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ingestGrip.Close()) })

	require.Equal(t, 3, drvr.openCount())
	for _, open := range drvr.opens {
		require.Equal(t, scratchDSN, open.loc,
			"the driver must receive the resolved scratch location")
	}

	scratchLoc = "${nosuchscheme:scratch_dsn}"
	_, err = gs.OpenEphemeral(ctx)
	require.Error(t, err)
	require.Equal(t, 3, drvr.openCount(), "an unresolvable scratch location must not reach the driver")
}
