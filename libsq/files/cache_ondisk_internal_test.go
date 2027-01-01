package files

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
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
	"github.com/neilotoole/sq/libsq/files/internal/downloader"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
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
	src = &source.Source{
		Handle: "@remote", Location: location.Parse(drivertype.CSV, "http://127.0.0.1:1/data.csv"),
	}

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

// countStats makes t fail if fs looks on disk for a download while it holds
// its mutex. It returns the count of the times that fs has looked.
func countStats(t *testing.T, fs *Files) (stats *int) {
	t.Helper()
	stats = new(int)
	downloadStatHook = func() {
		*stats++
		if !fs.mu.TryLock() {
			t.Error("Filesize looked on disk for the download while holding fs.mu")
			return
		}
		fs.mu.Unlock()
	}
	t.Cleanup(func() { downloadStatHook = nil })
	return stats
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
	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	fs.downloadedFiles[dlDir] = "invalid\x00path"

	downloadLockHook = func() { t.Error("Filesize took the download lock") }
	t.Cleanup(func() { downloadLockHook = nil })

	_, err = fs.Filesize(ctx, src)
	require.ErrorIs(t, err, syscall.EINVAL)
}

// TestFilesize_downloadStream verifies that Filesize gets the size of a
// remote source from the download stream that fs has on record, rather than
// from the download on disk, and without taking the download lock.
func TestFilesize_downloadStream(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	fs.streams[dlDir] = newFilledStream(t, streamBody)

	downloadLockHook = func() { t.Error("Filesize took the download lock") }
	t.Cleanup(func() { downloadLockHook = nil })

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(streamBody)), size)

	t.Run("nil_context", func(t *testing.T) {
		var nilCtx context.Context
		size, err := fs.Filesize(nilCtx, src)
		require.NoError(t, err)
		require.Equal(t, int64(len(streamBody)), size)
	})
}

// TestFilesize_downloadReaderClosedEarly verifies that Filesize fails at
// once for a remote source whose download's only reader was closed before
// the download finished, instead of waiting for a total that no reader is
// left to produce.
func TestFilesize_downloadReaderClosedEarly(t *testing.T) {
	body := strings.Repeat("a,b\n1,2\n", 1<<17) // 1 MiB.
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{
		Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+"/data.csv"),
	}

	r, err := fs.NewReader(ctx, src, true)
	require.NoError(t, err)
	_, err = io.ReadFull(r, make([]byte, 16))
	require.NoError(t, err)
	require.NoError(t, r.Close())

	ctxSize, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err = fs.Filesize(ctxSize, src)
	require.ErrorContains(t, err, "finished before it was read to its end")
	require.NotErrorIs(t, err, context.DeadlineExceeded)

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(ctx)
		cause := errz.New("size request canceled")
		cancel(cause)

		// Both completion and cancellation are ready, so exercise both select paths.
		for range 32 {
			_, err := fs.Filesize(ctx, src)
			require.ErrorIs(t, err, cause)
		}
	})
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
			src := &source.Source{Handle: tc.handle, Location: location.Parse(drivertype.CSV, tc.loc)}

			// The stream is never read, so its total never arrives.
			key := source.StdinHandle
			if location.KindOf(tc.loc) == location.KindHTTP {
				var err error
				key, _, err = fs.downloadPaths(src)
				require.NoError(t, err)
			}
			fs.streams[key] = streamcache.New(strings.NewReader(streamBody))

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
// with the context canceled, it doesn't look again. If it looks again with
// the lock held, and fails for a reason other than that the download isn't
// there, it returns that error. If it looks again because the lock stayed
// busy, and doesn't get a size, it reports the busy lock, whatever that look
// failed with.
//
// Filesize doesn't hold fs's mutex while it waits, which would hold up
// everything else that takes the mutex, nor while it looks. If it took the
// download lock, it holds it as it looks again, and then releases it. In
// none of these cases does it consult fs's record of downloads a second
// time.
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
		{name: "lock_stays_busy_not_a_file", putsDir: true, wantErr: lockfile.ErrBusy},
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
			src := &source.Source{
				Handle: "@remote", Location: location.Parse(drivertype.CSV, "http://127.0.0.1:1/data.csv"),
			}

			dlDir, dlFile, err := fs.downloadPaths(src)
			require.NoError(t, err)
			require.NoFileExists(t, dlFile)
			if tc.remembered {
				fs.downloadedFiles[dlDir] = dlFile
			}

			// Another process holds the download lock, or the lock can't
			// be taken at all. Filesize looks for the download, and doesn't
			// find it. Just as Filesize goes to wait for the lock, another
			// process puts the download in place, as a rule.
			lockPath := filepath.Join(filepath.Dir(dlDir), cacheLockName)
			lock, err := lockfile.New(lockPath)
			require.NoError(t, err)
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

			// Filesize takes the lock if the other process releases it, and
			// then has it as it looks again.
			stats := countStats(t, fs)
			countStat := downloadStatHook
			downloadStatHook = func() {
				if countStat(); *stats == 2 && tc.releases && !lock.HeldByProcess() {
					t.Error("Filesize looked again without holding the download lock")
				}
			}

			// Filesize looks again unless the wait for the lock failed for a
			// reason other than a busy lock, or with the context canceled.
			wantStats := 2
			if tc.lockFails || tc.cancels {
				wantStats = 1
			}

			size, err := fs.Filesize(ctx, src)
			require.False(t, lock.HeldByProcess(), "Filesize left the download lock held")
			require.Equal(t, 1, *consults)
			require.Equal(t, wantStats, *stats)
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
// Filesize holds the download lock as it looks the second time, and has
// released it when it takes fs's mutex to consult the record. Had it not, it
// would have held the lock while it waited for the mutex, and the holder of
// the mutex may itself be waiting for the download lock of another source,
// and the process that holds that lock for this one. Nor does Filesize hold
// the mutex at either look.
func TestFilesize_downloadNotThere(t *testing.T) {
	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{
		Handle: "@remote", Location: location.Parse(drivertype.CSV, "http://127.0.0.1:1/data.csv"),
	}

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

	stats := countStats(t, fs)
	countStat := downloadStatHook
	downloadStatHook = func() {
		if countStat(); *stats == 2 && !lock.HeldByProcess() {
			t.Error("Filesize looked again without holding the download lock")
		}
	}

	_, err = fs.Filesize(ctx, src)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.True(t, lockTaken)
	require.Equal(t, 2, *consults)
	require.Equal(t, 2, *stats)
}

// TestFilesize_downloadStarted verifies that when fs starts a download of a
// remote source just after Filesize has consulted fs's record of downloads,
// Filesize gets the size from that download's stream, once the download
// completes. Filesize doesn't find the download on disk, with or without the
// download lock, which doesn't keep out a download in the same process. It
// then consults the record a second time, and finds the stream.
//
// The download holds the download lock too, until it completes. When
// Filesize releases its own hold on the lock, the download's hold remains.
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
	src := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL)}

	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	lock, err := lockfile.New(filepath.Join(filepath.Dir(dlDir), cacheLockName))
	require.NoError(t, err)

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
	reading := false
	readErr := make(chan error, 1)
	downloadRecordHook = func() {
		if consult(); *consults != 2 || r == nil {
			return
		}
		if !lock.HeldByProcess() {
			t.Error("Filesize released the download's hold on the download lock")
		}
		reading = true
		go func() {
			sendRest()
			_, errCopy := io.Copy(io.Discard, r)
			readErr <- errCopy
		}()
	}

	// If nothing reads the download to its end, a Filesize that waits for
	// the download never returns: the timeout makes the test fail instead.
	ctxSize, cancelSize := context.WithTimeout(ctx, time.Minute)
	t.Cleanup(cancelSize)
	stats := countStats(t, fs)
	size, err := fs.Filesize(ctxSize, src)
	if reading {
		// The read is over before anything can end the test, so that the
		// cleanup that closes r doesn't do so while it is being read.
		errRead := <-readErr
		defer func() { require.NoError(t, errRead) }()
	}
	require.NoError(t, err)
	require.Equal(t, int64(len(body)), size)
	require.Equal(t, 2, *consults)
	require.Equal(t, 2, *stats)
	require.True(t, reading)
}

// TestFilesize_downloadNotCached verifies that Filesize gets the size from
// the stream of a download that fs started just after Filesize consulted
// fs's record of downloads, when that download has already completed, and
// wasn't cached, as the server can require. There's then no file on disk
// for Filesize to find, and when it consults the record a second time, the
// record has the stream, which is at its end.
func TestFilesize_downloadNotCached(t *testing.T) {
	const body = "a,b\n1,2\n3,4\n5,6\n"

	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL)}

	_, dlFile, err := fs.downloadPaths(src)
	require.NoError(t, err)

	// Just as Filesize goes to take the download lock, fs downloads the
	// source to its end. The download takes the lock too: that's the
	// hook's second call.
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
		r, errReader := fs.NewReader(ctx, src, true)
		require.NoError(t, errReader)
		_, errCopy := io.Copy(io.Discard, r)
		require.NoError(t, errCopy)
		require.NoError(t, r.Close())
	}
	t.Cleanup(func() { downloadLockHook = nil })
	consults := countRecordConsults(t, fs)
	stats := countStats(t, fs)

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(body)), size)
	require.Equal(t, 2, *consults)
	require.Equal(t, 2, *stats)
	require.NoFileExists(t, dlFile)
}

// TestWriteIngestChecksum_downloadReads verifies that the ingest cache
// checksum of a remote source is that of the download its readers read, and
// that it isn't written unless they read a single download, in src's
// download file (#1774).
func TestWriteIngestChecksum_downloadReads(t *testing.T) {
	errDownload := errors.New("download failed")
	testCases := []struct {
		name string
		// reads returns the downloads read, given src's download file.
		reads   func(t *testing.T, dlFile string) []downloadRead
		want    checksum.Checksum
		wantErr error
	}{
		{
			name:  "none",
			reads: func(*testing.T, string) []downloadRead { return nil },
		},
		{
			name: "one",
			reads: func(_ *testing.T, dlFile string) []downloadRead {
				return []downloadRead{{path: dlFile, sum: "aaaa"}}
			},
			want: "aaaa",
		},
		{
			name: "same_twice",
			reads: func(_ *testing.T, dlFile string) []downloadRead {
				return []downloadRead{{path: dlFile, sum: "aaaa"}, {path: dlFile, sum: "aaaa"}}
			},
			want: "aaaa",
		},
		{
			name: "two_different",
			reads: func(_ *testing.T, dlFile string) []downloadRead {
				return []downloadRead{{path: dlFile, sum: "aaaa"}, {path: dlFile, sum: "bbbb"}}
			},
		},
		{
			name: "other_file",
			reads: func(_ *testing.T, dlFile string) []downloadRead {
				return []downloadRead{{path: dlFile + ".other", sum: "aaaa"}}
			},
		},
		{
			name: "uncached_stream",
			reads: func(t *testing.T, _ string) []downloadRead {
				t.Helper()
				return []downloadRead{{stream: newFilledStream(t, streamBody)}}
			},
		},
		{
			name: "other_file_then_failed_stream",
			reads: func(t *testing.T, dlFile string) []downloadRead {
				t.Helper()
				stream := streamcache.New(iotest.ErrReader(errDownload))
				r := stream.NewReader(context.Background())
				_, err := io.ReadAll(r)
				require.ErrorIs(t, err, errDownload)
				require.NoError(t, r.Close())
				return []downloadRead{{path: dlFile + ".other", sum: "aaaa"}, {stream: stream}}
			},
			wantErr: errDownload,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fs, src, dlFile := newOnDiskCache(t)
			ctx := lg.NewContext(context.Background(), lgt.New(t))
			_, _, checksums, err := fs.CachePaths(src)
			require.NoError(t, err)
			require.NoError(t, os.Remove(checksums))

			dlDir, _, err := fs.downloadPaths(src)
			require.NoError(t, err)
			fs.downloadReads[dlDir] = tc.reads(t, dlFile)
			err = fs.WriteIngestChecksum(ctx, src, nil)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Empty(t, fs.downloadReads[dlDir], "the record is consumed")

			if tc.want == "" {
				require.NoFileExists(t, checksums)
				return
			}
			sums, err := checksum.ReadFile(checksums)
			require.NoError(t, err)
			require.Equal(t, map[string]checksum.Checksum{dlFile: tc.want}, sums)
		})
	}
}

// TestWriteIngestChecksum_uncachedStream verifies that the ingest cache
// checksum isn't written for a download stream that doesn't write its
// download to the cache, and that WriteIngestChecksum doesn't wait for such
// a stream: an ingest may read it only partway, and leave it unsealed, so
// that it never ends. The context is already canceled, so a wait would end
// in an error at once. A download error that a reader has already received
// still fails WriteIngestChecksum (#1774).
func TestWriteIngestChecksum_uncachedStream(t *testing.T) {
	errDownload := errors.New("download failed")
	testCases := []struct {
		name    string
		stream  func(t *testing.T) *streamcache.Stream
		wantErr error
	}{
		{
			name: "read_partway",
			stream: func(t *testing.T) *streamcache.Stream {
				t.Helper()
				pr, pw := io.Pipe()
				t.Cleanup(func() { _ = pw.Close() })
				stream := streamcache.New(io.MultiReader(strings.NewReader("a,b\n"), pr))
				r := stream.NewReader(context.Background())
				_, err := io.ReadFull(r, make([]byte, 4))
				require.NoError(t, err)
				require.NoError(t, r.Close())
				return stream
			},
		},
		{
			name: "failed",
			stream: func(t *testing.T) *streamcache.Stream {
				t.Helper()
				stream := streamcache.New(iotest.ErrReader(errDownload))
				r := stream.NewReader(context.Background())
				_, err := io.ReadAll(r)
				require.ErrorIs(t, err, errDownload)
				require.NoError(t, r.Close())
				return stream
			},
			wantErr: errDownload,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fs, src, _ := newOnDiskCache(t)
			_, _, checksums, err := fs.CachePaths(src)
			require.NoError(t, err)
			require.NoError(t, os.Remove(checksums))
			dlDir, _, err := fs.downloadPaths(src)
			require.NoError(t, err)
			fs.downloadReads[dlDir] = []downloadRead{{stream: tc.stream(t)}}

			ctx, cancel := context.WithCancel(lg.NewContext(context.Background(), lgt.New(t)))
			cancel()
			err = fs.WriteIngestChecksum(ctx, src, nil)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.NoFileExists(t, checksums)
		})
	}
}

// TestWriteIngestChecksum_replacedAfterOpen verifies that the ingest cache
// checksum of a remote source's download on disk is that of the file a
// reader opened, although another download replaces the file just after
// it's opened, before its checksum is computed (#1774).
func TestWriteIngestChecksum_replacedAfterOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows doesn't allow a file to be renamed over while it's open")
	}
	fs, src, dlFile := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	want, err := checksum.ForFile(dlFile)
	require.NoError(t, err)
	_, _, checksums, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.NoError(t, os.Remove(checksums))

	openDownloadHook = func(path string) {
		tmp := path + ".new"
		require.NoError(t, os.WriteFile(tmp, []byte(streamBody), 0o600))
		require.NoError(t, os.Rename(tmp, path))
	}
	t.Cleanup(func() { openDownloadHook = nil })

	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	fs.downloadedFiles[dlDir] = dlFile
	r, err := fs.NewReader(ctx, src, true)
	require.NoError(t, err)
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, onDiskBody, string(b), "the reader reads the file it opened")

	require.NoError(t, fs.WriteIngestChecksum(ctx, src, nil))
	sums, err := checksum.ReadFile(checksums)
	require.NoError(t, err)
	require.Equal(t, map[string]checksum.Checksum{dlFile: want}, sums)
	gotNow, err := checksum.ForFile(dlFile)
	require.NoError(t, err)
	require.NotEqual(t, want, gotNow, "the file at the path is the replacement")
}

// gatedCloser is a source whose Close waits until release is closed. It
// signals closing as Close starts.
type gatedCloser struct {
	io.Reader
	closing, release chan struct{}
}

func (g *gatedCloser) Close() error {
	close(g.closing)
	<-g.release
	return nil
}

// TestDownloadStreamErr_closingReader verifies that downloadStreamErr
// returns the error of a download that has ended, without waiting for the
// stream's last reader, which closes the source, such as the response body,
// while it holds the stream's lock.
func TestDownloadStreamErr_closingReader(t *testing.T) {
	errDownload := errors.New("download failed")
	src := &gatedCloser{
		Reader:  iotest.ErrReader(errDownload),
		closing: make(chan struct{}),
		release: make(chan struct{}),
	}
	stream := streamcache.New(src)
	r := stream.NewReader(context.Background())
	stream.Seal()
	_, err := io.ReadAll(r)
	require.ErrorIs(t, err, errDownload)

	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	<-src.closing
	t.Cleanup(func() {
		close(src.release)
		require.NoError(t, <-closed)
	})

	got := make(chan error, 1)
	go func() { got <- downloadStreamErr(stream) }()
	select {
	case err = <-got:
		require.ErrorIs(t, err, errDownload)
	case <-time.After(5 * time.Second):
		t.Fatal("downloadStreamErr waited for the closing reader")
	}
}

// TestWriteIngestChecksum_cachedStreamReadPartway verifies that
// WriteIngestChecksum doesn't wait for a download stream that writes its
// download to the cache, but that the ingest read only partway, through a
// reader that doesn't seal the stream: such a stream never ends. No checksum
// is written (#2080).
func TestWriteIngestChecksum_cachedStreamReadPartway(t *testing.T) {
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(streamBody))
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL)}

	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = io.ReadFull(r, make([]byte, 4))
	require.NoError(t, err)
	require.NoError(t, r.Close())
	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	require.Len(t, fs.downloadReads[dlDir], 1)
	stream := fs.downloadReads[dlDir][0].stream
	_, ok := downloader.CacheFileOf(stream)
	require.True(t, ok, "the stream writes its download to the cache")

	// If WriteIngestChecksum waits, the context ends the wait, so that the
	// test fails rather than hangs: WriteIngestChecksum holds fs.mu, which
	// fs.Close needs.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fs.WriteIngestChecksum(ctx, src, nil) }()
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		cancel()
		select {
		case err = <-done:
			t.Fatalf("WriteIngestChecksum waited for the stream, until canceled: %v", err)
		case <-time.After(5 * time.Second):
		}
		// WriteIngestChecksum ignores cancellation, and holds fs.mu, which
		// fs.Close needs: read the stream to its end, so that it returns.
		r = stream.NewReader(context.Background())
		_, _ = io.ReadAll(r)
		_ = r.Close()
		t.Fatalf("WriteIngestChecksum waited for the stream, and ignored cancellation: %v", <-done)
	}

	_, _, checksums, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.NoFileExists(t, checksums)
}

// TestRetireSealedStream verifies that a sealed download stream that has
// ended is retired, so that the next read gets the download afresh from the
// downloader, whose next download checks freshness with the server; that if
// its download wasn't put on disk, the download's size is kept; that a
// stream that isn't sealed stays registered; and that a sealed stream that's
// still being read is reported, rather than reused (#2080).
func TestRetireSealedStream(t *testing.T) {
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(streamBody))
	}))
	t.Cleanup(srvr.Close)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	newSrc := func(dlCache bool) *source.Source {
		return &source.Source{
			Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL),
			Options: options.Options{OptDownloadCache.Key(): dlCache},
		}
	}

	// read reads r, to the end if all is true, else partway.
	read := func(t *testing.T, r io.Reader, all bool) {
		t.Helper()
		if all {
			b, err := io.ReadAll(r)
			require.NoError(t, err)
			require.Equal(t, streamBody, string(b))
			return
		}
		_, err := io.ReadFull(r, make([]byte, 4))
		require.NoError(t, err)
	}

	// requireRetired requires that fs has retired src's stream, and whether
	// the next download checks freshness, and the download's kept size.
	requireRetired := func(t *testing.T, fs *Files, dlDir string, refetch bool, size int64) {
		t.Helper()
		require.NotContains(t, fs.streams, dlDir)
		require.Empty(t, fs.sealedStreams)
		require.NotContains(t, fs.interruptRead, dlDir)
		require.NotContains(t, fs.downloadedFiles, dlDir)
		require.Equal(t, refetch, func() bool { _, ok := fs.refetch[dlDir]; return ok }())
		gotSize, ok := fs.retiredSizes[dlDir]
		require.Equal(t, size >= 0, ok)
		if ok {
			require.Equal(t, size, gotSize)
		}
	}

	testCases := []struct {
		name    string
		dlCache bool
		// open opens and reads readers of src in fs, and returns those
		// still open.
		open        func(t *testing.T, fs *Files, src *source.Source) []io.Closer
		wantErr     bool
		wantRetired bool
		wantRefetch bool
		// wantSize is the kept size, or -1 for none.
		wantSize int64
	}{
		{
			name:    "on_disk",
			dlCache: true,
			open: func(t *testing.T, fs *Files, src *source.Source) []io.Closer {
				t.Helper()
				r, err := fs.NewReader(ctx, src, true)
				require.NoError(t, err)
				read(t, r, true)
				require.NoError(t, r.Close())
				return nil
			},
			wantRetired: true,
			wantRefetch: true,
			wantSize:    -1,
		},
		{
			name: "not_on_disk",
			open: func(t *testing.T, fs *Files, src *source.Source) []io.Closer {
				t.Helper()
				r, err := fs.NewReader(ctx, src, true)
				require.NoError(t, err)
				read(t, r, true)
				require.NoError(t, r.Close())
				return nil
			},
			wantRetired: true,
			wantRefetch: true,
			wantSize:    int64(len(streamBody)),
		},
		{
			// Done, but not Filled.
			name:    "closed_early",
			dlCache: true,
			open: func(t *testing.T, fs *Files, src *source.Source) []io.Closer {
				t.Helper()
				r, err := fs.NewReader(ctx, src, true)
				require.NoError(t, err)
				read(t, r, false)
				require.NoError(t, r.Close())
				return nil
			},
			wantRetired: true,
			wantRefetch: true,
			wantSize:    -1,
		},
		{
			// Filled, but the final reader is still open.
			name:    "filled_reader_open",
			dlCache: true,
			open: func(t *testing.T, fs *Files, src *source.Source) []io.Closer {
				t.Helper()
				r1, err := fs.NewReader(ctx, src, false)
				require.NoError(t, err)
				read(t, r1, true)
				require.NoError(t, r1.Close())
				r2, err := fs.NewReader(ctx, src, true)
				require.NoError(t, err)
				return []io.Closer{r2}
			},
			wantRetired: true,
			wantRefetch: true,
			wantSize:    -1,
		},
		{
			name:    "not_sealed",
			dlCache: true,
			open: func(t *testing.T, fs *Files, src *source.Source) []io.Closer {
				t.Helper()
				r, err := fs.NewReader(ctx, src, false)
				require.NoError(t, err)
				read(t, r, true)
				require.NoError(t, r.Close())
				return nil
			},
		},
		{
			name:    "being_read",
			dlCache: true,
			open: func(t *testing.T, fs *Files, src *source.Source) []io.Closer {
				t.Helper()
				r, err := fs.NewReader(ctx, src, true)
				require.NoError(t, err)
				read(t, r, false)
				return []io.Closer{r}
			},
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newInternalFiles(t)
			src := newSrc(tc.dlCache)
			for _, c := range tc.open(t, fs, src) {
				t.Cleanup(func() { require.NoError(t, c.Close()) })
			}

			dlDir, _, err := fs.downloadPaths(src)
			require.NoError(t, err)
			fs.mu.Lock()
			defer fs.mu.Unlock()
			err = fs.retireSealedStream(dlDir, src.Handle)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if !tc.wantRetired {
				require.Contains(t, fs.streams, dlDir)
				return
			}
			requireRetired(t, fs, dlDir, tc.wantRefetch, tc.wantSize)
		})
	}
}

// TestRetireSealedStream_closingReader verifies that retireSealedStream
// doesn't wait for a stream's last reader, which closes the stream's source,
// such as the response body, while it holds the stream's lock (#2080).
func TestRetireSealedStream_closingReader(t *testing.T) {
	fs := newInternalFiles(t)
	src := &gatedCloser{
		Reader:  strings.NewReader(streamBody),
		closing: make(chan struct{}),
		release: make(chan struct{}),
	}
	stream := streamcache.New(src)
	r := stream.NewReader(context.Background())
	stream.Seal()
	fs.mu.Lock()
	fs.streams["@remote"] = stream
	fs.sealedStreams[stream] = struct{}{}
	fs.mu.Unlock()
	_, err := io.ReadAll(r)
	require.NoError(t, err)

	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	<-src.closing
	released := false
	release := func() {
		if !released {
			released = true
			close(src.release)
			require.NoError(t, <-closed)
		}
	}
	t.Cleanup(release)

	got := make(chan error, 1)
	go func() {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		got <- fs.retireSealedStream("@remote", "@remote")
	}()
	select {
	case err = <-got:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		release()
		t.Fatalf("retireSealedStream waited for the closing reader: %v", <-got)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	require.NotContains(t, fs.streams, "@remote")
}

// TestCachedBackingSourceOnDisk_refetchPending verifies that a remote
// source's cache isn't valid against the download on disk while the next
// download of the source must check freshness with the server: the last
// download that this process retired wasn't put on disk, so the download on
// disk is an earlier one (#2080).
func TestCachedBackingSourceOnDisk_refetchPending(t *testing.T) {
	fs, src, _ := newOnDiskCache(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	_, ok, err := fs.CachedBackingSourceOnDisk(ctx, src)
	require.NoError(t, err)
	require.True(t, ok)

	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	fs.mu.Lock()
	fs.refetch[dlDir] = struct{}{}
	fs.mu.Unlock()
	_, ok, err = fs.CachedBackingSourceOnDisk(ctx, src)
	require.NoError(t, err)
	require.False(t, ok)
}

// TestFilesize_retiredSize verifies that Filesize reports the size of a
// retired download that wasn't put on disk while the next download of the
// source is pending, rather than the size of an earlier download on disk;
// and that a successful download clears it (#2080).
func TestFilesize_retiredSize(t *testing.T) {
	const retiredSize = 99
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	t.Run("pending", func(t *testing.T) {
		fs, src, _ := newOnDiskCache(t)
		dlDir, _, err := fs.downloadPaths(src)
		require.NoError(t, err)
		fs.mu.Lock()
		fs.retiredSizes[dlDir] = retiredSize
		fs.mu.Unlock()

		size, err := fs.Filesize(ctx, src)
		require.NoError(t, err)
		require.Equal(t, int64(len(onDiskBody)), size, "no download is pending")

		fs.mu.Lock()
		fs.refetch[dlDir] = struct{}{}
		fs.mu.Unlock()
		size, err = fs.Filesize(ctx, src)
		require.NoError(t, err)
		require.Equal(t, int64(retiredSize), size)
	})

	t.Run("cleared", func(t *testing.T) {
		srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/csv")
			_, _ = w.Write([]byte(streamBody))
		}))
		t.Cleanup(srvr.Close)
		fs := newInternalFiles(t)
		src := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL)}
		dlDir, _, err := fs.downloadPaths(src)
		require.NoError(t, err)
		fs.mu.Lock()
		fs.refetch[dlDir] = struct{}{}
		fs.retiredSizes[dlDir] = retiredSize
		fs.mu.Unlock()

		r, err := fs.NewReader(ctx, src, false)
		require.NoError(t, err)
		_, err = io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())

		fs.mu.Lock()
		_, refetch := fs.refetch[dlDir]
		_, retired := fs.retiredSizes[dlDir]
		fs.mu.Unlock()
		require.False(t, refetch)
		require.False(t, retired)
		size, err := fs.Filesize(ctx, src)
		require.NoError(t, err)
		require.Equal(t, int64(len(streamBody)), size)
	})
}

// TestEndIngest_closesPartlyReadDownload verifies that EndIngest closes the
// source of a download stream that an ingest read only partway, through a
// reader that didn't seal the stream: sealing a stream with no readers open
// doesn't close its source, so the download's response body and staging
// file would stay open, and its staging dir on disk (#2080).
func TestEndIngest_closesPartlyReadDownload(t *testing.T) {
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(streamBody))
	}))
	t.Cleanup(srvr.Close)
	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL)}

	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = io.ReadFull(r, make([]byte, 4))
	require.NoError(t, err)
	require.NoError(t, r.Close())

	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	stagingDir := filepath.Join(dlDir, "staging")
	require.DirExists(t, stagingDir, "the partly read download is being written")

	fs.EndIngest(ctx, src)
	_, err = os.Lstat(stagingDir)
	require.ErrorIs(t, err, os.ErrNotExist, "the staging dir is removed")
}

// TestUnlockWhenFilled_closesSourceFirst verifies that, for a stream that's
// done, unlockWhenFilled releases the download lock only once the stream's
// source is closed, so that a partly read download's staging dir is removed
// before another process can take the lock and write its own download there.
// The stream is sealed with no readers open, as by Files.EndIngest, so no
// reader closes its source (#2080).
func TestUnlockWhenFilled_closesSourceFirst(t *testing.T) {
	fs := newInternalFiles(t)
	src := &gatedCloser{
		Reader:  strings.NewReader(streamBody),
		closing: make(chan struct{}),
		release: make(chan struct{}),
	}
	release := sync.OnceFunc(func() { close(src.release) })
	t.Cleanup(release)
	stream := streamcache.New(src)
	stream.Seal()

	unlocked := make(chan struct{})
	fs.mu.Lock()
	fs.unlockWhenFilled(stream, func() { close(unlocked) })
	fs.mu.Unlock()

	select {
	case <-src.closing:
	case <-unlocked:
		t.Fatal("unlocked without closing the source")
	case <-time.After(5 * time.Second):
		t.Fatal("the source wasn't closed")
	}
	select {
	case <-unlocked:
		t.Fatal("unlocked while the source was still closing")
	case <-time.After(100 * time.Millisecond):
	}

	release()
	select {
	case <-unlocked:
	case <-time.After(5 * time.Second):
		t.Fatal("not unlocked once the source was closed")
	}
}

// TestStreamOnDisk_otherFile verifies that the stream of a completed download
// that's on disk counts only for the file that it was written to.
func TestStreamOnDisk_otherFile(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	fs := newInternalFiles(t)
	src := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL)}
	readAllNewReader(t, ctx, fs, src)

	dlDir, dlFile, err := fs.downloadPaths(src)
	require.NoError(t, err)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	stream := fs.streams[dlDir]
	require.NotNil(t, stream)
	require.True(t, streamOnDisk(stream, dlFile))
	require.False(t, streamOnDisk(stream, dlFile+".other"))
}
