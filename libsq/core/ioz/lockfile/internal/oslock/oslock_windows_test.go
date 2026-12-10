//go:build windows

package oslock_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/testh/tu"
)

// TestIsUnsupported verifies the Windows errors that mean the filesystem
// doesn't support byte-range locking. Some network redirectors, such as
// the one for \\wsl$ shares, report ERROR_INVALID_FUNCTION.
func TestIsUnsupported(t *testing.T) {
	require.True(t, oslock.IsUnsupported(windows.ERROR_NOT_SUPPORTED))
	require.True(t, oslock.IsUnsupported(windows.ERROR_INVALID_FUNCTION))
	require.False(t, oslock.IsUnsupported(windows.ERROR_ACCESS_DENIED))
}

// openLockFile opens path as lockfile opens a lock file.
func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

// TestIsBusyOpen_deletePending verifies that an open that fails because the
// lock file is pending deletion, as it is while a releasing holder removes
// it, is busy (#1739).
func TestIsBusyOpen_deletePending(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	// Mark the file for deletion through a handle that stays open: until
	// it closes, the file is pending deletion.
	p, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	h, err := windows.CreateFile(p, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = windows.CloseHandle(h) })
	deleteFile := byte(1)
	require.NoError(t, windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &deleteFile, 1))

	f, err := openLockFile(path)
	if err == nil {
		_ = f.Close()
	}
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	require.True(t, oslock.IsBusyOpen(path, err))
}

// TestIsBusyOpen_removed verifies that an ERROR_ACCESS_DENIED for a lock file
// that is gone by the time IsBusyOpen looks is busy: the removal finished.
// IsBusyOpen repeats the open, which creates the file, as the retried open
// would.
func TestIsBusyOpen_removed(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.True(t, oslock.IsBusyOpen(path, windows.ERROR_ACCESS_DENIED))
	require.FileExists(t, path)
}

// TestIsBusyOpen_denyCreate verifies that a missing lock file in a dir the
// user can't create files in is a real error, not busy, so Lock reports it
// at once rather than waiting out its timeout.
func TestIsBusyOpen_denyCreate(t *testing.T) {
	dir := tu.TempDir(t)
	path := filepath.Join(dir, "pid.lock")
	lockfiletest.DenyCreate(t, dir)

	f, err := openLockFile(path)
	if err == nil {
		_ = f.Close()
	}
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	require.False(t, oslock.IsBusyOpen(path, err))
	require.NoFileExists(t, path)
}

// TestIsBusyOpen_readOnly verifies that a lock file that can't be opened for
// writing is a real error, not busy, so Lock reports it at once.
func TestIsBusyOpen_readOnly(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.NoError(t, os.WriteFile(path, nil, 0o400))
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

	f, err := openLockFile(path)
	if err == nil {
		_ = f.Close()
	}
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	require.False(t, oslock.IsBusyOpen(path, err))
}

// TestIsBusyOpen_dir verifies that a dir at the lock path is a real error,
// not busy.
func TestIsBusyOpen_dir(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.NoError(t, os.Mkdir(path, 0o700))

	f, err := openLockFile(path)
	if err == nil {
		_ = f.Close()
	}
	// Go reports opening a dir for writing as EISDIR, not
	// ERROR_ACCESS_DENIED, so this needs no probe.
	require.ErrorIs(t, err, syscall.EISDIR)
	require.False(t, oslock.IsBusyOpen(path, err))
	// The probe itself must not mistake the dir for a file: an
	// ERROR_ACCESS_DENIED for this path is real.
	require.False(t, oslock.IsBusyOpen(path, windows.ERROR_ACCESS_DENIED))
}

// TestIsBusyOpen_errors verifies how IsBusyOpen treats errors that need no
// probe.
func TestIsBusyOpen_errors(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.True(t, oslock.IsBusyOpen(path, windows.ERROR_SHARING_VIOLATION))
	require.False(t, oslock.IsBusyOpen(path, windows.ERROR_FILE_NOT_FOUND))
	require.False(t, oslock.IsBusyOpen(path, windows.ERROR_INVALID_FUNCTION))
}
