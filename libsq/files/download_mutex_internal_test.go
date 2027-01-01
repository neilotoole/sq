package files

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/streamcache"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

const downloadLockWait = 2 * time.Second

const downloadCSVBody = "a,b\n1,2\n"

// newDownloadCSVServer serves downloadCSVBody as CSV and counts GET requests.
func newDownloadCSVServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var gets atomic.Int32
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gets.Add(1)
		}
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(downloadCSVBody))
	}))
	t.Cleanup(srvr.Close)
	return srvr, &gets
}

func downloadLockTestCtx(t *testing.T) context.Context {
	t.Helper()
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	return options.NewContext(ctx, options.Options{OptCacheLockTimeout.Key(): downloadLockWait.String()})
}

func holdDownloadLock(t *testing.T, fs *Files, src *source.Source) (release func()) {
	t.Helper()
	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	return lockfiletest.Hold(t, filepath.Join(filepath.Dir(dlDir), cacheLockName))
}

func readAllNewReader(t *testing.T, ctx context.Context, fs *Files, src *source.Source) {
	t.Helper()
	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
}

// waitForDownloadLockWait installs a one-shot downloadLockHook that closes
// waiting when a caller is about to wait for a download lock. The hook also
// checks that fs.mu is free at that point.
func waitForDownloadLockWait(t *testing.T, fs *Files) <-chan struct{} {
	t.Helper()
	waiting := make(chan struct{})
	var once sync.Once
	downloadLockHook = func() {
		once.Do(func() {
			if !fs.mu.TryLock() {
				// Not a fatal failure: that can end the test with fs.mu
				// held, and the cleanup that closes fs then hangs.
				t.Error("waiting for the download lock while holding fs.mu")
			} else {
				fs.mu.Unlock()
			}
			close(waiting)
		})
	}
	t.Cleanup(func() { downloadLockHook = nil })
	return waiting
}

// waitUntilDownloadLockHook fails if waiting is not closed before the waiter
// returns or the lock timeout elapses.
func waitUntilDownloadLockHook(t *testing.T, waiting <-chan struct{}, waitErr <-chan error) {
	t.Helper()
	select {
	case <-waiting:
	case err := <-waitErr:
		t.Fatalf("download lock wait ended before the hook ran: %v", err)
	case <-time.After(downloadLockWait + time.Second):
		t.Fatal("timed out waiting for the download lock hook")
	}
}

// requireFinishesBeforeWaitEnds fails if other does not return before waitErr
// receives the result of the download-lock wait.
func requireFinishesBeforeWaitEnds(t *testing.T, waitErr <-chan error, other func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- other() }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case err := <-waitErr:
		t.Fatalf("other work waited until the download lock wait ended: %v", err)
	case <-time.After(downloadLockWait + time.Second):
		t.Fatal("other work did not finish")
	}
}

// recvErr waits for errCh, and fails the test if the wait exceeds the lock
// timeout plus a short margin.
func recvErr(t *testing.T, errCh <-chan error) error {
	t.Helper()
	select {
	case err := <-errCh:
		return err
	case <-time.After(downloadLockWait + time.Second):
		t.Fatal("timed out waiting for the operation to finish")
		return nil
	}
}

func downloadLockPath(t *testing.T, fs *Files, src *source.Source) string {
	t.Helper()
	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	return filepath.Join(filepath.Dir(dlDir), cacheLockName)
}

// requireDownloadLockReleased checks, through an independent OS handle, that
// src's download lock is free. The unlock that follows a completed download
// runs in another goroutine, so the check waits. Close may already have swept
// the lock file.
func requireDownloadLockReleased(t *testing.T, fs *Files, src *source.Source) {
	t.Helper()
	path := downloadLockPath(t, fs, src)
	require.Eventually(t, func() bool {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return true
		}
		return !lockfiletest.Held(t, path)
	}, 5*time.Second, 10*time.Millisecond, "the download lock is released")
}

// TestFiles_downloadLockWait_doesNotStallNewReader verifies that waiting for
// one remote source's download lock does not hold up NewReader of another
// source in the same process (#1813).
func TestFiles_downloadLockWait_doesNotStallNewReader(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	srcX := &source.Source{Handle: "@x", Location: location.Parse(drivertype.CSV, srvr.URL+"/x.csv")}
	srcY := &source.Source{Handle: "@y", Location: location.Parse(drivertype.CSV, srvr.URL+"/y.csv")}

	fs := newInternalFiles(t)
	readAllNewReader(t, ctx, fs, srcY)
	holdDownloadLock(t, fs, srcX)
	waiting := waitForDownloadLockWait(t, fs)

	errX := make(chan error, 1)
	go func() {
		r, err := fs.NewReader(ctx, srcX, false)
		if r != nil {
			_ = r.Close()
		}
		errX <- err
	}()
	waitUntilDownloadLockHook(t, waiting, errX)

	requireFinishesBeforeWaitEnds(t, errX, func() error {
		r, err := fs.NewReader(ctx, srcY, false)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, r)
		if closeErr := r.Close(); err == nil {
			err = closeErr
		}
		return err
	})

	err := recvErr(t, errX)
	require.Error(t, err)
	require.Contains(t, err.Error(), "@x: download: acquire cache lock")
}

// TestFiles_downloadLockWait_doesNotStallCachedBackingSourceFor verifies that
// waiting for one remote source's download lock in CachedBackingSourceFor
// does not hold up NewReader of another source (#1813).
func TestFiles_downloadLockWait_doesNotStallCachedBackingSourceFor(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	srcX := &source.Source{Handle: "@x", Location: location.Parse(drivertype.CSV, srvr.URL+"/x.csv")}
	srcY := &source.Source{Handle: "@y", Location: location.Parse(drivertype.CSV, srvr.URL+"/y.csv")}

	fs := newInternalFiles(t)
	readAllNewReader(t, ctx, fs, srcY)
	holdDownloadLock(t, fs, srcX)
	waiting := waitForDownloadLockWait(t, fs)

	errX := make(chan error, 1)
	go func() {
		_, _, err := fs.CachedBackingSourceFor(ctx, srcX)
		errX <- err
	}()
	waitUntilDownloadLockHook(t, waiting, errX)

	requireFinishesBeforeWaitEnds(t, errX, func() error {
		r, err := fs.NewReader(ctx, srcY, false)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, r)
		if closeErr := r.Close(); err == nil {
			err = closeErr
		}
		return err
	})

	err := recvErr(t, errX)
	require.Error(t, err)
	require.Contains(t, err.Error(), "@x: download: acquire cache lock")
}

// TestFiles_downloadLockWait_doesNotStallDetectType verifies that waiting for
// a remote source's download lock in DetectType does not hold up NewReader of
// another source. The URL has no file extension, so DetectType falls through
// to the byte detectors and starts a download (#1813).
func TestFiles_downloadLockWait_doesNotStallDetectType(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	locX := srvr.URL + "/x"
	srcY := &source.Source{Handle: "@y", Location: location.Parse(drivertype.CSV, srvr.URL+"/y.csv")}
	srcDetect := &source.Source{Handle: "@x", Location: location.Parse(drivertype.None, locX)}

	fs := newInternalFiles(t)
	fs.AddDriverDetectors(func(ctx context.Context, open NewReaderFunc) (drivertype.Type, float32, error) {
		r, err := open(ctx)
		if err != nil {
			return drivertype.None, 0, err
		}
		data, err := errz.Return(io.ReadAll(r))
		if closeErr := errz.Err(r.Close()); err == nil {
			err = closeErr
		}
		if err != nil || string(data) != downloadCSVBody {
			return drivertype.None, 0, err
		}
		return drivertype.CSV, 1, nil
	})

	readAllNewReader(t, ctx, fs, srcY)
	holdDownloadLock(t, fs, srcDetect)
	waiting := waitForDownloadLockWait(t, fs)

	errX := make(chan error, 1)
	go func() {
		_, err := fs.DetectType(ctx, "@x", locX)
		errX <- err
	}()
	waitUntilDownloadLockHook(t, waiting, errX)

	requireFinishesBeforeWaitEnds(t, errX, func() error {
		r, err := fs.NewReader(ctx, srcY, false)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, r)
		if closeErr := r.Close(); err == nil {
			err = closeErr
		}
		return err
	})

	err := recvErr(t, errX)
	require.Error(t, err)
	require.Contains(t, err.Error(), "@x: download: acquire cache lock")
}

// TestFiles_downloadLockWait_sameSource starts two readers of the same remote
// source after both have missed the download record, and checks that they
// share one download.
func TestFiles_downloadLockWait_sameSource(t *testing.T) {
	srvr, gets := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	src := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+"/data.csv")}
	fs := newInternalFiles(t)

	const n = 2
	var arrived atomic.Int32
	gate := make(chan struct{})
	downloadLockHook = func() {
		if arrived.Add(1) == n {
			close(gate)
		}
		select {
		case <-gate:
		case <-time.After(downloadLockWait):
			t.Error("timed out waiting for both readers to reach the download lock")
		}
	}
	t.Cleanup(func() { downloadLockHook = nil })

	errCh := make(chan error, n)
	for range n {
		go func() {
			r, err := fs.NewReader(ctx, src, false)
			if err != nil {
				errCh <- err
				return
			}
			got, err := io.ReadAll(r)
			if closeErr := r.Close(); err == nil {
				err = closeErr
			}
			if err == nil && string(got) != downloadCSVBody {
				err = errz.Errorf("got %q", got)
			}
			errCh <- err
		}()
	}

	for range n {
		require.NoError(t, recvErr(t, errCh))
	}
	require.Equal(t, int32(1), gets.Load(), "the two readers share one download")

	dlDir, _, err := fs.downloadPaths(src)
	require.NoError(t, err)
	fs.mu.Lock()
	_, hasStream := fs.streams[dlDir]
	fs.mu.Unlock()
	require.True(t, hasStream)
	requireDownloadLockReleased(t, fs, src)
}

// TestFiles_downloadLockWait_closeDuringWait verifies that Close can proceed
// while NewReader is waiting for a download lock, and that the waiter does
// not return a reader.
func TestFiles_downloadLockWait_closeDuringWait(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	srcX := &source.Source{Handle: "@x", Location: location.Parse(drivertype.CSV, srvr.URL+"/x.csv")}
	fs := newInternalFiles(t)
	release := holdDownloadLock(t, fs, srcX)
	waiting := waitForDownloadLockWait(t, fs)

	errX := make(chan error, 1)
	var reader io.ReadCloser
	go func() {
		r, err := fs.NewReader(ctx, srcX, false)
		reader = r
		errX <- err
	}()
	waitUntilDownloadLockHook(t, waiting, errX)

	closed := make(chan error, 1)
	go func() { closed <- fs.Close() }()

	select {
	case err := <-closed:
		require.NoError(t, err)
	case err := <-errX:
		t.Fatalf("Close waited until the download lock wait ended: %v", err)
	case <-time.After(downloadLockWait + time.Second):
		t.Fatal("Close did not return")
	}

	// Let the waiter acquire the lock, so it observes that Files is closed
	// instead of failing only because the lock stayed busy.
	release()

	err := recvErr(t, errX)
	require.ErrorContains(t, err, "files closed")
	require.Nil(t, reader)
	requireDownloadLockReleased(t, fs, srcX)
}

// TestFiles_downloadLockWait_closeDuringWait_recordPresent covers Close while
// a waiter is blocked on the download lock after another caller has already
// registered the stream. The waiter must observe that Files is closed, rather
// than returning the recorded stream.
func TestFiles_downloadLockWait_closeDuringWait_recordPresent(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	srcX := &source.Source{Handle: "@x", Location: location.Parse(drivertype.CSV, srvr.URL+"/x.csv")}
	fs := newInternalFiles(t)
	release := holdDownloadLock(t, fs, srcX)
	waiting := waitForDownloadLockWait(t, fs)

	errX := make(chan error, 1)
	var reader io.ReadCloser
	go func() {
		r, err := fs.NewReader(ctx, srcX, false)
		reader = r
		errX <- err
	}()
	waitUntilDownloadLockHook(t, waiting, errX)

	stream := streamcache.New(strings.NewReader("a,b\n1,2\n"))
	dlDir, _, err := fs.downloadPaths(srcX)
	require.NoError(t, err)
	fs.mu.Lock()
	fs.streams[dlDir] = stream
	fs.mu.Unlock()

	closed := make(chan error, 1)
	go func() { closed <- fs.Close() }()

	select {
	case err := <-closed:
		require.NoError(t, err)
	case err := <-errX:
		t.Fatalf("Close waited until the download lock wait ended: %v", err)
	case <-time.After(downloadLockWait + time.Second):
		t.Fatal("Close did not return")
	}

	release()

	err = recvErr(t, errX)
	require.ErrorContains(t, err, "files closed")
	require.Nil(t, reader)
	requireDownloadLockReleased(t, fs, srcX)
}

// TestFiles_downloadLockWait_timeoutLeavesMutexFree verifies that a download
// lock timeout leaves fs.mu free for later work.
func TestFiles_downloadLockWait_timeoutLeavesMutexFree(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	srcX := &source.Source{Handle: "@x", Location: location.Parse(drivertype.CSV, srvr.URL+"/x.csv")}
	srcY := &source.Source{Handle: "@y", Location: location.Parse(drivertype.CSV, srvr.URL+"/y.csv")}
	fs := newInternalFiles(t)
	holdDownloadLock(t, fs, srcX)

	_, err := fs.NewReader(ctx, srcX, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "@x: download: acquire cache lock")

	readAllNewReader(t, ctx, fs, srcY)
}

// TestFiles_downloadLockWait_cancelLeavesMutexFree verifies that canceling
// the wait for a download lock leaves fs.mu free for later work.
func TestFiles_downloadLockWait_cancelLeavesMutexFree(t *testing.T) {
	srvr, _ := newDownloadCSVServer(t)
	ctx := downloadLockTestCtx(t)
	srcX := &source.Source{Handle: "@x", Location: location.Parse(drivertype.CSV, srvr.URL+"/x.csv")}
	srcY := &source.Source{Handle: "@y", Location: location.Parse(drivertype.CSV, srvr.URL+"/y.csv")}
	fs := newInternalFiles(t)
	holdDownloadLock(t, fs, srcX)
	waiting := waitForDownloadLockWait(t, fs)

	waitCtx, cancel := context.WithCancel(ctx)
	errX := make(chan error, 1)
	go func() {
		r, err := fs.NewReader(waitCtx, srcX, false)
		if r != nil {
			_ = r.Close()
		}
		errX <- err
	}()
	waitUntilDownloadLockHook(t, waiting, errX)
	cancel()

	err := recvErr(t, errX)
	require.Error(t, err)

	readAllNewReader(t, ctx, fs, srcY)
}

// TestFiles_downloadLockWait_retiredDuringWait verifies that a reader that
// waits for the download lock, while another reader downloads the source, and
// seals and ends its stream, retires that stream, and then checks the download
// on disk with the server.
func TestFiles_downloadLockWait_retiredDuringWait(t *testing.T) {
	const body1, body2 = "a,b\n1,2\n", "a,b\n3,4\n5,6\n"
	var gets atomic.Int32
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Cache-Control", "no-cache")
		if gets.Add(1) == 1 {
			_, _ = w.Write([]byte(body1))
			return
		}
		_, _ = w.Write([]byte(body2))
	}))
	t.Cleanup(srvr.Close)

	ctx := downloadLockTestCtx(t)
	src := &source.Source{Handle: "@x", Location: location.Parse(drivertype.CSV, srvr.URL+"/x.csv")}
	fs := newInternalFiles(t)

	read := func() (string, error) {
		r, err := fs.NewReader(ctx, src, true)
		if err != nil {
			return "", err
		}
		got, err := io.ReadAll(r)
		if closeErr := r.Close(); err == nil {
			err = closeErr
		}
		return string(got), err
	}

	// The hook runs as the outer read goes to wait for the lock, with fs.mu
	// free. The inner read calls it too.
	var inner bool
	downloadLockHook = func() {
		if inner {
			return
		}
		inner = true
		got, err := read()
		require.NoError(t, err)
		require.Equal(t, body1, got)
	}
	t.Cleanup(func() { downloadLockHook = nil })

	got, err := read()
	require.NoError(t, err)
	require.Equal(t, body2, got)
	require.Equal(t, int32(2), gets.Load())
}
