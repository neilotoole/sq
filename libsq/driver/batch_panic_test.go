package driver_test

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestRunBatchInsert verifies that RunBatchInsert sends the first error, which
// can be a panic, before it closes errCh. If it closed errCh without the error,
// the writer would commit a partial insert.
func TestRunBatchInsert(t *testing.T) {
	var (
		insertErr  = errors.New("insert failed")
		cleanupErr = errors.New("cleanup failed")
		ok         = func() error { return nil }
		fails      = func(err error) func() error { return func() error { return err } }
		exits      = func() error { runtime.Goexit(); return nil }
		panics     = func(msg string) func() error { return func() error { panic(msg) } }
	)
	testCases := []struct {
		name            string
		insert, cleanup func() error
		wantErr         string
		wantPanic       bool
	}{
		{name: "ok", insert: ok, cleanup: ok},
		{name: "no_cleanup", insert: ok},
		{name: "insert_fails", insert: fails(insertErr), cleanup: fails(cleanupErr), wantErr: "insert failed"},
		{name: "cleanup_fails", insert: ok, cleanup: fails(cleanupErr), wantErr: "cleanup failed"},
		{
			name: "insert_panics", insert: panics("bug"), cleanup: ok,
			wantErr: "batch insert: panic: bug", wantPanic: true,
		},
		{
			name: "no_cleanup_insert_panics", insert: panics("bug"),
			wantErr: "batch insert: panic: bug", wantPanic: true,
		},
		{
			name: "cleanup_panics", insert: ok, cleanup: panics("bug"),
			wantErr: "batch insert: clean up: panic: bug", wantPanic: true,
		},
		{
			// The writer must know about the panic, so it's not just logged.
			name: "insert_fails_cleanup_panics", insert: fails(insertErr), cleanup: panics("bug"),
			wantErr: "insert failed; batch insert: clean up: panic: bug", wantPanic: true,
		},
		{
			name: "both_panic", insert: panics("bug"), cleanup: panics("other"),
			wantErr: "batch insert: panic: bug", wantPanic: true,
		},
		{
			name: "insert_exits", insert: exits, cleanup: ok,
			wantErr: "batch insert: did not finish", wantPanic: true,
		},
		{
			name: "cleanup_exits", insert: ok, cleanup: exits,
			wantErr: "batch insert: did not finish", wantPanic: true,
		},
		{
			name: "insert_fails_cleanup_exits", insert: fails(insertErr), cleanup: exits,
			wantErr: "insert failed; batch insert: did not finish", wantPanic: true,
		},
		{
			name: "insert_exits_cleanup_panics", insert: exits, cleanup: panics("bug"),
			wantErr: "batch insert: did not finish", wantPanic: true,
		},
		{name: "both_exit", insert: exits, cleanup: exits, wantErr: "batch insert: did not finish", wantPanic: true},
		{name: "no_cleanup_insert_exits", insert: exits, wantErr: "batch insert: did not finish", wantPanic: true},
		{
			name: "insert_panics_cleanup_exits", insert: panics("bug"), cleanup: exits,
			wantErr: "batch insert: panic: bug", wantPanic: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			errCh := make(chan error, 1)
			var cleanups, wantCleanups int
			cleanup := tc.cleanup
			if cleanup != nil {
				wantCleanups = 1
				cleanup = func() error { cleanups++; return tc.cleanup() }
			}
			go driver.RunBatchInsert(lg.Discard(), errCh, tc.insert, cleanup)

			var errs []error
			timeout := time.After(10 * time.Second)
			for open := true; open; {
				select {
				case err, isOpen := <-errCh:
					if open = isOpen; open {
						errs = append(errs, err)
					}
				case <-timeout:
					t.Fatal("errCh wasn't closed")
				}
			}
			require.Equal(t, wantCleanups, cleanups, "calls to cleanup")
			if tc.wantErr == "" {
				require.Empty(t, errs)
				return
			}
			require.Len(t, errs, 1)
			require.EqualError(t, errs[0], tc.wantErr)
			require.Equal(t, tc.wantPanic, errz.Has[*errz.PanicError](errs[0]))
		})
	}
}

// TestRunBatchInsert_CleanupBlocks verifies that RunBatchInsert sends a panic in
// insert without waiting for cleanup, which may never return, and that it closes
// errCh only once cleanup has returned.
func TestRunBatchInsert_CleanupBlocks(t *testing.T) {
	const timeout = 10 * time.Second
	started, release := make(chan struct{}), make(chan struct{})
	errCh := make(chan error, 1)
	go driver.RunBatchInsert(lg.Discard(), errCh, func() error { panic("bug") }, func() error {
		close(started)
		<-release
		return nil
	})

	select {
	case err := <-errCh:
		require.EqualError(t, err, "batch insert: panic: bug")
	case <-time.After(timeout):
		t.Fatal("the panic wasn't sent")
	}
	select {
	case <-started:
	case <-time.After(timeout):
		t.Fatal("cleanup wasn't called")
	}
	select {
	case err := <-errCh:
		t.Fatalf("errCh was closed before cleanup returned: %v", err)
	default:
	}

	close(release)
	select {
	case err, open := <-errCh:
		require.False(t, open, "got: %v", err)
	case <-time.After(timeout):
		t.Fatal("errCh wasn't closed")
	}
}
