package files_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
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
	return ctx, fs
}

// populateLeaf creates a fake ingest-cache leaf dir with a cache DB file,
// returning the cache DB path.
func populateLeaf(t *testing.T, leafDir string) (cacheDB string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(leafDir, 0o700))
	cacheDB = filepath.Join(leafDir, "cache.v2.sqlite.db")
	require.NoError(t, os.WriteFile(cacheDB, []byte("fake"), 0o600))
	return cacheDB
}

// TestFiles_CacheClearSourceAll_ClearsAllLeaves verifies that every cache
// leaf under the handle's dir is cleared, not just the leaf for the
// source's current location hash: leaves accumulate when the location
// (e.g. a rotated secret), options, or schema change.
func TestFiles_CacheClearSourceAll_ClearsAllLeaves(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: "/tmp/a.csv"}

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

	parent := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: "/tmp/a.csv"}
	nested := &source.Source{Handle: "@prod/db/x", Type: drivertype.CSV, Location: "/tmp/b.csv"}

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

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: "/tmp/a.csv"}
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
// the lock at the same path (#1691).
func TestFiles_CacheClearAll_BlockedByLockHolder(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: "/tmp/a.csv"}
	leafDir, cacheDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	populateLeaf(t, leafDir)

	// Simulate another process holding the leaf's cache lock.
	lockPath := filepath.Join(leafDir, "pid.lock")
	lockfiletest.Hold(t, lockPath)

	// Short lock timeout so the test fails fast.
	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "25ms",
	})

	err = fs.CacheClearAll(ctx)
	require.Error(t, err,
		"clear must not proceed while another process holds a leaf's cache lock")
	require.True(t, ioz.FileAccessible(cacheDB),
		"the locked leaf's cache must be untouched")
	require.True(t, lockfiletest.Held(t, lockPath),
		"the lock file at the leaf's lock path must still be the held one")
}

// TestFiles_CacheClearAll_WaitsForLockHolder verifies that clearing the whole
// cache waits for a leaf's cache lock to be released, and then clears the
// leaf.
func TestFiles_CacheClearAll_WaitsForLockHolder(t *testing.T) {
	ctx, fs := newTestFiles(t)

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: "/tmp/a.csv"}
	leafDir, cacheDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	populateLeaf(t, leafDir)

	release := lockfiletest.Hold(t, filepath.Join(leafDir, "pid.lock"))
	timer := time.AfterFunc(200*time.Millisecond, release)
	t.Cleanup(func() { timer.Stop() })

	ctx = options.NewContext(ctx, options.Options{
		files.OptCacheLockTimeout.Key(): "1m",
	})

	require.NoError(t, fs.CacheClearAll(ctx))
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
		src := &source.Source{Handle: handle, Type: drivertype.CSV, Location: "/tmp/a.csv"}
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
