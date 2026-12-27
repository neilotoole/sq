package files_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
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

// newBlockingCSVServer returns an httptest server that serves head, then
// waits until the returned release func is called (or the test ends) before
// serving tail. A download from it stays in progress until then.
func newBlockingCSVServer(t *testing.T, head, tail string) (srvr *httptest.Server, release func()) {
	t.Helper()
	ch := make(chan struct{})
	release = sync.OnceFunc(func() { close(ch) })
	srvr = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(head))
		w.(http.Flusher).Flush()
		<-ch
		_, _ = w.Write([]byte(tail))
	}))
	// Cleanup funcs run in reverse order: release the handler before closing
	// the server, which waits for it.
	t.Cleanup(srvr.Close)
	t.Cleanup(release)
	return srvr, release
}

// downloadLockPath returns the path of the download lock of src.
func downloadLockPath(t *testing.T, fs *files.Files, src *source.Source) string {
	t.Helper()
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	return filepath.Join(leafDir, "download", "pid.lock")
}

// TestFiles_downloadLock_heldUntilDownloadCompletes verifies that a download
// holds its download lock until the download completes, so that clearing the
// cache in another process doesn't delete the download while it's written
// (#1706).
func TestFiles_downloadLock_heldUntilDownloadCompletes(t *testing.T) {
	const head, tail = "a,b,c\n", "1,2,3\n"
	srvr, release := newBlockingCSVServer(t, head, tail)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	lockPath := downloadLockPath(t, fs, src)

	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)

	// The lock is re-entrant within a process, so clearing the cache in this
	// process would take it: TestFiles_CacheClearSourceAll_DownloadLocked
	// covers a clear in another process. Check that the lock is held for as
	// long as the download is in progress.
	require.True(t, lockfiletest.HeldExclusive(t, lockPath), "the download holds the download lock")
	time.Sleep(50 * time.Millisecond)
	require.True(t, lockfiletest.HeldExclusive(t, lockPath), "the download is still in progress")

	release()
	got, err := readAllAndClose(t, r)
	require.NoError(t, err)
	require.Equal(t, head+tail, string(got))

	require.Eventually(t, func() bool { return !lockfiletest.Held(t, lockPath) },
		5*time.Second, 10*time.Millisecond, "the download lock is released when the download completes")
	require.NoError(t, fs.CacheClearAll(ctx))
}

// TestFiles_downloadLock_releasedOnClose verifies that closing Files releases
// the download lock of a download that never completed.
func TestFiles_downloadLock_releasedOnClose(t *testing.T) {
	srvr, _ := newBlockingCSVServer(t, "a,b,c\n", "1,2,3\n")

	ctx, fs := newSweepingTestFiles(t)
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	lockPath := downloadLockPath(t, fs, src)

	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	require.True(t, lockfiletest.Held(t, lockPath))

	require.NoError(t, fs.Close())
	require.False(t, lockfiletest.Held(t, lockPath))
	// Close releases the lock before it sweeps the cache dir, so the
	// download dir, which the canceled download left empty, is swept.
	require.False(t, ioz.DirExists(filepath.Dir(lockPath)))
}

// TestFiles_downloadLock_otherProcess verifies that a download waits for the
// download lock, which another process holds while it downloads the same
// source, and fails if it isn't released in time.
func TestFiles_downloadLock_otherProcess(t *testing.T) {
	const body = "a,b,c\n1,2,3\n"
	srvr := newCSVServer(t, body)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	release := lockfiletest.Hold(t, downloadLockPath(t, fs, src))

	_, err := fs.NewReader(ctx, src, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "@remote: download: acquire cache lock")

	release()
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	got, err := readAllAndClose(t, r)
	require.NoError(t, err)
	require.Equal(t, body, string(got))
}

// TestFiles_downloadLock_Filesize verifies how Filesize uses the download
// lock, for a remote source that this process hasn't downloaded. If the
// source's download isn't on disk, Filesize takes the lock before it looks
// again, as a download in another process may be putting the file in place.
// If the download is on disk, Filesize returns its size although another
// process holds the lock. That it does so without waiting for the lock is
// verified by TestFilesize_downloadOnDisk.
func TestFiles_downloadLock_Filesize(t *testing.T) {
	const body = "a,b,c\n1,2,3\n"
	srvr := newCSVServer(t, body)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	release := lockfiletest.Hold(t, downloadLockPath(t, fs, src))

	_, err := fs.Filesize(ctx, src)
	require.Error(t, err)
	require.Contains(t, err.Error(), "download: acquire cache lock")

	// Another process, with the same cache dir, downloads the source. Then
	// a process holds the download lock again, as while it downloads the
	// source once more.
	release()
	ctx2, fs2 := newTestFilesAt(t, fs.CacheDir())
	t.Cleanup(func() { assert.NoError(t, fs2.Close()) })
	r, err := fs2.NewReader(ctx2, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.NoError(t, err)
	lockPath := downloadLockPath(t, fs, src)
	require.Eventually(t, func() bool { return !lockfiletest.Held(t, lockPath) },
		5*time.Second, 10*time.Millisecond)
	lockfiletest.Hold(t, lockPath)

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(body)), size)
}

// populateDownload creates a fake download body in leafDir's download dir,
// returning its path.
func populateDownload(t *testing.T, leafDir string) (body string) {
	t.Helper()
	body = filepath.Join(leafDir, "download", "0123abcd", "main", "body")
	require.NoError(t, os.MkdirAll(filepath.Dir(body), 0o700))
	require.NoError(t, os.WriteFile(body, []byte("a,b,c\n"), 0o600))
	return body
}

// TestFiles_CacheClearSourceAll_DownloadLocked verifies that clearing a
// source's cache leaves a download in progress alone, and still clears the
// rest of the source's cache.
func TestFiles_CacheClearSourceAll_DownloadLocked(t *testing.T) {
	ctx, fs := newTestFiles(t)
	ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})

	src := &source.Source{
		Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "https://example.com/a.csv"),
	}
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	cacheDB := populateLeaf(t, leafDir)
	body := populateDownload(t, leafDir)
	lockfiletest.Hold(t, filepath.Join(leafDir, "download", "pid.lock"))

	err = fs.CacheClearSourceAll(ctx, src, []string{src.Handle})
	require.Error(t, err)
	require.Contains(t, err.Error(), "download: acquire cache lock")
	require.True(t, ioz.FileAccessible(body), "the download must be left as it is")
	require.False(t, ioz.FileAccessible(cacheDB), "the rest of the cache is still cleared")
}

// TestFiles_CacheClearSourceAll_BlockedBySharedHolder verifies that clearing
// a source's cache doesn't delete the cache DB while another process reads
// it, holding the cache lock shared.
func TestFiles_CacheClearSourceAll_BlockedBySharedHolder(t *testing.T) {
	ctx, fs := newTestFiles(t)
	ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	cacheDB := populateLeaf(t, leafDir)
	release := lockfiletest.HoldShared(t, filepath.Join(leafDir, "pid.lock"))

	require.Error(t, fs.CacheClearSourceAll(ctx, src, []string{src.Handle}))
	require.True(t, ioz.FileAccessible(cacheDB))

	require.Error(t, fs.CacheClearAll(ctx))
	require.True(t, ioz.FileAccessible(cacheDB))

	release()
	require.NoError(t, fs.CacheClearSourceAll(ctx, src, []string{src.Handle}))
	require.False(t, ioz.FileAccessible(cacheDB))
}

// TestFiles_CacheClearDir_DownloadLocked verifies that CacheClearDir clears
// the download dir under the download lock.
func TestFiles_CacheClearDir_DownloadLocked(t *testing.T) {
	ctx, fs := newTestFiles(t)
	ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})

	src := &source.Source{
		Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "https://example.com/a.csv"),
	}
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	body := populateDownload(t, leafDir)
	release := lockfiletest.Hold(t, filepath.Join(leafDir, "download", "pid.lock"))

	err = fs.CacheClearDir(ctx, leafDir, src.Handle, true)
	require.Error(t, err)
	require.True(t, ioz.FileAccessible(body))

	release()
	require.NoError(t, fs.CacheClearDir(ctx, leafDir, src.Handle, true))
	require.False(t, ioz.FileAccessible(body))
	require.False(t, ioz.DirExists(filepath.Join(leafDir, "download")))
}

// TestFiles_CacheRLockAcquireDir verifies that CacheRLockAcquireDir takes
// the cache lock shared: another process can hold it shared at the same
// time, but not exclusive.
func TestFiles_CacheRLockAcquireDir(t *testing.T) {
	ctx, fs := newTestFiles(t)
	ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})

	dir := filepath.Join(fs.CacheDir(), "sources", "x", "0123abcd")
	lockPath := filepath.Join(dir, "pid.lock")

	release := lockfiletest.HoldShared(t, lockPath)
	unlock, err := fs.CacheRLockAcquireDir(ctx, dir, "@x")
	require.NoError(t, err)
	require.False(t, lockfiletest.HeldExclusive(t, lockPath))
	release()
	unlock()
	require.False(t, lockfiletest.Held(t, lockPath))

	release = lockfiletest.Hold(t, lockPath)
	_, err = fs.CacheRLockAcquireDir(ctx, dir, "@x")
	require.Error(t, err)
	require.Contains(t, err.Error(), "@x: acquire cache lock")
	release()
}

// TestFiles_PrivateCacheDir verifies that each private cache dir is unique,
// and is below the cache dir but not below the dirs of the cache's sources.
func TestFiles_PrivateCacheDir(t *testing.T) {
	_, fs := newTestFiles(t)

	dir1, dir2 := fs.PrivateCacheDir(), fs.PrivateCacheDir()
	require.NotEqual(t, dir1, dir2)
	for _, dir := range []string{dir1, dir2} {
		rel, err := filepath.Rel(fs.CacheDir(), dir)
		require.NoError(t, err)
		require.False(t, strings.HasPrefix(rel, ".."), dir)
		require.False(t, strings.HasPrefix(rel, "sources"+string(filepath.Separator)), dir)
	}
}

// newTestFilesAt is like newTestFiles, but with the cache dir cacheDir, as
// another sq process with the same config has.
func newTestFilesAt(t *testing.T, cacheDir string) (context.Context, *files.Files) {
	t.Helper()
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	optReg := &options.Registry{}
	optReg.Add(files.OptCacheLockTimeout)
	fs, err := files.New(ctx, optReg, testh.TempLockFunc(t), tu.TempDir(t, "temp"), cacheDir)
	require.NoError(t, err)
	return ctx, fs
}

// TestFiles_downloadLock_releasedOnEarlyClose verifies that when the final
// reader of a download is closed before the download completes, which ends
// the download, the download lock is released, rather than held until Files
// is closed.
func TestFiles_downloadLock_releasedOnEarlyClose(t *testing.T) {
	const head = "a,b,c\n"
	srvr, _ := newBlockingCSVServer(t, head, "1,2,3\n")

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	lockPath := downloadLockPath(t, fs, src)

	r, err := fs.NewReader(ctx, src, true)
	require.NoError(t, err)
	_, err = io.ReadFull(r, make([]byte, len(head)))
	require.NoError(t, err)
	require.True(t, lockfiletest.Held(t, lockPath))

	require.NoError(t, r.Close())
	require.Eventually(t, func() bool { return !lockfiletest.Held(t, lockPath) },
		5*time.Second, 10*time.Millisecond, "the download lock is released when the download ends")
}

// TestFiles_CachedBackingSourceOnDisk verifies that CachedBackingSourceOnDisk
// checks a remote source's cache against its download on disk, without
// contacting the server.
func TestFiles_CachedBackingSourceOnDisk(t *testing.T) {
	const body = "a,b,c\n1,2,3\n"
	var requests atomic.Int32
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srvr.Close)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}

	_, ok, err := fs.CachedBackingSourceOnDisk(ctx, src)
	require.NoError(t, err)
	require.False(t, ok, "the source isn't downloaded")
	require.Zero(t, requests.Load())

	// Ingest the source, as far as the cache is concerned: download it, and
	// write the cache DB and its checksum.
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.NoError(t, err)
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(files.CacheDBPath(leafDir), nil, 0o600))
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}
	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))
	require.Equal(t, int32(1), requests.Load())

	// The download's stream lingers in fs, but it's complete, so fs finds
	// the cache valid. So does another process, with the same cache dir.
	_, ok, err = fs.CachedBackingSourceOnDisk(ctx, src)
	require.NoError(t, err)
	require.True(t, ok)

	ctx2, fs2 := newTestFilesAt(t, fs.CacheDir())
	t.Cleanup(func() { assert.NoError(t, fs2.Close()) })
	got, ok, err := fs2.CachedBackingSourceOnDisk(ctx2, src)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, got)

	// The other process hasn't downloaded the source, but it can still get
	// the size of the download that its cache was checked against, as
	// sq inspect does.
	size, err := fs2.Filesize(ctx2, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(body)), size)
	require.Equal(t, int32(1), requests.Load(), "the server isn't contacted")
}

// TestFiles_CachedBackingSourceFor_streamOfOtherSource verifies that a
// completed download counts for a remote source's cache check only if it's
// that source's download. Streams are registered by handle, but the download
// of a source with the same handle and location, and no type, as format
// detection uses, is written to another file: the typed source's download on
// disk, which its cache matches, is then an earlier one.
func TestFiles_CachedBackingSourceFor_streamOfOtherSource(t *testing.T) {
	const body1, body2 = "a,b,c\n1,2,3\n", "a,b,c\n4,5,6\n7,8,9\n"
	var second atomic.Bool
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		if second.Load() {
			_, _ = w.Write([]byte(body2))
			return
		}
		_, _ = w.Write([]byte(body1))
	}))
	t.Cleanup(srvr.Close)

	// Ingest the first version of the typed source, as far as the cache is
	// concerned.
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.NoError(t, err)
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(files.CacheDBPath(leafDir), nil, 0o600))
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}
	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))

	// Another process reads the second version to the end, through a source
	// with the same handle and no type, as format detection does.
	second.Store(true)
	ctx2, fs2 := newTestFilesAt(t, fs.CacheDir())
	t.Cleanup(func() { assert.NoError(t, fs2.Close()) })
	untyped := &source.Source{Handle: src.Handle, Location: src.Location}
	r, err = fs2.NewReader(ctx2, untyped, false)
	require.NoError(t, err)
	got, err := readAllAndClose(t, r)
	require.NoError(t, err)
	require.Equal(t, body2, string(got))

	// The typed source's download on disk is still the first version, and
	// so is its cache: the completed download doesn't make it valid.
	_, ok, err := fs2.CachedBackingSourceFor(ctx2, src)
	require.NoError(t, err)
	require.False(t, ok)
	_, ok, err = fs2.CachedBackingSourceOnDisk(ctx2, src)
	require.NoError(t, err)
	require.False(t, ok)
}

// TestFiles_CachedBackingSourceOnDisk_failedDownload verifies that a
// download that failed in this process makes a remote source's cache count
// as not valid, as a download in progress does, although the previous
// download, which the cache matches, is still on disk.
func TestFiles_CachedBackingSourceOnDisk_failedDownload(t *testing.T) {
	const body = "a,b,c\n1,2,3\n"
	var fail atomic.Bool
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		if fail.Load() {
			// Promise more than is sent, so that the download fails.
			w.Header().Set("Content-Length", "1000")
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srvr.Close)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.NoError(t, err)
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(files.CacheDBPath(leafDir), nil, 0o600))
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}
	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))

	// Another process downloads the source again, and the download fails.
	fail.Store(true)
	ctx2, fs2 := newTestFilesAt(t, fs.CacheDir())
	t.Cleanup(func() { assert.NoError(t, fs2.Close()) })
	r, err = fs2.NewReader(ctx2, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.Error(t, err)

	_, ok, err := fs2.CachedBackingSourceOnDisk(ctx2, src)
	require.NoError(t, err)
	require.False(t, ok)
}

// TestFiles_CachedBackingSourceOnDisk_uncachedDownload verifies that a
// download that this process completed, but that wasn't written to disk, as
// when the server answers with "Cache-Control: no-store", doesn't make a
// remote source's cache count as valid: the download on disk, which the
// cache matches, is an earlier one.
func TestFiles_CachedBackingSourceOnDisk_uncachedDownload(t *testing.T) {
	const body1, body2 = "a,b,c\n1,2,3\n", "a,b,c\n4,5,6\n"
	var noStore atomic.Bool
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		if noStore.Load() {
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(body2))
			return
		}
		_, _ = w.Write([]byte(body1))
	}))
	t.Cleanup(srvr.Close)

	// Ingest the first version, as far as the cache is concerned.
	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, srvr.URL)}
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.NoError(t, err)
	leafDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(files.CacheDBPath(leafDir), nil, 0o600))
	backingSrc := &source.Source{
		Handle: src.Handle + "_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}
	require.NoError(t, fs.WriteIngestChecksum(ctx, src, backingSrc))

	// Another process checks the cache against a fresh download. The server
	// now sends a second version, which may not be stored, so the download
	// on disk stays the first version.
	noStore.Store(true)
	ctx2, fs2 := newTestFilesAt(t, fs.CacheDir())
	t.Cleanup(func() { assert.NoError(t, fs2.Close()) })
	_, ok, err := fs2.CachedBackingSourceFor(ctx2, src)
	require.NoError(t, err)
	require.False(t, ok, "the download is in progress")
	r, err = fs2.NewReader(ctx2, src, false)
	require.NoError(t, err)
	got, err := readAllAndClose(t, r)
	require.NoError(t, err)
	require.Equal(t, body2, string(got))

	_, ok, err = fs2.CachedBackingSourceOnDisk(ctx2, src)
	require.NoError(t, err)
	require.False(t, ok, "the completed download isn't the one on disk")
	_, ok, err = fs2.CachedBackingSourceFor(ctx2, src)
	require.NoError(t, err)
	require.False(t, ok)
}

// TestFiles_CacheLockAcquireIngest verifies that CacheLockAcquireIngest
// acquires the lock exclusive, unless the cache is valid when it can take
// the lock shared, and then keeps it shared.
func TestFiles_CacheLockAcquireIngest(t *testing.T) {
	errValid := errors.New("valid failed")
	testCases := []struct {
		name      string
		readFirst bool
		other     string // "", "shared" or "exclusive": another process's hold
		valid     bool
		validErr  error
		wantExcl  bool
		wantCalls int // -1 for at least one
		wantErr   error
	}{
		{name: "free/readFirst/valid", readFirst: true, valid: true, wantCalls: 1},
		{name: "free/readFirst/invalid", readFirst: true, wantExcl: true, wantCalls: 1},
		{name: "free/exclusiveFirst", wantExcl: true, wantCalls: 0},
		{name: "shared/readFirst/valid", readFirst: true, other: "shared", valid: true, wantCalls: 1},
		{name: "shared/exclusiveFirst/valid", other: "shared", valid: true, wantCalls: 1},
		{name: "shared/invalid", readFirst: true, other: "shared", wantCalls: -1, wantErr: lockfile.ErrBusy},
		{name: "exclusive", readFirst: true, other: "exclusive", wantCalls: 0, wantErr: lockfile.ErrBusy},
		{name: "validErr", readFirst: true, validErr: errValid, wantCalls: 1, wantErr: errValid},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, fs := newTestFiles(t)
			t.Cleanup(func() { assert.NoError(t, fs.Close()) })
			ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})
			dir := filepath.Join(fs.CacheDir(), "sources", "x")
			lockPath := filepath.Join(dir, "pid.lock")

			release := func() {}
			switch tc.other {
			case "shared":
				release = lockfiletest.HoldShared(t, lockPath)
			case "exclusive":
				release = lockfiletest.Hold(t, lockPath)
			}

			var calls int
			unlock, excl, err := fs.CacheLockAcquireIngest(ctx, dir, "@x", tc.readFirst, func() (bool, error) {
				calls++
				return tc.valid, tc.validErr
			})
			switch {
			case tc.wantCalls < 0:
				require.Positive(t, calls)
			default:
				require.Equal(t, tc.wantCalls, calls)
			}
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Contains(t, err.Error(), "@x: acquire cache lock")
				release()
				require.False(t, lockfiletest.Held(t, lockPath), "the lock isn't left held")
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.wantExcl, excl)
			require.Equal(t, tc.wantExcl, lockfiletest.HeldExclusive(t, lockPath))
			require.True(t, lockfiletest.Held(t, lockPath))
			require.NoError(t, unlock())
			release()
			require.False(t, lockfiletest.Held(t, lockPath))
		})
	}
}

// TestFiles_Close_sweepsPrivateDirs verifies that closing Files removes the
// private cache dirs that no process holds the lock of, as left by a killed
// process, and leaves the others alone.
func TestFiles_Close_sweepsPrivateDirs(t *testing.T) {
	ctx, fs := newSweepingTestFiles(t)
	priv := filepath.Join(fs.CacheDir(), "private")

	staleDir := filepath.Join(priv, "stale")
	populateLeaf(t, staleDir)
	require.NoError(t, os.WriteFile(filepath.Join(staleDir, "pid.lock"), nil, 0o600))

	otherDir := filepath.Join(priv, "other")
	otherDB := populateLeaf(t, otherDir)
	lockfiletest.Hold(t, filepath.Join(otherDir, "pid.lock"))

	selfDir := filepath.Join(priv, "self")
	selfDB := populateLeaf(t, selfDir)
	unlock, err := fs.CacheLockAcquireDir(ctx, selfDir, "self")
	require.NoError(t, err)
	t.Cleanup(unlock)

	// Every dir so far is old enough to sweep. A new dir isn't, as another
	// ingest may be about to lock it.
	old := time.Now().Add(-2 * time.Minute)
	for _, dir := range []string{staleDir, otherDir, selfDir} {
		require.NoError(t, os.Chtimes(dir, old, old))
	}
	newDir := filepath.Join(priv, "new")
	newDB := populateLeaf(t, newDir)

	require.NoError(t, fs.Close())
	require.False(t, ioz.DirExists(staleDir), "the stale private dir is removed")
	require.True(t, ioz.FileAccessible(otherDB), "another process's private dir is left alone")
	require.True(t, ioz.FileAccessible(selfDB), "this process's private dir is left alone")
	require.True(t, ioz.FileAccessible(newDB), "a new private dir is left alone")
}

// TestFiles_Close_prunesEmptyDirs verifies that closing Files prunes the empty
// dirs in the cache dir, including when the cache dir holds a file, such as
// the update-check.json that "sq version" writes there. A leaf with a cache
// DB is left alone.
func TestFiles_Close_prunesEmptyDirs(t *testing.T) {
	for _, topFile := range []bool{false, true} {
		t.Run(tu.Name("top_file", topFile), func(t *testing.T) {
			_, fs := newSweepingTestFiles(t)
			sources := filepath.Join(fs.CacheDir(), "sources")
			// The dir of the grp group, as left by "sq cache clear @grp/data".
			emptyDir := filepath.Join(sources, "grp")
			require.NoError(t, os.MkdirAll(emptyDir, 0o700))
			leafDB := populateLeaf(t, filepath.Join(sources, "prod", "abcd1234"))

			topFilePath := filepath.Join(fs.CacheDir(), "update-check.json")
			if topFile {
				require.NoError(t, os.WriteFile(topFilePath, []byte("{}"), 0o600))
			}

			require.NoError(t, fs.Close())
			require.False(t, ioz.DirExists(emptyDir), "the empty dir is pruned")
			require.True(t, ioz.FileAccessible(leafDB), "a leaf with a cache DB is left alone")
			require.Equal(t, topFile, ioz.FileAccessible(topFilePath))
		})
	}
}

// sweepTestTimeout is the cache sweep budget for tests that assert the
// sweep's effects. On a slow machine, taking the config lock alone can
// outlast the default budget, which skips the sweep. See #2126.
const sweepTestTimeout = time.Minute

// newSweepingTestFiles is newTestFiles, with a cache sweep budget long enough
// that a slow machine doesn't skip the sweep that Close runs.
func newSweepingTestFiles(t *testing.T) (context.Context, *files.Files) {
	t.Helper()
	ctx, fs := newTestFiles(t)
	files.SetSweepTimeout(fs, sweepTestTimeout)
	return ctx, fs
}

// TestFiles_New_sweepTimeout verifies the default budget of the cache sweep
// that Close runs. Tests that assert the sweep's effects override it, so this
// is what keeps sq's own budget covered.
func TestFiles_New_sweepTimeout(t *testing.T) {
	_, fs := newTestFiles(t)
	require.Equal(t, 500*time.Millisecond, files.SweepTimeout(fs))
}

// TestFiles_Close_missingCacheDir verifies that closing Files whose cache dir
// doesn't exist, as before sq first writes to the cache, logs no warning: there's
// nothing to sweep. See #2136.
func TestFiles_Close_missingCacheDir(t *testing.T) {
	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx := lg.NewContext(context.Background(), log)
	cacheDir := filepath.Join(tu.TempDir(t), "cache")

	fs, err := files.New(ctx, nil, testh.TempLockFunc(t), tu.TempDir(t, "temp"), cacheDir)
	require.NoError(t, err)
	files.SetSweepTimeout(fs, sweepTestTimeout)
	require.NoDirExists(t, cacheDir)

	require.NoError(t, fs.Close())
	require.Empty(t, buf.String())
	require.NoDirExists(t, cacheDir)
}

// TestFiles_Close_sweepTimeout verifies that the cache sweep that Close runs
// is skipped when taking the config lock outlasts the default budget, as on
// the loaded CI runner of #2126, and runs with the budget that
// newSweepingTestFiles sets. The test runs in a synctest bubble, so the lock's
// delay and the sweep's deadline use a fake clock, and the outcome doesn't
// depend on how fast the machine is.
func TestFiles_Close_sweepTimeout(t *testing.T) {
	const lockDelay = 700 * time.Millisecond

	testCases := []struct {
		name       string
		budget     time.Duration // zero for the default
		wantPruned bool
	}{
		{name: "default", wantPruned: false},
		{name: "long", budget: sweepTestTimeout, wantPruned: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// The dirs are made outside the bubble, so that their cleanup,
			// which on Windows retries for a while, runs on the real clock.
			tmpDir, cacheDir := tu.TempDir(t, "temp"), tu.TempDir(t, "cache")

			synctest.Test(t, func(t *testing.T) {
				ctx := lg.NewContext(context.Background(), lgt.New(t))
				slowLock := func(ctx context.Context) (func(), error) {
					select {
					case <-time.After(lockDelay):
						return func() {}, nil
					case <-ctx.Done():
						return nil, errz.Err(context.Cause(ctx))
					}
				}
				fs, err := files.New(ctx, nil, slowLock, tmpDir, cacheDir)
				require.NoError(t, err)
				// If an assertion fails before the Close below, this releases
				// fs's temp lock. A second Close is a no-op.
				t.Cleanup(func() { _ = fs.Close() })
				require.Less(t, files.SweepTimeout(fs), lockDelay)
				if tc.budget != 0 {
					files.SetSweepTimeout(fs, tc.budget)
				}

				emptyDir := filepath.Join(fs.CacheDir(), "sources", "grp")
				require.NoError(t, os.MkdirAll(emptyDir, 0o700))

				// On the fake clock, Close takes as long as the lock, or the
				// budget if that's shorter: the lock gives up at the deadline.
				start := time.Now()
				require.NoError(t, fs.Close())
				require.Equal(t, min(lockDelay, files.SweepTimeout(fs)), time.Since(start))
				require.Equal(t, !tc.wantPruned, ioz.DirExists(emptyDir))
			})
		})
	}
}

var _ io.Closer = (*files.Files)(nil)
