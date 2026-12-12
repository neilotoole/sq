//go:build windows

package lockfiletest_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/testh/tu"
)

// TestHold_lockFileBeingRemoved verifies that Hold waits out the removal of
// the lock file by a holder that just released the lock. While that holder
// has the file open for deletion, an open of it fails with
// ERROR_SHARING_VIOLATION. Once the file is marked for deletion, and until
// the holder's handle closes, an open fails with ERROR_ACCESS_DENIED. Here a
// handle that shares nothing stands in for the first of those, as in
// TestLockfile_Lock_sharingViolation.
//
// The removal is over when a timer fires, but the test doesn't depend on
// when that is: however late, Hold then succeeds, short of its own timeout,
// which is a hundred times longer.
func TestHold_lockFileBeingRemoved(t *testing.T) {
	testCases := []struct {
		name string

		// pending is whether the file is marked for deletion.
		pending bool

		// wantOpenErr is the error from an open of the file while the
		// removal is in progress.
		wantOpenErr error
	}{
		{name: "open_unshared", wantOpenErr: windows.ERROR_SHARING_VIOLATION},
		{name: "pending_deletion", pending: true, wantOpenErr: windows.ERROR_ACCESS_DENIED},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tu.TempDir(t), "pid.lock")
			require.NoError(t, os.WriteFile(path, nil, 0o600))

			p, err := windows.UTF16PtrFromString(path)
			require.NoError(t, err)
			access, share := uint32(windows.GENERIC_READ|windows.GENERIC_WRITE), uint32(0)
			if tc.pending {
				access = windows.DELETE
				share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
			}
			h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			require.NoError(t, err)
			closeHandle := sync.OnceFunc(func() { _ = windows.CloseHandle(h) })
			t.Cleanup(closeHandle)
			if tc.pending {
				// Until the handle closes, the file is pending deletion.
				deleteFile := byte(1)
				require.NoError(t, windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &deleteFile, 1))
			}

			// A single open of the file, which is all that Hold once made,
			// fails for as long as the handle is open.
			f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
			if err == nil {
				_ = f.Close()
			}
			require.ErrorIs(t, err, tc.wantOpenErr)

			timer := time.AfterFunc(50*time.Millisecond, closeHandle)
			t.Cleanup(func() { timer.Stop() })

			release := lockfiletest.Hold(t, path)
			require.True(t, lockfiletest.Held(t, path))
			release()
			require.False(t, lockfiletest.Held(t, path))
		})
	}
}
