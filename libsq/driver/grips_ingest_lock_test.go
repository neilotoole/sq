package driver_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

// ingestTester opens ingest grips over a fake driver. Its scratch sources
// create the cache DB file, as a real ingest does, so that a later
// OpenIngest finds the cache valid.
type ingestTester struct {
	ctx context.Context
	fs  *files.Files
	gs  *driver.Grips

	// src is a CSV file source.
	src *source.Source

	// dbPaths are the paths of the cache DBs created, in order.
	dbPaths []string

	// ingests is the number of times an ingest func ran.
	ingests int
}

func newIngestTester(t *testing.T) *ingestTester {
	t.Helper()
	it := &ingestTester{}

	optReg := &options.Registry{}
	optReg.Add(files.OptCacheLockTimeout)
	it.ctx = options.NewContext(context.Background(), options.Options{files.OptCacheLockTimeout.Key(): "25ms"})
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(it.ctx, optReg, noopLock, tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })
	it.fs = fs

	scratchSrcFn := func(_ context.Context, name string) (*source.Source, func() error, error) {
		it.dbPaths = append(it.dbPaths, name)
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			return nil, nil, err
		}
		scratch := &source.Source{Handle: "@scratch", Type: drivertype.SQLite, Location: name}
		return scratch, func() error { return os.Remove(name) }, nil
	}
	it.gs = driver.NewGrips(&fakeProvider{drvr: &fakeDriver{}}, fs, nil, scratchSrcFn)
	t.Cleanup(func() { require.NoError(t, it.gs.Close()) })

	csvPath := filepath.Join(tu.TempDir(t, "data"), "data.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("a,b\n1,2\n"), 0o600))
	it.src = &source.Source{Handle: "@csv", Type: drivertype.CSV, Location: csvPath}
	return it
}

// open opens an ingest grip on src, counting the ingests.
func (it *ingestTester) open(src *source.Source, allowCache bool) (driver.Grip, error) {
	return it.gs.OpenIngest(it.ctx, src, allowCache, func(context.Context, driver.Grip) error {
		it.ingests++
		return nil
	})
}

// leafLock returns the path of the cache lock of the source's cache dir.
func (it *ingestTester) leafLock(t *testing.T) string {
	t.Helper()
	dir, err := it.fs.CacheDirFor(it.src)
	require.NoError(t, err)
	return filepath.Join(dir, "pid.lock")
}

// makeStale changes the source file, so that its cache DB is no longer
// valid.
func (it *ingestTester) makeStale(t *testing.T) {
	t.Helper()
	require.NoError(t, os.WriteFile(it.src.Location, []byte("a,b\n3,4\n"), 0o600))
}

// TestGrips_OpenIngest_holdsReadLock verifies that a grip on the ingest
// cache DB holds the cache lock shared until it's closed, whether the source
// was just ingested or the cache was valid, so that another process can read
// the cache DB too, but can't clear or rewrite it while it's open (#1706).
func TestGrips_OpenIngest_holdsReadLock(t *testing.T) {
	it := newIngestTester(t)
	lockPath := it.leafLock(t)

	g1, err := it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 1, it.ingests)
	require.True(t, lockfiletest.Held(t, lockPath), "the grip holds the lock")
	require.False(t, lockfiletest.HeldExclusive(t, lockPath), "the lock is downgraded to shared")

	g2, err := it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 1, it.ingests, "the cache is valid")
	lockfiletest.HoldShared(t, lockPath)()

	require.NoError(t, g1.Close())
	require.True(t, lockfiletest.Held(t, lockPath), "the second grip still holds the lock")
	require.NoError(t, g2.Close())
	require.False(t, lockfiletest.Held(t, lockPath))
}

// TestGrips_OpenIngest_exclusiveWhileIngesting verifies that the cache lock
// is held exclusive while the source is ingested.
func TestGrips_OpenIngest_exclusiveWhileIngesting(t *testing.T) {
	it := newIngestTester(t)
	lockPath := it.leafLock(t)

	var heldExcl bool
	g, err := it.gs.OpenIngest(it.ctx, it.src, true, func(context.Context, driver.Grip) error {
		heldExcl = lockfiletest.HeldExclusive(t, lockPath)
		return nil
	})
	require.NoError(t, err)
	require.True(t, heldExcl)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_otherProcessIngesting verifies that OpenIngest waits
// for another process that holds the cache lock exclusive, as while it
// ingests the source, and fails if the lock isn't released in time.
func TestGrips_OpenIngest_otherProcessIngesting(t *testing.T) {
	it := newIngestTester(t)
	release := lockfiletest.Hold(t, it.leafLock(t))

	_, err := it.open(it.src, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
	require.Zero(t, it.ingests)

	release()
	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_otherProcessReading verifies that while another
// process reads the cache DB, holding the cache lock shared, OpenIngest
// reads a valid cache DB too, but doesn't rewrite a stale one: it waits for
// the reader, and fails if the reader doesn't finish in time.
func TestGrips_OpenIngest_otherProcessReading(t *testing.T) {
	it := newIngestTester(t)
	lockPath := it.leafLock(t)

	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.NoError(t, g.Close())
	require.Equal(t, 1, it.ingests)
	cacheDB := it.dbPaths[0]

	release := lockfiletest.HoldShared(t, lockPath)

	g, err = it.open(it.src, true)
	require.NoError(t, err, "a valid cache DB is read alongside the other reader")
	require.NoError(t, g.Close())
	require.Equal(t, 1, it.ingests)

	it.makeStale(t)
	_, err = it.open(it.src, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
	require.Equal(t, 1, it.ingests)
	require.True(t, ioz.FileAccessible(cacheDB), "the other process's cache DB is left alone")

	release()
	g, err = it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 2, it.ingests)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_otherProcessIngestedWhileWaiting verifies that if
// another process ingests the source while OpenIngest waits for the
// exclusive lock, OpenIngest uses that process's cache DB rather than
// ingesting the source again.
func TestGrips_OpenIngest_otherProcessIngestedWhileWaiting(t *testing.T) {
	it := newIngestTester(t)
	it.ctx = options.NewContext(it.ctx, options.Options{files.OptCacheLockTimeout.Key(): "5s"})
	leafDir, err := it.fs.CacheDirFor(it.src)
	require.NoError(t, err)

	// The other process holds the lock shared, so OpenIngest finds no cache
	// DB, and then waits for the exclusive lock. Meanwhile, the other
	// process writes the cache DB, and releases the lock.
	release := lockfiletest.HoldShared(t, filepath.Join(leafDir, "pid.lock"))
	time.AfterFunc(200*time.Millisecond, func() {
		defer release()
		if err := os.WriteFile(files.CacheDBPath(leafDir), nil, 0o600); err != nil {
			t.Error(err)
			return
		}
		backingSrc := &source.Source{Handle: "@csv_cached", Type: drivertype.SQLite}
		if err := it.fs.WriteIngestChecksum(it.ctx, it.src, backingSrc); err != nil {
			t.Error(err)
		}
	})

	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.Zero(t, it.ingests, "the other process's cache DB is used")
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_staleWhileOpenInProcess verifies that OpenIngest
// doesn't rewrite a stale cache DB that this process still has open.
func TestGrips_OpenIngest_staleWhileOpenInProcess(t *testing.T) {
	it := newIngestTester(t)

	g, err := it.open(it.src, true)
	require.NoError(t, err)

	it.makeStale(t)
	_, err = it.open(it.src, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked shared by this process")
	require.Equal(t, 1, it.ingests)
	require.True(t, ioz.FileAccessible(it.dbPaths[0]))

	require.NoError(t, g.Close())
	g, err = it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 2, it.ingests)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_noCachePrivateDir verifies that an ingest with the
// cache disabled writes its cache DB into a private dir, which it holds
// locked until the grip is closed, and then removes, and that it leaves the
// source's ingest cache DB alone.
func TestGrips_OpenIngest_noCachePrivateDir(t *testing.T) {
	it := newIngestTester(t)

	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.NoError(t, g.Close())
	cacheDB := it.dbPaths[0]

	g, err = it.open(it.src, false)
	require.NoError(t, err)
	require.Equal(t, 2, it.ingests)
	privateDB := it.dbPaths[1]
	privateDir := filepath.Dir(privateDB)
	require.NotEqual(t, filepath.Dir(cacheDB), privateDir)
	rel, err := filepath.Rel(it.fs.CacheDir(), privateDir)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(rel, "private"+string(filepath.Separator)), privateDir)
	require.True(t, ioz.FileAccessible(cacheDB), "the ingest cache DB is left alone")
	require.True(t, lockfiletest.HeldExclusive(t, filepath.Join(privateDir, "pid.lock")))
	require.False(t, lockfiletest.Held(t, it.leafLock(t)))

	require.NoError(t, g.Close())
	require.False(t, ioz.FileAccessible(privateDB))
	require.False(t, ioz.DirExists(privateDir), "the private dir is removed")
	require.True(t, ioz.FileAccessible(cacheDB))
}

// TestGrips_OpenIngest_failedIngestReleasesLock verifies that a failed
// ingest releases the cache lock and removes the cache DB, with the cache
// enabled or not.
func TestGrips_OpenIngest_failedIngestReleasesLock(t *testing.T) {
	for _, allowCache := range []bool{true, false} {
		t.Run("allowCache="+map[bool]string{true: "true", false: "false"}[allowCache], func(t *testing.T) {
			it := newIngestTester(t)
			_, err := it.gs.OpenIngest(it.ctx, it.src, allowCache, func(context.Context, driver.Grip) error {
				return os.ErrInvalid
			})
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Len(t, it.dbPaths, 1)
			require.False(t, ioz.FileAccessible(it.dbPaths[0]))
			require.False(t, lockfiletest.Held(t, filepath.Join(filepath.Dir(it.dbPaths[0]), "pid.lock")))

			g, err := it.open(it.src, allowCache)
			require.NoError(t, err)
			require.NoError(t, g.Close())
		})
	}
}
