package files_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// mustCSVSrc returns a CSV file source backed by a temp file containing data.
func mustCSVSrc(t *testing.T, dir, data string) *source.Source {
	t.Helper()
	fp := filepath.Join(dir, "data.csv")
	require.NoError(t, os.WriteFile(fp, []byte(data), 0o600))
	return &source.Source{
		Handle:   "@csv_" + stringz.Uniq8(),
		Type:     drivertype.CSV,
		Location: location.Parse(drivertype.CSV, fp),
	}
}

func TestFiles_CacheDirAndTempDir(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	tmpDir := tu.TempDir(t, "temp")
	cacheDir := tu.TempDir(t, "cache")
	fs, err := files.New(ctx, nil, testh.TempLockFunc(t), tmpDir, cacheDir)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	require.Equal(t, cacheDir, fs.CacheDir())
	require.Equal(t, tmpDir, filepath.Dir(fs.TempDir()))
}

func TestDefaultCacheDirAndTempDir(t *testing.T) {
	require.NotEmpty(t, files.DefaultCacheDir())
	tmp := files.DefaultTempDir()
	require.NotEmpty(t, tmp)
	require.True(t, strings.HasPrefix(filepath.Base(tmp), "sq"), "got %s", tmp)
}

func TestFiles_CacheDirFor(t *testing.T) {
	_, fs := newTestFiles(t)

	// Valid handle.
	src := &source.Source{Handle: "@h1", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	dir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NotEmpty(t, dir)

	// Stdin handle gets a unique suffix each time.
	stdinSrc := &source.Source{
		Handle: source.StdinHandle, Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, source.StdinHandle),
	}
	d1, err := fs.CacheDirFor(stdinSrc)
	require.NoError(t, err)
	d2, err := fs.CacheDirFor(stdinSrc)
	require.NoError(t, err)
	require.NotEqual(t, d1, d2, "stdin cache dir must be unique each call")

	// Invalid handle returns an error.
	badSrc := &source.Source{
		Handle: "not-a-handle", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv"),
	}
	_, err = fs.CacheDirFor(badSrc)
	require.Error(t, err)
}

func TestFiles_CachePaths_InvalidHandle(t *testing.T) {
	_, fs := newTestFiles(t)
	badSrc := &source.Source{Handle: "nope", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	_, _, _, err := fs.CachePaths(badSrc)
	require.Error(t, err)
}

// TestFiles_sourceHash_IngestMutate verifies that only options tagged
// TagIngestMutate affect the cache dir hash.
func TestFiles_sourceHash_IngestMutate(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	optMutate := options.NewBool("test.mutate", nil, false,
		"mutate", "mutate help", options.TagIngestMutate)
	optPlain := options.NewBool("test.plain", nil, false,
		"plain", "plain help", options.TagSource)

	optReg := &options.Registry{}
	optReg.Add(optMutate, optPlain)

	fs, err := files.New(ctx, optReg, testh.TempLockFunc(t),
		tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	base := &source.Source{Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	baseDir, err := fs.CacheDirFor(base)
	require.NoError(t, err)

	// A mutate-tagged opt changes the hash.
	withMutate := &source.Source{
		Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv"),
		Options: options.Options{optMutate.Key(): true},
	}
	mutateDir, err := fs.CacheDirFor(withMutate)
	require.NoError(t, err)
	require.NotEqual(t, baseDir, mutateDir, "mutate-tagged opt must change cache dir")

	// A non-mutate opt does NOT change the hash.
	withPlain := &source.Source{
		Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv"),
		Options: options.Options{optPlain.Key(): true},
	}
	plainDir, err := fs.CacheDirFor(withPlain)
	require.NoError(t, err)
	require.Equal(t, baseDir, plainDir, "non-mutate opt must not change cache dir")
}

func TestFiles_CacheClearAll(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	// Populate the cache dir.
	src := &source.Source{Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	leafDir, cacheDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	populateLeaf(t, leafDir)
	require.True(t, ioz.FileAccessible(cacheDB))

	require.NoError(t, fs.CacheClearAll(ctx))
	require.False(t, ioz.FileAccessible(cacheDB))
	require.True(t, ioz.DirExists(fs.CacheDir()), "cache dir should be kept")
}

// TestFiles_CacheClearAll_TempDirUnusable verifies that CacheClearAll does not
// depend on the global temp dir (DefaultTempDir) being usable. An older
// implementation moved the cache dir into the temp dir before deleting it,
// which fails with EXDEV when the cache and temp dirs are on different
// filesystems.
//
// The cross-filesystem condition is simulated by pointing TMPDIR at a regular
// file, which makes DefaultTempDir() impossible to create.
func TestFiles_CacheClearAll_TempDirUnusable(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	// Real, writable workspace, created before TMPDIR is clobbered.
	work := tu.TempDir(t)
	cacheDir := filepath.Join(work, "cache")
	tmpDir := filepath.Join(work, "ftmp")
	require.NoError(t, os.MkdirAll(cacheDir, 0o700))
	require.NoError(t, os.MkdirAll(tmpDir, 0o700))
	// Populate the cache dir so that the clear has something to delete.
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "stale"), []byte("x"), 0o600))

	// Point TMPDIR at a regular file so DefaultTempDir() (in os.TempDir())
	// cannot be created. A no-op config lock keeps the cache sweep on Close
	// from depending on TMPDIR too.
	bogusTmp := filepath.Join(work, "tmpfile")
	require.NoError(t, os.WriteFile(bogusTmp, nil, 0o600))
	// os.TempDir reads TMPDIR on Unix but TMP/TEMP on Windows; set all
	// three so the override takes effect on every platform.
	t.Setenv("TMPDIR", bogusTmp)
	t.Setenv("TMP", bogusTmp)
	t.Setenv("TEMP", bogusTmp)

	// Precondition: the temp-dir override must actually take effect (os.TempDir
	// reads the env on each call, it doesn't cache), otherwise this test would
	// be meaningless and could pass even against the old, temp-dir-dependent
	// implementation.
	require.True(t, strings.HasPrefix(files.DefaultTempDir(), bogusTmp),
		"temp-dir override must make DefaultTempDir unusable")

	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, tmpDir, cacheDir)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	require.NoError(t, fs.CacheClearAll(ctx),
		"CacheClearAll must not depend on the global temp dir")
	require.True(t, ioz.DirExists(cacheDir), "cache dir kept")
	entries, err := os.ReadDir(cacheDir)
	require.NoError(t, err)
	require.Empty(t, entries, "cache dir emptied")
}

// TestFiles_CacheClearAll_RemovesStrayDeadCache verifies that CacheClearAll
// cleans up sq's leftover relocated cache dirs from a previous clear whose
// deletion failed. They are siblings of the cache dir, so the cache sweep
// doesn't reach them; the next clear must remove them (self-healing). It must
// also leave foreign dirs in the shared cache root untouched, since that root
// is not owned by sq.
func TestFiles_CacheClearAll_RemovesStrayDeadCache(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	require.NoError(t, ioz.RequireDir(fs.CacheDir()))
	parent := filepath.Dir(fs.CacheDir())

	// An sq-owned leftover from a prior failed clear: must be removed.
	stray := filepath.Join(parent, "sq_dead_cache_stale")
	require.NoError(t, os.MkdirAll(filepath.Join(stray, "sub"), 0o700))

	// A foreign dir in the shared cache root that merely resembles the old
	// naming: must NOT be removed.
	foreign := filepath.Join(parent, "dead_cache_not_ours")
	require.NoError(t, os.MkdirAll(foreign, 0o700))

	require.NoError(t, fs.CacheClearAll(ctx))
	require.False(t, ioz.DirExists(stray),
		"sq's stray relocated cache dir should be cleaned up by the next clear")
	require.True(t, ioz.DirExists(foreign),
		"a foreign dir in the shared cache root must be left untouched")
}

// TestFiles_CacheClearAll_StrayCleanupGlobMetacharParent verifies that the
// stray cleanup works even when the cache dir's parent path contains glob
// metacharacters: the cleanup must match by name prefix, not via filepath.Glob
// (which would misinterpret a metacharacter like '[' and silently skip).
func TestFiles_CacheClearAll_StrayCleanupGlobMetacharParent(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	base := tu.TempDir(t)
	// Parent dir name contains a glob metacharacter.
	parent := filepath.Join(base, "weird[name]")
	cacheDir := filepath.Join(parent, "cache")
	tmpDir := filepath.Join(base, "tmp")
	require.NoError(t, os.MkdirAll(cacheDir, 0o700))
	require.NoError(t, os.MkdirAll(tmpDir, 0o700))

	// An sq stray sitting next to the cache dir.
	stray := filepath.Join(parent, "sq_dead_cache_stale")
	require.NoError(t, os.MkdirAll(filepath.Join(stray, "sub"), 0o700))

	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, tmpDir, cacheDir)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	require.NoError(t, fs.CacheClearAll(ctx))
	require.False(t, ioz.DirExists(stray),
		"stray must be cleaned even when the parent path contains glob metacharacters")
}

// TestFiles_CacheClearDir verifies both clearDownloads modes.
func TestFiles_CacheClearDir(t *testing.T) {
	for _, clearDownloads := range []bool{true, false} {
		t.Run(tu.Name("clearDownloads", clearDownloads), func(t *testing.T) {
			ctx, fs := newTestFiles(t)
			t.Cleanup(func() { assert.NoError(t, fs.Close()) })

			src := &source.Source{Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
			leafDir, cacheDB, _, err := fs.CachePaths(src)
			require.NoError(t, err)
			populateLeaf(t, leafDir)

			// Create a download subdir with a file.
			dlDir := filepath.Join(leafDir, "download")
			require.NoError(t, os.MkdirAll(dlDir, 0o700))
			dlFile := filepath.Join(dlDir, "body")
			require.NoError(t, os.WriteFile(dlFile, []byte("body"), 0o600))

			require.NoError(t, fs.CacheClearDir(ctx, leafDir, src.Handle, clearDownloads))
			require.False(t, ioz.FileAccessible(cacheDB), "cache DB always cleared")

			if clearDownloads {
				require.False(t, ioz.FileAccessible(dlFile), "download cleared")
			} else {
				require.True(t, ioz.FileAccessible(dlFile), "download preserved")
			}
		})
	}
}

// TestFiles_CacheClearDir_NotExist clears a source's cache dir that doesn't
// exist (no-op success).
func TestFiles_CacheClearDir_NotExist(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	src := &source.Source{Handle: "@gone", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/gone.csv")}
	cacheDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NoError(t, fs.CacheClearDir(ctx, cacheDir, src.Handle, true))
}

func TestFiles_CacheLockAcquire(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	src := &source.Source{Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	unlock, err := fs.CacheLockAcquire(ctx, src)
	require.NoError(t, err)
	require.NotNil(t, unlock)
	unlock()

	// Invalid handle error path.
	badSrc := &source.Source{
		Handle: "bad handle", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv"),
	}
	_, err = fs.CacheLockAcquire(ctx, badSrc)
	require.Error(t, err)
}

// TestFiles_WriteIngestChecksum_CreatesLeafDir verifies that
// WriteIngestChecksum creates the cache leaf dir when it doesn't already
// exist, rather than failing because checksum.WriteFile can't open a file in
// a missing directory.
func TestFiles_WriteIngestChecksum_CreatesLeafDir(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	dir := tu.TempDir(t, "src")
	src := mustCSVSrc(t, dir, "a,b,c\n1,2,3\n")
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}

	// Deliberately do NOT create the cache leaf dir first.
	leafDir, _, checksumsPath, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.False(t, ioz.DirExists(leafDir), "precondition: leaf dir absent")

	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc),
		"WriteIngestChecksum must create the cache leaf dir if absent")
	require.True(t, ioz.FileAccessible(checksumsPath), "checksums file written")
}

// TestFiles_WriteIngestChecksum_File covers WriteIngestChecksum and
// CachedBackingSourceFor for a local file source.
func TestFiles_WriteIngestChecksum_File(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	dir := tu.TempDir(t, "src")
	src := mustCSVSrc(t, dir, "a,b,c\n1,2,3\n")
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}

	// Before writing checksum, no cached backing source.
	_, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))

	_, _, checksumsPath, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.True(t, ioz.FileAccessible(checksumsPath), "checksums file written")

	// Still no cache DB file, so ok=false.
	_, ok, err = fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.False(t, ok)

	// Now create the cache DB file.
	_, cacheDB, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cacheDB, []byte("fake"), 0o600))

	got, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.True(t, ok, "checksum matches and cache DB exists")
	require.Equal(t, drivertype.SQLite, got.Type)
	require.True(t, strings.HasPrefix(got.Location.Reveal(), "sqlite3://"))

	// Mutate the source file size: checksum no longer matches. Changing the
	// size (not just the content) keeps the mismatch deterministic regardless
	// of mtime resolution.
	require.NoError(t, os.WriteFile(src.Location.Reveal(), []byte("a,b,c\n9,9,9\nextra\n"), 0o600))
	_, ok, err = fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.False(t, ok, "checksum mismatch -> not cached")
}

// TestFiles_CachedBackingSourceFor_UnsupportedType verifies the default
// branch errors for a SQL source.
func TestFiles_CachedBackingSourceFor_UnsupportedType(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	sqlSrc := &source.Source{
		Handle:   "@pg",
		Type:     drivertype.Pg,
		Location: location.Parse(drivertype.Pg, "postgres://user:pass@localhost/db"),
	}
	_, ok, err := fs.CachedBackingSourceFor(ctx, sqlSrc)
	require.Error(t, err)
	require.False(t, ok)
}

// TestFiles_WriteIngestChecksum_HTTP covers the HTTP branch of
// WriteIngestChecksum and the remote-file cached backing source path.
func TestFiles_WriteIngestChecksum_HTTP(t *testing.T) {
	const body = "a,b,c\n1,2,3\n"
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srvr.Close)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}

	// Drive a download so the body is cached on disk.
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.NoError(t, err)

	// A second read ensures the completed download is registered in the
	// downloadedFiles map (the "already downloaded" fast path).
	r2, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r2)
	require.NoError(t, err)

	// Exercises the HTTP branch of WriteIngestChecksum (stream Filled/Done).
	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))

	// CachedBackingSourceFor for the remote file: checksum present but no
	// cache DB yet -> ok=false. This drives cachedBackingSourceForRemoteFile
	// -> maybeStartDownload(already downloaded) -> cachedBackingSourceForFile.
	_, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.False(t, ok)
}

// TestFiles_WriteIngestChecksum_HTTP_Cacheable drives the HTTP branch of
// WriteIngestChecksum end to end with a cacheable download: after a full
// download+drain, WriteIngestChecksum waits on the stream, computes and writes
// the checksum, and CachedBackingSourceFor then finds the cached backing DB.
func TestFiles_WriteIngestChecksum_HTTP_Cacheable(t *testing.T) {
	const body = "a,b,c\n1,2,3\n"
	srvr := newCacheableCSVServer(t, body)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}

	// Full download + drain so the body is cached on disk.
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	got, err := readAllAndClose(t, r)
	require.NoError(t, err)
	require.Equal(t, body, string(got))

	// HTTP branch of WriteIngestChecksum: waits on stream Filled/Done, then
	// writes the checksum.
	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))

	// The checksums file should now exist on disk.
	_, _, checksumsPath, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.True(t, ioz.FileAccessible(checksumsPath), "checksums file written")

	// CachedBackingSourceFor for the remote source drives
	// cachedBackingSourceForRemoteFile -> maybeStartDownload(checkFresh) ->
	// cachedBackingSourceForFile. The download's stream is still registered,
	// but it's complete, and the download is on disk, so the cache is checked
	// against it. With no cache DB file it reports ok=false.
	_, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.False(t, ok)

	// With the cache DB in place, the cache is valid.
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(files.CacheDBPath(leafDir), nil, 0o600))
	got2, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, got2)
}

// TestFiles_CachedBackingSourceFor_InProgressStream verifies that while a
// download stream is in progress (not yet completed), CachedBackingSourceFor
// for the remote source reports ok=false.
func TestFiles_CachedBackingSourceFor_InProgressStream(t *testing.T) {
	const body = "a,b,c\n1,2,3\n"
	srvr := newCacheableCSVServer(t, body)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}

	// Start the download stream but do NOT drain it: the stream entry stays in
	// fs.streams, so cachedBackingSourceForFile sees an active download.
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = readAllAndClose(t, r) })

	_, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.False(t, ok, "download in progress -> no valid backing cache")
}

// TestFiles_CachedBackingSourceFor_SrcFileGone covers the checksum.ForFile
// error branch of cachedBackingSourceForFile: the checksum is recorded for a
// path that references the source file, but the source file is removed before
// the backing source is consulted.
func TestFiles_CachedBackingSourceFor_SrcFileGone(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	dir := tu.TempDir(t, "src")
	src := mustCSVSrc(t, dir, "a,b,c\n1,2,3\n")

	leafDir, _, _, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(leafDir, 0o700))

	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}
	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))

	// Remove the source file: checksum.ForFile now errors when recomputing.
	require.NoError(t, os.Remove(src.Location.Reveal()))

	_, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.Error(t, err, "source file gone -> checksum recompute errors")
	require.False(t, ok)
}

// TestFiles_DoCacheClearAll_WithFiles exercises doCacheClearAll when the cache
// dir actually contains files.
func TestFiles_DoCacheClearAll_WithFiles(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	// Populate the cache dir with a nested file.
	sub := filepath.Join(fs.CacheDir(), "sources", "h", "abc")
	require.NoError(t, os.MkdirAll(sub, 0o700))
	require.NoError(t, os.WriteFile(files.CacheDBPath(sub), []byte("data"), 0o600))
	require.True(t, ioz.DirExists(fs.CacheDir()))

	require.NoError(t, fs.CacheClearAll(ctx))

	// The cache dir is kept, and is empty afterward.
	require.True(t, ioz.DirExists(fs.CacheDir()), "cache dir kept")
	entries, err := os.ReadDir(fs.CacheDir())
	require.NoError(t, err)
	require.Empty(t, entries, "cache dir empty after clear")
}

// TestFiles_DoCacheClearAll_NotExist covers the no-op branch where the cache
// dir does not exist.
func TestFiles_DoCacheClearAll_NotExist(t *testing.T) {
	ctx, fs := newFilesAtDir(t, tu.TempDir(t, "temp"), filepath.Join(tu.TempDir(t, "cache"), "does-not-exist"))
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	require.False(t, ioz.DirExists(fs.CacheDir()))
	require.NoError(t, fs.CacheClearAll(ctx))
}

// TestFiles_CacheClearSourceAll_InvalidHandle covers the invalid-handle error
// branch of CacheClearSourceAll.
func TestFiles_CacheClearSourceAll_InvalidHandle(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	bad := &source.Source{
		Handle: "not a handle", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv"),
	}
	err := fs.CacheClearSourceAll(ctx, bad, []string{bad.Handle})
	require.Error(t, err)
}

// TestFiles_CacheClearSourceAll_NoHandleDir covers the no-op branch of
// CacheClearSourceAll where the handle's cache dir does not exist.
func TestFiles_CacheClearSourceAll_NoHandleDir(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	src := &source.Source{
		Handle: "@never_cached", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv"),
	}
	require.NoError(t, fs.CacheClearSourceAll(ctx, src, []string{src.Handle}))
}

// TestFiles_CacheClearDir_OutsideCache verifies that CacheClearDir refuses
// a dir that isn't below the cache dir, including the cache dir itself, and
// leaves it untouched.
func TestFiles_CacheClearDir_OutsideCache(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	outside := tu.TempDir(t, "outside")
	keep := filepath.Join(outside, "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("keep"), 0o600))
	require.NoError(t, ioz.RequireDir(fs.CacheDir()))
	topFile := filepath.Join(fs.CacheDir(), "update-check.json")
	require.NoError(t, os.WriteFile(topFile, []byte("{}"), 0o600))

	for _, dir := range []string{
		outside,
		fs.CacheDir(),
		fs.CacheDir() + string(filepath.Separator),
		filepath.Dir(fs.CacheDir()),
		filepath.Join(fs.CacheDir(), "..", filepath.Base(outside)),
	} {
		require.Error(t, fs.CacheClearDir(ctx, dir, "@h", true), dir)
	}
	require.True(t, ioz.FileAccessible(keep))
	require.True(t, ioz.FileAccessible(topFile))
}

// TestFiles_CachedBackingSourceFor_RemoteBadURL covers the error path of
// cachedBackingSourceForRemoteFile: starting the download fails because the
// URL is malformed (rejected by downloader.New).
func TestFiles_CachedBackingSourceFor_RemoteBadURL(t *testing.T) {
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "http://%zz")}
	_, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.Error(t, err)
	require.False(t, ok)
}
