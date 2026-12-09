//go:build windows

package oslock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// RemoveWhileHeld is true if a lock file can be removed while its handle is
// open. On Windows it can't: Go opens files without FILE_SHARE_DELETE, so a
// file can't be removed while any handle to it is open, including the
// holder's own. The holder closes its handle first, then removes the file if
// no other process has it open.
const RemoveWhileHeld = false

// TryLock takes an exclusive lock on f without blocking. It returns ErrBusy
// if another file handle holds the lock.
func TryLock(f *os.File) error {
	err := control(f, func(h windows.Handle) error {
		return windows.LockFileEx(h,
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, 1, 0, &windows.Overlapped{})
	})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errz.Err(ErrBusy)
	}
	return errz.Err(err)
}

// Unlock releases the lock on f taken by TryLock.
func Unlock(f *os.File) error {
	return errz.Err(control(f, func(h windows.Handle) error {
		return windows.UnlockFileEx(h, 0, 1, 0, &windows.Overlapped{})
	}))
}

func control(f *os.File, fn func(h windows.Handle) error) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}

	var opErr error
	if err = rc.Control(func(fd uintptr) { opErr = fn(windows.Handle(fd)) }); err != nil {
		return err
	}
	return opErr
}
