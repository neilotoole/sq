//go:build windows

package lockfile_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
)

// TestLockfile_Lock_sharingViolation covers a contender opening the lock
// file while the holder removes it on release. DeleteFile opens the file for
// deletion, which conflicts with the contender's open, as Go doesn't share
// delete, so the open fails with ERROR_SHARING_VIOLATION, which Lock must
// treat as busy and retry. Here a handle that shares nothing causes the same
// error.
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
	closeHandle := func() error {
		if closed {
			return nil
		}
		if err := windows.CloseHandle(h); err != nil {
			return err
		}
		closed = true
		return nil
	}
	t.Cleanup(func() { _ = closeHandle() })

	// The first open fails against the unshared handle. The handle is then
	// closed, so Lock's retry succeeds.
	var opens int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		opens++
		f, err := lockfile.DefaultOpen(path)
		if opens == 1 {
			require.ErrorIs(t, err, windows.ERROR_SHARING_VIOLATION)
			require.NoError(t, closeHandle())
		}
		return f, err
	}))

	require.NoError(t, lf.Lock(context.Background(), 10*time.Second))
	// At least two: another program, such as a virus scanner, could briefly
	// hold the file after the handle is closed, costing Lock another retry.
	require.GreaterOrEqual(t, opens, 2, "the first open must have failed and been retried")
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_removalZeroTimeout verifies that Lock with a zero
// timeout, whose open fails while another process removes the lock file,
// starts over and takes the lock, rather than report it as held. The
// failed open's probe creates the lock file, which a Lock that gave up
// would leave behind, unowned (#1739).
func TestLockfile_Lock_removalZeroTimeout(t *testing.T) {
	lf, _ := newLockfile(t)

	var opens int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		opens++
		if opens == 1 {
			// The open fails as it does while the file is pending
			// deletion, and by the time Lock looks, the file is gone.
			require.NoFileExists(t, path)
			return nil, &os.PathError{Op: "open", Path: path, Err: windows.ERROR_ACCESS_DENIED}
		}
		return lockfile.DefaultOpen(path)
	}))

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.Equal(t, 2, opens, "the failed open must be followed by one more")
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_sharingViolationZeroTimeout verifies that Lock with a
// zero timeout reports a sharing violation as the lock being held, after one
// open: unlike an open that fails during a removal, a sharing violation
// isn't retried within an attempt, so that Lock's retry backs off and honors
// its deadline.
func TestLockfile_Lock_sharingViolationZeroTimeout(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(fp), 0o700))

	p, err := windows.UTF16PtrFromString(fp)
	require.NoError(t, err)
	// Create the file, and keep it open with no sharing throughout.
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = windows.CloseHandle(h) })

	var opens int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		opens++
		return lockfile.DefaultOpen(path)
	}))

	err = lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
	require.Equal(t, 1, opens, "a sharing violation must not be retried within the attempt")
}

// TestLockfile_Lock_denyCreate verifies that Lock, when the user can't create
// the lock file in its dir, fails at once with the permission error, rather
// than retrying until its timeout and reporting the lock as held. The probe
// that tells a removal from a permission error must not mistake one for the
// other.
func TestLockfile_Lock_denyCreate(t *testing.T) {
	lf, fp := newLockfile(t)
	lockfiletest.DenyCreate(t, filepath.Dir(fp))

	var opens int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		opens++
		return lockfile.DefaultOpen(path)
	}))

	err := lf.Lock(context.Background(), 10*time.Second)
	require.Error(t, err)
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	require.NotContains(t, err.Error(), "locked by other process")
	require.Equal(t, 1, opens, "the permission error must not be retried")
	require.NoFileExists(t, fp)
}

// TestLockfile_Lock_symlinkAfterRemoval verifies that a symlink that replaces
// the lock file while it's being removed is caught when Lock starts over,
// and its target is never created or written.
func TestLockfile_Lock_symlinkAfterRemoval(t *testing.T) {
	lf, fp := newLockfile(t)
	target := filepath.Join(filepath.Dir(fp), "target")

	var opens int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		opens++
		if opens == 1 {
			// The open fails as it does while the file is pending
			// deletion, and by the time Lock looks, a symlink is there.
			symlinkOrSkip(t, target, path)
			return nil, &os.PathError{Op: "open", Path: path, Err: windows.ERROR_ACCESS_DENIED}
		}
		return lockfile.DefaultOpen(path)
	}))

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "lock file is a symlink")
	require.Equal(t, 1, opens, "the restart must find the symlink before opening")
	require.NoFileExists(t, target)
	fi, err := os.Lstat(fp)
	require.NoError(t, err)
	require.NotZero(t, fi.Mode()&os.ModeSymlink, "the symlink must be left in place")
}
