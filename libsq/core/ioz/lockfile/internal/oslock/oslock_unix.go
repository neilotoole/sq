//go:build !windows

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
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errz.Err(ErrBusy)
	}
	return errz.Err(err)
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
