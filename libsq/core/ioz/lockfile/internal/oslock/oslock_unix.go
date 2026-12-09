//go:build unix && !aix

package oslock

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// RemoveWhileHeld is true if a lock file can be removed while its handle is
// open. On Unix it can, and the holder removes the file before releasing the
// lock, so no other process can lock the file between release and removal.
const RemoveWhileHeld = true

// TryLock takes an exclusive lock on f without blocking. It returns ErrBusy
// if another file handle holds the lock.
func TryLock(f *os.File) error {
	err := control(f, func(fd int) error {
		return unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	})
	if isBusyLock(err) {
		return errz.Err(ErrBusy)
	}
	return errz.Err(err)
}

// isBusyLock reports whether err, from flock, means that another file
// handle holds the lock. That's EWOULDBLOCK, or EACCES on a Linux CIFS (SMB)
// mount, which reports a conflicting lock that way. flock never returns
// EACCES for any other reason: permissions are checked when the file is
// opened.
func isBusyLock(err error) bool {
	return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EACCES)
}

// IsUnsupported reports whether err, from TryLock, means that the
// filesystem doesn't support file locking. ENOLCK is what flock reports on
// an NFS mount without lock support; the stdlib's errors.ErrUnsupported
// covers ENOSYS, ENOTSUP and EOPNOTSUPP.
func IsUnsupported(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, unix.ENOLCK)
}

// IsStale reports whether err means that an open lock file on NFS was
// removed by another host (ESTALE).
func IsStale(err error) bool {
	return errors.Is(err, unix.ESTALE)
}

// IsBusyOpen reports whether err, from opening a lock file, means that
// another process holds the file in a way that will soon end. On Unix, no
// open error means that.
func IsBusyOpen(error) bool {
	return false
}

// Unlock releases the lock on f taken by TryLock.
func Unlock(f *os.File) error {
	return errz.Err(control(f, func(fd int) error {
		return unix.Flock(fd, unix.LOCK_UN)
	}))
}

func control(f *os.File, fn func(fd int) error) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}

	var opErr error
	if err = rc.Control(func(fd uintptr) { opErr = fn(int(fd)) }); err != nil {
		return err
	}
	return opErr
}
