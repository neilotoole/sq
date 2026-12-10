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

// lockOffset is the start of the one-byte range that TryLock locks. A
// locked range can't be read or written through any other handle, so the
// range lies far beyond the file's content (the holder's PID), which stays
// readable. Locking beyond the end of a file is allowed. SQLite locks bytes
// at the same offset for the same reason.
const lockOffset = 1 << 30

// TryLock takes an exclusive lock on f without blocking. It returns ErrBusy
// if another file handle holds the lock. It also returns ErrBusy if f itself
// holds a shared lock: an exclusive lock can't overlap any other lock.
func TryLock(f *os.File) error {
	return tryLockFileEx(f, windows.LOCKFILE_EXCLUSIVE_LOCK)
}

// TryRLock takes a shared lock on f without blocking. It returns ErrBusy if
// another file handle holds the lock exclusively.
func TryRLock(f *os.File) error {
	return tryLockFileEx(f, 0)
}

// Downgrade converts the exclusive lock held on f to a shared lock,
// atomically. It takes a shared lock on the same range through f, which
// Windows allows to overlap the exclusive lock because both are taken
// through the same handle, and then unlocks the range once, which releases
// the exclusive lock and leaves the shared one.
func Downgrade(f *os.File) error {
	if err := tryLockFileEx(f, 0); err != nil {
		return err
	}
	return Unlock(f)
}

// tryLockFileEx locks the lock range of f without blocking, with flags
// added to LOCKFILE_FAIL_IMMEDIATELY.
func tryLockFileEx(f *os.File, flags uint32) error {
	err := control(f, func(h windows.Handle) error {
		return windows.LockFileEx(h, flags|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, 1, 0, &windows.Overlapped{Offset: lockOffset})
	})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errz.Err(ErrBusy)
	}
	return errz.Err(err)
}

// IsUnsupported reports whether err, from TryLock, means that the
// filesystem doesn't support file locking. Besides the stdlib's
// errors.ErrUnsupported codes, that's ERROR_INVALID_FUNCTION, which some
// network redirectors, such as the one for \\wsl$ shares, return from
// LockFileEx.
func IsUnsupported(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}

// IsStale reports whether err means that an open lock file on a network
// filesystem was removed by another host. It's always false on Windows.
func IsStale(error) bool {
	return false
}

// NoFollow is the open flag that makes opening a symlink fail, rather than
// open the file it points to. It's zero on Windows, where Lock checks for a
// symlink with Lstat instead.
const NoFollow = 0

// IsSymlinkOpen reports whether err, from opening with NoFollow, means the
// path is a symlink. It's always false on this platform.
func IsSymlinkOpen(error) bool {
	return false
}

// IsBusyOpen reports whether err, from opening a lock file, means that
// another process holds the file in a way that will soon end. That is
// ERROR_SHARING_VIOLATION: Go opens files without FILE_SHARE_DELETE, so
// while a releasing holder removes the lock file, which opens it for
// deletion, other opens of the file fail with a sharing violation.
// ERROR_ACCESS_DENIED is not included, although opening a file that is
// pending deletion also fails with it: that happens where deletion isn't
// immediate (FAT, many SMB shares, older Windows) and another program, such
// as a virus scanner, has the file open. It's indistinguishable from a real
// permission error, so Lock fails rather than retrying until the timeout.
func IsBusyOpen(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// Unlock releases the lock on f taken by TryLock, TryRLock or Downgrade.
func Unlock(f *os.File) error {
	return errz.Err(control(f, func(h windows.Handle) error {
		return windows.UnlockFileEx(h, 0, 1, 0, &windows.Overlapped{Offset: lockOffset})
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
