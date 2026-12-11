package files

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/streamcache"

	"github.com/neilotoole/sq/libsq/core/errz"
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

// countRecordConsults makes t fail if fs consults its record of downloads
// without holding its mutex. It returns the count of the times that fs has
// consulted the record.
func countRecordConsults(t *testing.T, fs *Files) (consults *int) {
	t.Helper()
	consults = new(int)
	downloadRecordHook = func() {
		*consults++
		if fs.mu.TryLock() {
			fs.mu.Unlock()
			t.Error("Filesize consulted fs's record of downloads without holding fs.mu")
		}
	}
	t.Cleanup(func() { downloadRecordHook = nil })
	return consults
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
	require.ErrorIs(t, err, syscall.EINVAL)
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

// TestFilesize_streamFails verifies that when the stream that Filesize gets
// a size from fails to give it, as when the wait for it is canceled,
// Filesize returns that error with a stack trace.
func TestFilesize_streamFails(t *testing.T) {
	testCases := []struct {
		name string

		// handle and loc are the handle and location of the source.
		handle, loc string
	}{
		{name: "stdin", handle: source.StdinHandle, loc: source.StdinHandle},
		{name: "remote", handle: "@remote", loc: "http://127.0.0.1:1/data.csv"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newInternalFiles(t)
			ctx, cancel := context.WithCancel(lg.NewContext(context.Background(), lgt.New(t)))
			cancel()
			src := &source.Source{Handle: tc.handle, Type: drivertype.CSV, Location: tc.loc}

			// The stream is never read, so its total never arrives.
			fs.streams[src.Handle] = streamcache.New(strings.NewReader(streamBody))

			_, err := fs.Filesize(ctx, src)
			require.ErrorIs(t, err, context.Canceled)
			require.NotEmpty(t, errz.Stacks(err))
		})
	}
}

// TestFilesize_downloadPutInPlace verifies that when Filesize doesn't find a
// remote source's download on disk, it waits for the download lock, and
// looks again: a download in another process may be putting the file in
// place. That goes too for a download that this process has on record. The
// other process may hold the lock for longer than Filesize waits, as an
// ingest with the ingest cache disabled does, so Filesize also looks again
// if the lock stays busy. If the wait fails for another reason, or fails
// with the context canceled, it doesn't look again. If it looks again and
// fails for a reason other than that the download isn't there, it returns
// that error.
//
// Filesize doesn't hold fs's mutex while it waits, which would hold up
// everything else that takes the mutex, and it releases the download lock
// if it took it. In none of these cases does it consult fs's record of
// downloads a second time.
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

		// putsDir is whether what the other process puts where the
		// download goes is a dir, rather than a file. putsNothing is
		// whether it puts nothing there at all.
		putsDir, putsNothing bool

		// releases is whether the other process releases the download lock
		// once the download is in place.
		releases bool

		// cancels is whether the context is canceled once the download is
		// in place. If so, cause is what it's canceled with, if that isn't
		// context.Canceled.
		cancels bool
		cause   error

		// wantErr is an error that the error from Filesize matches, and
		// wantErrContains is text that its message contains, if Filesize
		// is to fail.
		wantErr         error
		wantErrContains string
	}{
		{name: "lock_released", releases: true},
		{name: "lock_released_remembered", remembered: true, releases: true},
		{name: "lock_released_not_a_file", putsDir: true, releases: true, wantErrContains: "not a file"},
		{name: "lock_stays_busy"},
		{name: "lock_stays_busy_nothing_put", putsNothing: true, wantErr: lockfile.ErrBusy},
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
			// process puts the download in place, as a rule.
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
				switch {
				case tc.putsNothing:
				case tc.putsDir:
					require.NoError(t, os.MkdirAll(dlFile, 0o700))
				default:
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
			consults := countRecordConsults(t, fs)

			size, err := fs.Filesize(ctx, src)
			lock, errLock := lockfile.New(lockPath)
			require.NoError(t, errLock)
			require.False(t, lock.HeldByProcess(), "Filesize left the download lock held")
			require.Equal(t, 1, *consults)
			switch {
			case tc.wantErr != nil:
				require.ErrorIs(t, err, tc.wantErr)
			case tc.wantErrContains != "":
				require.ErrorContains(t, err, tc.wantErrContains)
				require.NotErrorIs(t, err, os.ErrNotExist)
			default:
				require.NoError(t, err)
				require.Equal(t, int64(len(onDiskBody)), size)
			}
		})
	}
}

// TestFilesize_downloadNotThere verifies that when Filesize doesn't find a
// remote source's download on disk, even with the download lock held, it
// consults fs's record of downloads a second time, in case fs has started a
// download of the source, before it reports that the download isn't there.
//
// Filesize has released the download lock when it takes fs's mutex to do
// so. Had it not, it would have held the lock while it waited for the mutex,
// and the holder of the mutex may itself be waiting for the download lock of
// another source, and the process that holds that lock for this one.
func TestFilesize_downloadNotThere(t *testing.T) {
	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: "http://127.0.0.1:1/data.csv"}

	dlDir, dlFile, err := fs.downloadPaths(src)
	require.NoError(t, err)
	require.NoFileExists(t, dlFile)
	lock, err := lockfile.New(filepath.Join(filepath.Dir(dlDir), cacheLockName))
	require.NoError(t, err)

	lockTaken := false
	downloadLockHook = func() { lockTaken = true }
	t.Cleanup(func() { downloadLockHook = nil })
	consults := countRecordConsults(t, fs)
	consult := downloadRecordHook
	downloadRecordHook = func() {
		consult()
		if lock.HeldByProcess() {
			t.Error("Filesize holds the download lock as it takes fs.mu")
		}
	}

	_, err = fs.Filesize(ctx, src)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.True(t, lockTaken)
	require.Equal(t, 2, *consults)
}

// TestFilesize_downloadStarted verifies that when fs starts a download of a
// remote source just after Filesize has consulted fs's record of downloads,
// Filesize gets the size from that download's stream, once the download
// completes. Filesize doesn't find the download on disk, with or without the
// download lock, which doesn't keep out a download in the same process. It
// then consults the record a second time, and finds the stream.
func TestFilesize_downloadStarted(t *testing.T) {
	const body = "a,b\n1,2\n3,4\n5,6\n"

	// The server sends the start of the body, and holds back the rest
	// until the test lets it go.
	rest := make(chan struct{})
	sendRest := sync.OnceFunc(func() { close(rest) })
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(body[:4]))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-rest:
		case <-r.Context().Done():
		}
		_, _ = w.Write([]byte(body[4:]))
	}))
	t.Cleanup(srvr.Close)
	t.Cleanup(sendRest)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{Handle: "@remote", Type: drivertype.CSV, Location: srvr.URL}

	// Filesize consults the record, and doesn't find the download on disk.
	// Just as it goes to take the download lock, fs starts a download of
	// the source, which takes the lock too: that's the hook's second call.
	var r io.ReadCloser
	lockCalls := 0
	downloadLockHook = func() {
		if lockCalls++; lockCalls > 1 {
			return
		}
		if !fs.mu.TryLock() {
			// NewReader takes fs.mu, so it would never return.
			t.Error("Filesize holds fs.mu while it waits for the download lock")
			return
		}
		fs.mu.Unlock()
		var errReader error
		r, errReader = fs.NewReader(ctx, src, true)
		require.NoError(t, errReader)
		t.Cleanup(func() { _ = r.Close() })
	}
	t.Cleanup(func() { downloadLockHook = nil })

	// When Filesize consults the record the second time, the download is
	// still in progress. Only then is it read to its end.
	consults := countRecordConsults(t, fs)
	consult := downloadRecordHook
	readErr := make(chan error, 1)
	downloadRecordHook = func() {
		if consult(); *consults != 2 {
			return
		}
		go func() {
			sendRest()
			_, errCopy := io.Copy(io.Discard, r)
			readErr <- errCopy
		}()
	}

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(body)), size)
	require.Equal(t, 2, *consults)
	require.NoError(t, <-readErr)
}
