package files

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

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

// TestFilesize_downloadPutInPlace verifies that when Filesize doesn't find a
// remote source's download on disk, it waits for the download lock, and
// looks again: a download in another process may be putting the file in
// place. That goes too for a download that this process has on record. The
// other process may hold the lock for longer than Filesize waits, as an
// ingest with the ingest cache disabled does, so Filesize also looks again
// if the lock stays busy. If the wait fails for another reason, or fails
// with the context canceled, it doesn't look again. Filesize doesn't hold
// fs's mutex while it waits, which would hold up every other use of fs.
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
			// process puts the download in place.
			lockPath := filepath.Join(filepath.Dir(dlDir), cacheLockName)
			release := func() {}
			if tc.lockFails {
				require.NoError(t, os.MkdirAll(lockPath, 0o700))
			} else {
				release = lockfiletest.Hold(t, lockPath)
			}
			downloadLockHook = func() {
				require.True(t, fs.mu.TryLock(), "Filesize holds fs.mu while it waits for the download lock")
				fs.mu.Unlock()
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

			size, err := fs.Filesize(ctx, src)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(len(onDiskBody)), size)
		})
	}
}
