package files_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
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
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: srvr.URL}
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

	ctx, fs := newTestFiles(t)
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: srvr.URL}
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

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: srvr.URL}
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

// TestFiles_downloadLock_Filesize verifies that Filesize, which consults the
// downloader, takes the download lock.
func TestFiles_downloadLock_Filesize(t *testing.T) {
	srvr := newCSVServer(t, "a,b,c\n")

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	ctx = options.NewContext(ctx, options.Options{files.OptCacheLockTimeout.Key(): "25ms"})

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: srvr.URL}
	lockfiletest.Hold(t, downloadLockPath(t, fs, src))

	_, err := fs.Filesize(ctx, src)
	require.Error(t, err)
	require.Contains(t, err.Error(), "download: acquire cache lock")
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

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: "https://example.com/a.csv"}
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

	src := &source.Source{Handle: "@prod", Type: drivertype.CSV, Location: "/tmp/a.csv"}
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

	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: "https://example.com/a.csv"}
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

var _ io.Closer = (*files.Files)(nil)
