package files_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

func newTestFiles(t *testing.T) (context.Context, *files.Files) {
	t.Helper()
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	optReg := &options.Registry{}
	optReg.Add(files.OptCacheLockTimeout)
	fs, err := files.New(
		ctx,
		optReg,
		testh.TempLockFunc(t),
		tu.TempDir(t, "temp"),
		tu.TempDir(t, "cache"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	return ctx, fs
}

// populateLeaf creates a fake ingest-cache leaf dir with a cache DB file,
// returning the cache DB path.
func populateLeaf(t *testing.T, leafDir string) (cacheDB string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(leafDir, 0o700))
	cacheDB = files.CacheDBPath(leafDir)
	require.NoError(t, os.WriteFile(cacheDB, []byte("fake"), 0o600))
	return cacheDB
}

// TestFiles_CacheClearSourceAll_ClearsAllLeaves verifies that every cache
// leaf under the handle's dir is cleared, not just the leaf for the
// source's current location hash: leaves accumulate when the location
// (e.g. a rotated secret), options, or schema change.
func TestFiles_CacheClearSourceAll_ClearsAllLeaves(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}

	currentLeaf, currentDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	populateLeaf(t, currentLeaf)

	// A leaf left over from a previous location hash.
	staleDB := populateLeaf(t, filepath.Join(filepath.Dir(currentLeaf), "deadbeef"))

	require.NoError(t, fs.CacheClearSourceAll(ctx, src, []string{src.Handle}))
	require.False(t, ioz.FileAccessible(currentDB))
	require.False(t, ioz.FileAccessible(staleDB))
}

// TestFiles_CacheClearSourceAll_PreservesNestedHandleDirs verifies that
// clearing @prod doesn't touch cache dirs of a source whose handle nests
// under it (e.g. @prod/db/x): such nesting can exist in legacy or
// hand-edited configs, and the nested source's cache dirs live below
// @prod's cache dir on disk.
func TestFiles_CacheClearSourceAll_PreservesNestedHandleDirs(t *testing.T) {
	ctx, fs := newTestFiles(t)

	parent := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	nested := &source.Source{
		Handle: "@prod/db/x", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/b.csv"),
	}

	parentLeaf, parentDB, _, err := fs.CachePaths(parent)
	require.NoError(t, err)
	populateLeaf(t, parentLeaf)

	nestedLeaf, nestedDB, _, err := fs.CachePaths(nested)
	require.NoError(t, err)
	populateLeaf(t, nestedLeaf)

	require.NoError(t, fs.CacheClearSourceAll(ctx, parent,
		[]string{parent.Handle, nested.Handle}))
	require.False(t, ioz.FileAccessible(parentDB))
	require.True(t, ioz.FileAccessible(nestedDB),
		"clearing @prod must not clear @prod/db/x's cache")
}

// TestFiles_CacheClearSourceAll_BlockedByLockHolder verifies that clear
// respects the per-leaf cache lock: a concurrent ingest (Grips.OpenIngest)
// holds the leaf's pid.lock for the duration of the ingest, and clear must
// not yank the cache dir out from under it.
func TestFiles_CacheClearSourceAll_BlockedByLockHolder(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	leafDir, cacheDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	populateLeaf(t, leafDir)

	// Simulate another process holding the leaf's cache lock.
	lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))

	// Short lock timeout so the test fails fast.
	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "25ms",
	})

	err = fs.CacheClearSourceAll(ctx, src, []string{src.Handle})
	require.Error(t, err,
		"clear must not proceed while another process holds the leaf's cache lock")
	require.True(t, ioz.FileAccessible(cacheDB),
		"the locked leaf's cache must be untouched")
}

// TestFiles_CacheClearAll_BlockedByLockHolder verifies that clearing the
// whole cache respects the per-leaf cache lock, as CacheClearSourceAll does:
// the locked leaf's cache, and its lock file, must stay where they are, so
// that the ingest holding the lock keeps it, and no other process can take
// the lock at the same path (#1691). The rest of the cache is still cleared.
func TestFiles_CacheClearAll_BlockedByLockHolder(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	leafDir, cacheDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	populateLeaf(t, leafDir)

	// Leaves that sort before and after the locked one, and a file at the
	// top of the cache dir, must all be cleared.
	before := populateLeaf(t, filepath.Join(fs.CacheDir(), "sources", "aaa", "1234abcd"))
	after := populateLeaf(t, filepath.Join(fs.CacheDir(), "sources", "zzz", "1234abcd"))
	topFile := filepath.Join(fs.CacheDir(), "zzz.json")
	require.NoError(t, os.WriteFile(topFile, []byte("{}"), 0o600))

	// Simulate another process holding the leaf's cache lock.
	lockPath := filepath.Join(leafDir, "pid.lock")
	lockfiletest.Hold(t, lockPath)

	// Short lock timeout so the test fails fast.
	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "25ms",
	})

	err = fs.CacheClearAll(ctx)
	require.Error(t, err,
		"clear must fail while another process holds a leaf's cache lock")
	require.Contains(t, err.Error(), "locked by other process")
	require.True(t, ioz.FileAccessible(cacheDB),
		"the locked leaf's cache must be untouched")
	require.True(t, lockfiletest.Held(t, lockPath),
		"the lock file at the leaf's lock path must still be the held one")

	require.False(t, ioz.FileAccessible(before), "a leaf before the locked one must be cleared")
	require.False(t, ioz.FileAccessible(after), "a leaf after the locked one must be cleared")
	require.False(t, ioz.FileAccessible(topFile), "a file at the top of the cache must be cleared")
}

// TestFiles_CacheClearAll_TimeoutIsOverall verifies that the lock timeout
// applies to the clear as a whole, not to each locked leaf: with several
// leaves locked, the clear doesn't wait the timeout once per leaf.
func TestFiles_CacheClearAll_TimeoutIsOverall(t *testing.T) {
	ctx, fs := newTestFiles(t)

	const n = 12
	const timeout = 300 * time.Millisecond
	for i := range n {
		leafDir := filepath.Join(fs.CacheDir(), "sources", "h"+strconv.Itoa(i), "1234abcd")
		populateLeaf(t, leafDir)
		lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))
	}

	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): timeout.String(),
	})

	// Virtual time advances during lock retry backoff. Filesystem and
	// logging latency do not advance it.
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := fs.CacheClearAll(ctx)
		elapsed := time.Since(start)
		require.Error(t, err)
		for i := range n {
			require.ErrorContains(t, err,
				"sources/h"+strconv.Itoa(i)+"/1234abcd: acquire cache lock: locked by other process",
				"each locked leaf must be attempted and reported")
		}
		require.Equal(t, timeout, elapsed, "only the first busy leaf may wait for the lock")
	})
}

// TestFiles_CacheClearAll_WaitsForLockHolder verifies that clearing the whole
// cache waits for a leaf's cache lock to be released, and then clears the
// leaf.
func TestFiles_CacheClearAll_WaitsForLockHolder(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	leafDir, cacheDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	populateLeaf(t, leafDir)

	release := lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))

	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "1m",
	})

	errCh := make(chan error, 1)
	go func() { errCh <- fs.CacheClearAll(ctx) }()

	// The clear holds the lock of each of a dir's ancestors while it clears
	// the dir. Once it holds the lock of the leaf's parent, it is waiting
	// for the leaf's lock, which only this test can release.
	parentLock := filepath.Join(filepath.Dir(leafDir), "pid.lock")
	require.Eventually(t, func() bool { return lockfiletest.Held(t, parentLock) },
		30*time.Second, 10*time.Millisecond, "the clear must reach the locked leaf")
	require.True(t, ioz.FileAccessible(cacheDB),
		"the leaf's cache must be intact while its lock is held")
	select {
	case err = <-errCh:
		require.Fail(t, "the clear must not return while a leaf's lock is held", "err: %v", err)
	default:
	}

	release()
	select {
	case err = <-errCh:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		require.Fail(t, "the clear did not return after the lock was released")
	}

	require.False(t, ioz.FileAccessible(cacheDB))
	entries, err := os.ReadDir(fs.CacheDir())
	require.NoError(t, err)
	require.Empty(t, entries, "cache dir empty after clear")
}

// TestFiles_CacheClearAll_NestedDirs verifies that clearing the whole cache
// removes everything in the cache dir: the leaves of nested handles, a
// leaf's download dir, files at the top of the cache dir, and the lock files
// that the clear itself creates.
func TestFiles_CacheClearAll_NestedDirs(t *testing.T) {
	ctx, fs := newTestFiles(t)

	for _, handle := range []string{"@prod", "@prod/db/x", "@a/b/c"} {
		src := &source.Source{Handle: handle, Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
		leafDir, _, _, err := fs.CachePaths(src)
		require.NoError(t, err)
		populateLeaf(t, leafDir)

		dlDir := filepath.Join(leafDir, "download", "1234abcd", "main")
		require.NoError(t, os.MkdirAll(dlDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dlDir, "body"), []byte("x"), 0o600))
	}

	// A leaf with only an empty dir in it.
	require.NoError(t, os.MkdirAll(filepath.Join(fs.CacheDir(), "sources", "empty", "abcd1234", "x"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(fs.CacheDir(), "update-check.json"), []byte("{}"), 0o600))

	require.NoError(t, fs.CacheClearAll(ctx))

	entries, err := os.ReadDir(fs.CacheDir())
	require.NoError(t, err)
	require.Empty(t, entries, "cache dir empty after clear")
}

// TestFiles_CacheClearAll_SymlinkNotFollowed verifies that clearing the whole
// cache removes a symlink in the cache dir without deleting what it points
// to.
func TestFiles_CacheClearAll_SymlinkNotFollowed(t *testing.T) {
	ctx, fs := newTestFiles(t)

	outside := tu.TempDir(t, "outside")
	outsideFile := filepath.Join(outside, "keep.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte("keep"), 0o600))

	leafDir := filepath.Join(fs.CacheDir(), "sources", "prod", "abcd1234")
	populateLeaf(t, leafDir)
	if err := os.Symlink(outside, filepath.Join(leafDir, "link")); err != nil {
		t.Skipf("can't create symlink: %v", err)
	}

	require.NoError(t, fs.CacheClearAll(ctx))

	require.True(t, ioz.FileAccessible(outsideFile), "symlink target must be untouched")
	entries, err := os.ReadDir(fs.CacheDir())
	require.NoError(t, err)
	require.Empty(t, entries, "cache dir empty after clear")
}

// TestFiles_CacheClearAll_Canceled verifies that a clear waiting for a lock
// returns promptly when its context is canceled, reporting the cancellation
// once, however deep the dir it was waiting on.
func TestFiles_CacheClearAll_Canceled(t *testing.T) {
	ctx, fs := newTestFiles(t)

	leafDir := filepath.Join(fs.CacheDir(), "sources", "a", "b", "c", "1234abcd")
	populateLeaf(t, leafDir)
	populateLeaf(t, filepath.Join(fs.CacheDir(), "sources", "z", "1234abcd"))
	lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))

	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "1m",
	})
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)

	err := clearCanceledWhileWaiting(t, cancel, filepath.Dir(leafDir), func() error {
		return fs.CacheClearAll(ctx)
	})
	require.Equal(t, 1, strings.Count(err.Error(), context.Canceled.Error()),
		"the cancellation must be reported once: %v", err)

	// A clear whose context is already canceled does nothing, not even
	// remove the dirs that older sq versions left next to the cache dir.
	other := populateLeaf(t, filepath.Join(fs.CacheDir(), "sources", "y", "1234abcd"))
	stray := filepath.Join(filepath.Dir(fs.CacheDir()), "sq_dead_cache_stale")
	require.NoError(t, os.MkdirAll(stray, 0o700))
	err = fs.CacheClearAll(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, ioz.FileAccessible(other))
	require.True(t, ioz.DirExists(stray))
}

// TestFiles_CacheClearSourceAll_Canceled is like
// TestFiles_CacheClearAll_Canceled, for clearing a source's cache.
func TestFiles_CacheClearSourceAll_Canceled(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	handleDir := filepath.Join(fs.CacheDir(), "sources", "prod")
	leafDir := filepath.Join(handleDir, "a0000000")
	populateLeaf(t, leafDir)
	after := populateLeaf(t, filepath.Join(handleDir, "b0000000"))
	lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))

	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "1m",
	})
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)

	// CacheClearSourceAll holds no lock while it waits for a leaf's lock,
	// so the test can't tell when it is waiting: it cancels after a delay.
	// The cancellation must be reported once whether or not the clear had
	// started waiting, and the clear must not wait out the lock timeout.
	timer := time.AfterFunc(300*time.Millisecond, cancel)
	t.Cleanup(func() { timer.Stop() })

	start := time.Now()
	err := fs.CacheClearSourceAll(ctx, src, []string{src.Handle})
	require.Less(t, time.Since(start), 30*time.Second, "the clear must return promptly when canceled")
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, strings.Count(err.Error(), context.Canceled.Error()),
		"the cancellation must be reported once: %v", err)
	require.True(t, ioz.FileAccessible(after), "no leaf is cleared after the cancellation")

	err = fs.CacheClearSourceAll(ctx, src, []string{src.Handle})
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, ioz.FileAccessible(after))
}

// clearCanceledWhileWaiting runs clearFn, which must wait for the lock of a
// leaf in parentDir, and cancels it via cancel once it is waiting. The clear
// holds the lock of each of a dir's ancestors while it clears the dir, so
// once parentDir's lock is held, the clear is waiting for the leaf's lock.
// It returns the clear's error, which must report the cancellation.
func clearCanceledWhileWaiting(t *testing.T, cancel context.CancelFunc, parentDir string,
	clearFn func() error,
) error {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- clearFn() }()

	parentLock := filepath.Join(parentDir, "pid.lock")
	require.Eventually(t, func() bool { return lockfiletest.Held(t, parentLock) },
		30*time.Second, 10*time.Millisecond, "the clear must reach the locked leaf")
	cancel()

	select {
	case err := <-errCh:
		require.ErrorIs(t, err, context.Canceled)
		return err
	case <-time.After(30 * time.Second):
		require.Fail(t, "the clear did not return after it was canceled")
		return nil
	}
}

// TestFiles_CacheClearSourceAll_ContinuesPastLockedLeaf verifies that
// clearing a source's cache still clears its other leaves when one leaf's
// lock is held, and waits the lock timeout once, not once per locked leaf.
func TestFiles_CacheClearSourceAll_ContinuesPastLockedLeaf(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	handleDir := filepath.Join(fs.CacheDir(), "sources", "prod")

	const n = 12
	const timeout = 300 * time.Millisecond
	var lockedDBs []string
	for i := range n {
		leafDir := filepath.Join(handleDir, "b"+strconv.Itoa(i))
		lockedDBs = append(lockedDBs, populateLeaf(t, leafDir))
		lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))
	}
	before := populateLeaf(t, filepath.Join(handleDir, "a0000000"))
	after := populateLeaf(t, filepath.Join(handleDir, "c0000000"))

	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): timeout.String(),
	})

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := fs.CacheClearSourceAll(ctx, src, []string{src.Handle})
		elapsed := time.Since(start)
		require.ErrorContains(t, err, "locked by other process")
		require.Equal(t, timeout, elapsed, "only the first busy leaf may wait for the lock")
	})
	for _, db := range lockedDBs {
		require.True(t, ioz.FileAccessible(db), "a locked leaf must be untouched")
	}
	require.False(t, ioz.FileAccessible(before), "a leaf before the locked ones must be cleared")
	require.False(t, ioz.FileAccessible(after), "a leaf after the locked ones must be cleared")
}

// TestFiles_CacheClearAll_CanceledWhileWaitingForMu verifies that a clear
// canceled while it waits for another clear in the same process to finish
// does nothing once it gets its turn.
func TestFiles_CacheClearAll_CanceledWhileWaitingForMu(t *testing.T) {
	ctx, fs := newTestFiles(t)

	leafDir := filepath.Join(fs.CacheDir(), "sources", "prod", "1234abcd")
	populateLeaf(t, leafDir)
	release := lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))

	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "1m",
	})

	// The first clear waits for the leaf's lock, holding the Files' mutex.
	firstErr := make(chan error, 1)
	go func() { firstErr <- fs.CacheClearAll(ctx) }()
	require.Eventually(t, func() bool {
		return lockfiletest.Held(t, filepath.Join(filepath.Dir(leafDir), "pid.lock"))
	}, 30*time.Second, 10*time.Millisecond, "the first clear must reach the locked leaf")

	// The first clear has already removed any stray dirs left by older sq
	// versions. A new one must survive the second clear.
	stray := filepath.Join(filepath.Dir(fs.CacheDir()), "sq_dead_cache_stale")
	require.NoError(t, os.MkdirAll(stray, 0o700))

	// The second clear waits for the mutex, and is canceled meanwhile.
	ctx2, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	secondErr := make(chan error, 1)
	go func() { secondErr <- fs.CacheClearAll(ctx2) }()
	time.Sleep(100 * time.Millisecond)
	cancel()

	release()
	require.NoError(t, <-firstErr)
	require.ErrorIs(t, <-secondErr, context.Canceled)
	require.True(t, ioz.DirExists(stray), "a canceled clear must not remove anything")
}

// TestFiles_New_RelativeCacheDir verifies that a relative cache dir is made
// absolute, so that the cache can be locked and cleared.
func TestFiles_New_RelativeCacheDir(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	work := tu.TempDir(t)
	t.Chdir(work)

	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, filepath.Join(work, "tmp"), "cache")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })
	wantDir, err := filepath.EvalSymlinks(work)
	require.NoError(t, err)
	gotParent, err := filepath.EvalSymlinks(filepath.Dir(fs.CacheDir()))
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(fs.CacheDir()), fs.CacheDir())
	require.Equal(t, "cache", filepath.Base(fs.CacheDir()))
	require.Equal(t, wantDir, gotParent, "the cache dir must be relative to the working dir")

	db := populateLeaf(t, filepath.Join(fs.CacheDir(), "sources", "prod", "1234abcd"))
	require.NoError(t, fs.CacheClearAll(ctx))
	require.False(t, ioz.FileAccessible(db))
}

// TestFiles_New_EmptyCacheDir verifies that files.New refuses an empty cache
// dir, rather than taking it to mean the working dir.
func TestFiles_New_EmptyCacheDir(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, tu.TempDir(t, "tmp"), "")
	require.ErrorContains(t, err, "cache dir is empty")
	require.Nil(t, fs)
}
