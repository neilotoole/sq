package driver_test

import (
	"errors"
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
		block      = make(chan struct{})
		ok         = func() error { return nil }
		fails      = func(err error) func() error { return func() error { return err } }
		panics     = func(msg string) func() error { return func() error { panic(msg) } }
	)
	t.Cleanup(func() { close(block) })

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
			name: "cleanup_blocks", insert: panics("bug"), cleanup: func() error { <-block; return nil },
			wantErr: "batch insert: panic: bug", wantPanic: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			errCh := make(chan error, 1)
			go driver.RunBatchInsert(lg.Discard(), errCh, tc.insert, tc.cleanup)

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
