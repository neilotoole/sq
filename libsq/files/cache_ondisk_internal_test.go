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

// countLooksUnderMutex makes t fail if fs looks for a download on disk
// without holding its mutex. It returns the count of the looks that fs has
// made.
func countLooksUnderMutex(t *testing.T, fs *Files) (looks *int) {
	t.Helper()
	looks = new(int)
	downloadStatHook = func() {
		*looks++
		if fs.mu.TryLock() {
			fs.mu.Unlock()
			t.Error("Filesize looked for the download on disk without holding fs.mu")
		}
	}
	t.Cleanup(func() { downloadStatHook = nil })
	return looks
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
// it doesn't wait for a download of the source in another process. It looks
// for the download with fs's mutex held, so that the look can't coincide
// with a download that this process starts.
func TestFilesize_downloadOnDisk(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	downloadLockHook = func() { t.Error("Filesize took the download lock") }
	t.Cleanup(func() { downloadLockHook = nil })
	looks := countLooksUnderMutex(t, fs)

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(onDiskBody)), size)
	require.Equal(t, 1, *looks)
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
// everything else that takes the mutex. It does hold the mutex for each look,
// and consults fs's record of downloads each time: if this process has
// itself downloaded the source in the meantime, the size is that of the
// download's stream. Filesize releases the download lock if it took it.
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

		// downloads is whether this process itself downloads the source
		// while Filesize waits, so that fs has the download's stream on
		// record when Filesize looks again.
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
		{name: "lock_stays_busy_downloads", downloads: true},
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
			// process puts the download in place.
			lockPath := filepath.Join(filepath.Dir(dlDir), cacheLockName)
			release := func() {}
			if tc.lockFails {
				require.NoError(t, os.MkdirAll(lockPath, 0o700))
			} else {
				release = lockfiletest.Hold(t, lockPath)
			}
			downloadLockHook = func() {
				if !fs.mu.TryLock() {
					// Not a fatal failure: that would end the test with
					// fs.mu held, and the cleanup that closes fs would hang.
					t.Error("Filesize holds fs.mu while it waits for the download lock")
					return
				}
				fs.mu.Unlock()
				if tc.downloads {
					stream := newFilledStream(t, streamBody)
					fs.mu.Lock()
					fs.streams[src.Handle] = stream
					fs.mu.Unlock()
				}
				require.NoError(t, os.MkdirAll(filepath.Dir(dlFile), 0o700))
				require.NoError(t, os.WriteFile(dlFile, []byte(onDiskBody), 0o600))
				if tc.releases {
					release()
				}
				if tc.cancels {
					cancel(tc.cause)
				}
			}
			t.Cleanup(func() { downloadLockHook = nil })
			looks := countLooksUnderMutex(t, fs)

			size, err := fs.Filesize(ctx, src)
			require.Positive(t, *looks)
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
