//go:build windows

package lockfile_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
)

// TestLockfile_Lock_sharingViolation covers a contender opening the lock
// file while another process has it open without sharing, as DeleteFile
// does when the holder removes the file on release. The open fails with
// ERROR_SHARING_VIOLATION, which Lock must treat as busy and retry.
func TestLockfile_Lock_sharingViolation(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())

	p, err := windows.UTF16PtrFromString(fp)
	require.NoError(t, err)
	// Create the file if needed, and open it with no sharing.
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	closed := false
	closeHandle := func() {
		if !closed {
			closed = true
			_ = windows.CloseHandle(h)
		}
	}
	t.Cleanup(closeHandle)

	// The first open fails against the unshared handle. The handle is then
	// closed, so Lock's retry succeeds.
	var opens int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		opens++
		f, err := lockfile.DefaultOpen(path)
		if opens == 1 {
			require.ErrorIs(t, err, windows.ERROR_SHARING_VIOLATION)
			closeHandle()
		}
		return f, err
	}))

	require.NoError(t, lf.Lock(context.Background(), 10*time.Second))
	require.Equal(t, 2, opens, "the first open must have failed and been retried")
	require.NoError(t, lf.Unlock())
}
