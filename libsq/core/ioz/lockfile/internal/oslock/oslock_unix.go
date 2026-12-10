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

// NoFollow is the open flag that makes opening a symlink fail, rather than
// open the file it points to.
const NoFollow = unix.O_NOFOLLOW

// IsSymlinkOpen reports whether err, from opening with NoFollow, may mean
// the path is a symlink. Most Unix systems report ELOOP; FreeBSD and
// DragonFly report EMLINK, and NetBSD EFTYPE. ELOOP can also mean a symlink
// loop in a parent dir, so the caller confirms with Lstat.
func IsSymlinkOpen(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) || isNoFollowOS(err)
}

// TryLock takes an exclusive lock on f without blocking. It returns ErrBusy
// if another file handle holds the lock.
//
// If f already holds a shared lock, TryLock converts it, but on failure f may
// hold no lock at all: Linux removes the shared lock before checking for
// conflicts, and doesn't restore it.
func TryLock(f *os.File) error {
	return tryFlock(f, unix.LOCK_EX)
}

// TryRLock takes a shared lock on f without blocking. It returns ErrBusy if
// another file handle holds the lock exclusively.
func TryRLock(f *os.File) error {
	return tryFlock(f, unix.LOCK_SH)
}

// Downgrade converts the exclusive lock held on f to a shared lock. No other
// file handle can hold the lock to conflict with the shared lock, so the
// conversion fails only where flock isn't atomic: older Linux kernels, such
// as 3.10, release the lock part way through, and a non-blocking attempt by
// another file handle can take it in between. Downgrade then tries to take
// the lock exclusive again. If it does, f holds the lock exclusive, as
// before, and the conversion's error is returned. If it doesn't, f holds no
// lock, and the error matches ErrLost.
func Downgrade(f *os.File) error {
	err := tryFlock(f, unix.LOCK_SH)
	if err == nil {
		return nil
	}
	if errEx := tryFlock(f, unix.LOCK_EX); errEx != nil {
		return errz.Wrapf(ErrLost, "downgrade: %v", err)
	}
	return err
}

// tryFlock takes the flock of type how (LOCK_EX or LOCK_SH) on f without
// blocking.
func tryFlock(f *os.File, how int) error {
	err := control(f, func(fd int) error {
		return unix.Flock(fd, how|unix.LOCK_NB)
	})
	if isBusyLock(err, errors.Is(err, unix.EACCES) && isCIFS(f)) {
		return errz.Err(ErrBusy)
	}
	return errz.Err(err)
}

// isBusyLock reports whether err, from flock, means that another file
// handle holds the lock. That's EWOULDBLOCK, or EACCES on a Linux CIFS (SMB)
// mount (onCIFS), which reports a conflicting lock that way. Elsewhere,
// EACCES is a real error, such as an SELinux or AppArmor denial of the lock.
func isBusyLock(err error, onCIFS bool) bool {
	return errors.Is(err, unix.EWOULDBLOCK) || (onCIFS && errors.Is(err, unix.EACCES))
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

// IsRemovedOpen reports whether err, from opening the lock file at path,
// means that the open failed because another process was removing the file.
// On Unix, no open error means that.
func IsRemovedOpen(string, error) bool {
	return false
}

// Unlock releases the lock on f taken by TryLock or TryRLock.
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
