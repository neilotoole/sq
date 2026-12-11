package files

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/streamcache"

	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// onDiskBody is the content of the download that the tests in this file put
// on disk.
const onDiskBody = "a,b\n1,2\n"

// streamBody is the content of the download stream that the tests in this
// file put on record. It differs in size from onDiskBody.
const streamBody = "a,b\n1,2\n3,4\n"

// newOnDiskCache sets up a valid ingest cache of a remote source, as an
// ingest in another process leaves it: the download on disk, the cache DB,
// and the checksum of the download. No server is involved.
func newOnDiskCache(t *testing.T) (fs *Files, src *source.Source, dlFile string) {
	t.Helper()
	fs = newInternalFiles(t)
	src = &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: "http://127.0.0.1:1/data.csv"}

	_, dlFile, err := fs.downloadPaths(src)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(dlFile), 0o700))
	require.NoError(t, os.WriteFile(dlFile, []byte(onDiskBody), 0o600))

	_, cacheDB, checksums, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cacheDB, nil, 0o600))
	sum, err := checksum.ForFile(dlFile)
	require.NoError(t, err)
	require.NoError(t, checksum.WriteFile(checksums, sum, dlFile))
	return fs, src, dlFile
}

// TestCachedBackingSourceOnDisk_valid verifies that a remote source's cache
// is valid against its download on disk.
func TestCachedBackingSourceOnDisk_valid(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	_, ok, err := fs.CachedBackingSourceOnDisk(ctx, src)
	require.NoError(t, err)
	require.True(t, ok)
}

// TestCachedBackingSourceOnDisk_downloadReplaced verifies that if another
// process replaces the download while it's checked, the cache counts as not
// valid, rather than failing the check.
func TestCachedBackingSourceOnDisk_downloadReplaced(t *testing.T) {
	fs, src, dlFile := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	onDiskCheckHook = func() { require.NoError(t, os.Remove(dlFile)) }
	t.Cleanup(func() { onDiskCheckHook = nil })

	_, ok, err := fs.CachedBackingSourceOnDisk(ctx, src)
	require.NoError(t, err)
	require.False(t, ok)
}

// TestCachedBackingSourceOnDisk_downloadCacheOff verifies that with download
// caching disabled, a remote source's cache isn't valid against its download
// on disk, which nothing would refresh: whether set for the source, or in
// the context.
func TestCachedBackingSourceOnDisk_downloadCacheOff(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	off := options.Options{OptDownloadCache.Key(): false}

	_, ok, err := fs.CachedBackingSourceOnDisk(options.NewContext(ctx, off), src)
	require.NoError(t, err)
	require.False(t, ok)

	srcOff := src.Clone()
	srcOff.Options = off
	_, ok, err = fs.CachedBackingSourceOnDisk(ctx, srcOff)
	require.NoError(t, err)
	require.False(t, ok)
}

// newFilledStream returns a stream of body that has been read to its end, as
// the stream of a completed download has.
func newFilledStream(t *testing.T, body string) *streamcache.Stream {
	t.Helper()
	stream := streamcache.New(strings.NewReader(body))
	r := stream.NewReader(context.Background())
	stream.Seal()
	_, err := io.Copy(io.Discard, r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	return stream
}

// TestFilesize_downloadOnDisk verifies that Filesize gets the size of a
// remote source's download on disk without taking the download lock, so that
// it doesn't wait for a download of the source in another process.
func TestFilesize_downloadOnDisk(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	downloadLockHook = func() { t.Error("Filesize took the download lock") }
	t.Cleanup(func() { downloadLockHook = nil })

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(onDiskBody)), size)
}

// TestFilesize_downloadStatFails verifies that when Filesize can't look for
// a remote source's download, for a reason other than that the download
// isn't there, it fails with that error, without waiting for the download
// lock.
func TestFilesize_downloadStatFails(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	// A path with a NUL in it is invalid on every platform.
	fs.downloadedFiles[src.Handle] = "invalid\x00path"

	downloadLockHook = func() { t.Error("Filesize took the download lock") }
	t.Cleanup(func() { downloadLockHook = nil })

	_, err := fs.Filesize(ctx, src)
	require.Error(t, err)
	require.NotErrorIs(t, err, os.ErrNotExist)
}

// TestFilesize_downloadStream verifies that Filesize gets the size of a
// remote source from the download stream that fs has on record, rather than
// from the download on disk, and without taking the download lock.
func TestFilesize_downloadStream(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	fs.streams[src.Handle] = newFilledStream(t, streamBody)

	downloadLockHook = func() { t.Error("Filesize took the download lock") }
	t.Cleanup(func() { downloadLockHook = nil })

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(streamBody)), size)
}

// TestFilesize_downloadPutInPlace verifies that when Filesize doesn't find a
// remote source's download on disk, it waits for the download lock, and
// looks again: a download in another process may be putting the file in
// place. That goes too for a download that this process has on record. The
// other process may hold the lock for longer than Filesize waits, as an
// ingest with the ingest cache disabled does, so Filesize also looks again
// if the lock stays busy. If the wait fails for another reason, or fails
// with the context canceled, it doesn't look again.
//
// Filesize doesn't hold fs's mutex while it waits, which would hold up
// everything else that takes the mutex, and it releases the download lock
// if it took it. If the download isn't there once Filesize has the lock,
// it may be fs itself that is putting it in place: Filesize consults fs's
// record of downloads again, and the size is that of a download stream that
// fs has started in the meantime.
func TestFilesize_downloadPutInPlace(t *testing.T) {
	testCases := []struct {
		name string

		// remembered is whether this process has the download on record,
		// as it does once it has checked the download against the server.
		remembered bool

		// noWait is whether the lock timeout is zero. Filesize then makes
		// a single attempt at the lock, which doesn't consult the context.
		noWait bool

		// lockFails is whether the download lock can't be taken, although
		// no process holds it: there's a dir where the lock file goes.
		lockFails bool

		// releases is whether the other process releases the download lock
		// once the download is in place.
		releases bool

		// downloads is whether it's fs that downloads the source while
		// Filesize waits, rather than another process: there's no file on
		// disk when Filesize looks again, and fs has the download's stream
		// on record.
		downloads bool

		// cancels is whether the context is canceled once the download is
		// in place. If so, cause is what it's canceled with, if that isn't
		// context.Canceled.
		cancels bool
		cause   error

		// wantErr is an error that the error from Filesize matches, if
		// Filesize is to fail.
		wantErr error
	}{
		{name: "lock_released", releases: true},
		{name: "lock_released_remembered", remembered: true, releases: true},
		{name: "lock_released_downloads", releases: true, downloads: true},
		{name: "lock_stays_busy"},
		{name: "lock_fails", lockFails: true, wantErr: syscall.EISDIR},
		{name: "canceled", cancels: true, wantErr: context.Canceled},
		{name: "canceled_no_wait", noWait: true, cancels: true, wantErr: lockfile.ErrBusy},
		// The context's cause is itself a busy lock, as when an errgroup
		// cancels its context because a lock that another of its
		// goroutines waited for stayed busy.
		{name: "canceled_busy_cause", cancels: true, cause: lockfile.ErrBusy, wantErr: lockfile.ErrBusy},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newInternalFiles(t)
			ctx, cancel := context.WithCancelCause(lg.NewContext(context.Background(), lgt.New(t)))
			t.Cleanup(func() { cancel(nil) })
			timeout := 25 * time.Millisecond
			if tc.noWait {
				timeout = 0
			}
			ctx = options.NewContext(ctx, options.Options{OptCacheLockTimeout.Key(): timeout.String()})
			src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: "http://127.0.0.1:1/data.csv"}

			dlDir, dlFile, err := fs.downloadPaths(src)
			require.NoError(t, err)
			require.NoFileExists(t, dlFile)
			if tc.remembered {
				fs.downloadedFiles[src.Handle] = dlFile
			}

			// Another process holds the download lock, or the lock can't
			// be taken at all. Filesize looks for the download, and doesn't
			// find it. Just as Filesize goes to wait for the lock, another
			// process puts the download in place, or fs starts a download.
			lockPath := filepath.Join(filepath.Dir(dlDir), cacheLockName)
			release := func() {}
			if tc.lockFails {
				require.NoError(t, os.MkdirAll(lockPath, 0o700))
			} else {
				release = lockfiletest.Hold(t, lockPath)
			}
			downloadLockHook = func() {
				if !fs.mu.TryLock() {
					// Not a fatal failure: that can end the test with fs.mu
					// held, and the cleanup that closes fs then hangs.
					t.Error("Filesize holds fs.mu while it waits for the download lock")
					return
				}
				fs.mu.Unlock()
				if tc.downloads {
					stream := newFilledStream(t, streamBody)
					fs.mu.Lock()
					fs.streams[src.Handle] = stream
					fs.mu.Unlock()
				} else {
					require.NoError(t, os.MkdirAll(filepath.Dir(dlFile), 0o700))
					require.NoError(t, os.WriteFile(dlFile, []byte(onDiskBody), 0o600))
				}
				if tc.releases {
					release()
				}
				if tc.cancels {
					cancel(tc.cause)
				}
			}
			t.Cleanup(func() { downloadLockHook = nil })

			size, err := fs.Filesize(ctx, src)
			lock, errLock := lockfile.New(lockPath)
			require.NoError(t, errLock)
			require.False(t, lock.HeldByProcess(), "Filesize left the download lock held")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			wantSize := len(onDiskBody)
			if tc.downloads {
				wantSize = len(streamBody)
			}
			require.Equal(t, int64(wantSize), size)
		})
	}
}

// TestFilesize_downloadLockNotHeldForMutex verifies that Filesize doesn't
// hold a remote source's download lock while it waits for fs's mutex. The
// holder of the mutex may itself be waiting for the download lock of another
// source, and the process that holds that lock for this one.
func TestFilesize_downloadLockNotHeldForMutex(t *testing.T) {
	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: "http://127.0.0.1:1/data.csv"}

	dlDir, dlFile, err := fs.downloadPaths(src)
	require.NoError(t, err)
	require.NoFileExists(t, dlFile)
	lock, err := lockfile.New(filepath.Join(filepath.Dir(dlDir), cacheLockName))
	require.NoError(t, err)

	// Filesize looks for the download, and doesn't find it. Just as it goes
	// to take the download lock, something else takes fs's mutex, and keeps
	// it. Filesize takes the lock, still doesn't find the download, and
	// goes to consult fs's record of downloads, which needs the mutex.
	downloadLockHook = fs.mu.Lock
	t.Cleanup(func() { downloadLockHook = nil })

	errCh := make(chan error, 1)
	go func() {
		_, errFilesize := fs.Filesize(ctx, src)
		errCh <- errFilesize
	}()

	// Give Filesize ample time to take the lock, and to get to the mutex.
	// Should it take longer, the test passes regardless: Filesize doesn't
	// hold the lock before it takes it.
	select {
	case err = <-errCh:
		fs.mu.Unlock()
		require.FailNow(t, "Filesize returned without consulting the record again", "error: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	// Filesize holds the lock for a moment, to look for the download: it's
	// a failure only if the lock stays held. The mutex is released before
	// the test can fail, or the cleanup that closes fs would hang.
	held := true
	for deadline := time.Now().Add(2 * time.Second); held && time.Now().Before(deadline); {
		if held = lock.HeldByProcess(); held {
			time.Sleep(5 * time.Millisecond)
		}
	}
	fs.mu.Unlock()
	require.False(t, held, "Filesize holds the download lock while it waits for fs.mu")
	require.ErrorIs(t, <-errCh, os.ErrNotExist)
}
