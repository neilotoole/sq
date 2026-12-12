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

// TestIsRemovedOpen_deletePending verifies that an open that fails because
// the lock file is pending deletion, as it is while a releasing holder
// removes it, is a removal (#1739).
func TestIsRemovedOpen_deletePending(t *testing.T) {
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
	require.True(t, oslock.IsRemovedOpen(path, err))
}

// TestIsRemovedOpen_removed verifies that an ERROR_ACCESS_DENIED for a lock
// file that is gone by the time IsRemovedOpen looks is a removal: it
// finished. IsRemovedOpen repeats the open, which creates the file, as the
// retried open would.
func TestIsRemovedOpen_removed(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.True(t, oslock.IsRemovedOpen(path, windows.ERROR_ACCESS_DENIED))
	require.FileExists(t, path)
}

// TestIsRemovedOpen_sharingViolation verifies that an ERROR_ACCESS_DENIED for
// a lock file whose probe fails with STATUS_SHARING_VIOLATION is a removal.
// DeleteFile opens the file for deletion, which conflicts with any open that
// doesn't share delete, as the probe's doesn't. Here a handle that shares
// nothing causes the same status.
func TestIsRemovedOpen_sharingViolation(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	p, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = windows.CloseHandle(h) })

	require.True(t, oslock.IsRemovedOpen(path, windows.ERROR_ACCESS_DENIED))
}

// TestIsRemovedOpen_dirRemoved verifies that an ERROR_ACCESS_DENIED for a
// lock file whose dir is gone by the time IsRemovedOpen looks is a removal:
// the dir was removed along with the file. The probe doesn't create the dir.
func TestIsRemovedOpen_dirRemoved(t *testing.T) {
	dir := filepath.Join(tu.TempDir(t), "gone")
	require.True(t, oslock.IsRemovedOpen(filepath.Join(dir, "pid.lock"), windows.ERROR_ACCESS_DENIED))
	require.NoDirExists(t, dir)
}

// TestIsRemovedOpen_symlink verifies that the probe doesn't follow a symlink
// at the lock path: it never creates the symlink's target. Lock finds the
// symlink when it starts over.
func TestIsRemovedOpen_symlink(t *testing.T) {
	dir := tu.TempDir(t)
	target := filepath.Join(dir, "target")
	path := filepath.Join(dir, "pid.lock")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("can't create a symlink: %v", err)
	}

	require.True(t, oslock.IsRemovedOpen(path, windows.ERROR_ACCESS_DENIED))
	require.NoFileExists(t, target)
}

// TestIsRemovedOpen_denyCreate verifies that a missing lock file in a dir the
// user can't create files in is a real error, not a removal, so Lock reports
// it at once rather than waiting out its timeout.
func TestIsRemovedOpen_denyCreate(t *testing.T) {
	dir := tu.TempDir(t)
	path := filepath.Join(dir, "pid.lock")
	lockfiletest.DenyCreate(t, dir)

	f, err := openLockFile(path)
	if err == nil {
		_ = f.Close()
	}
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	require.False(t, oslock.IsRemovedOpen(path, err))
	require.NoFileExists(t, path)
}

// TestIsRemovedOpen_readOnly verifies that a lock file that can't be opened
// for writing is a real error, not a removal, so Lock reports it at once.
func TestIsRemovedOpen_readOnly(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.NoError(t, os.WriteFile(path, nil, 0o400))
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

	f, err := openLockFile(path)
	if err == nil {
		_ = f.Close()
	}
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	require.False(t, oslock.IsRemovedOpen(path, err))
}

// TestIsRemovedOpen_dir verifies that a dir at the lock path is a real
// error, not a removal.
func TestIsRemovedOpen_dir(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.NoError(t, os.Mkdir(path, 0o700))

	f, err := openLockFile(path)
	if err == nil {
		_ = f.Close()
	}
	// Go reports opening a dir for writing as EISDIR, not
	// ERROR_ACCESS_DENIED, so this needs no probe.
	require.ErrorIs(t, err, syscall.EISDIR)
	require.False(t, oslock.IsRemovedOpen(path, err))
	// The probe itself must not mistake the dir for a file: an
	// ERROR_ACCESS_DENIED for this path is real.
	require.False(t, oslock.IsRemovedOpen(path, windows.ERROR_ACCESS_DENIED))
}

// TestIsBusyOpen verifies which open errors mean that another process holds
// the lock file in a way that will soon end.
func TestIsBusyOpen(t *testing.T) {
	require.True(t, oslock.IsBusyOpen(windows.ERROR_SHARING_VIOLATION))
	require.False(t, oslock.IsBusyOpen(windows.ERROR_ACCESS_DENIED))
	require.False(t, oslock.IsBusyOpen(windows.ERROR_FILE_NOT_FOUND))
}

// TestIsRemovedOpen_errors verifies that IsRemovedOpen probes only for
// ERROR_ACCESS_DENIED: other errors are never a removal.
func TestIsRemovedOpen_errors(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "pid.lock")
	require.False(t, oslock.IsRemovedOpen(path, windows.ERROR_SHARING_VIOLATION))
	require.False(t, oslock.IsRemovedOpen(path, windows.ERROR_FILE_NOT_FOUND))
	require.False(t, oslock.IsRemovedOpen(path, windows.ERROR_INVALID_FUNCTION))
	require.NoFileExists(t, path, "no probe, so no file created")
}
