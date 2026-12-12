//go:build !(unix && !aix) && !windows

package oslock

import (
	"errors"
	"os"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// RemoveWhileHeld is true if a lock file can be removed while its handle is
// open. File locking isn't supported on this platform, so the value doesn't
// matter.
const RemoveWhileHeld = true

// TryLock returns errors.ErrUnsupported: this platform has no file locking
// that the package supports.
func TryLock(*os.File) error {
	return errz.Err(errors.ErrUnsupported)
}

// TryRLock returns errors.ErrUnsupported: this platform has no file locking
// that the package supports.
func TryRLock(*os.File) error {
	return errz.Err(errors.ErrUnsupported)
}

// Downgrade returns errors.ErrUnsupported.
func Downgrade(*os.File) error {
	return errz.Err(errors.ErrUnsupported)
}

// IsUnsupported reports whether err, from TryLock, means that file locking
// isn't supported.
func IsUnsupported(err error) bool {
	return errors.Is(err, errors.ErrUnsupported)
}

// IsStale reports whether err means that an open lock file on a network
// filesystem was removed by another host. It's always false on this
// platform.
func IsStale(error) bool {
	return false
}

// NoFollow is the open flag that makes opening a symlink fail, rather than
// open the file it points to. It's zero on this platform, where it
// has no effect.
const NoFollow = 0

// IsSymlinkOpen reports whether err, from opening with NoFollow, means the
// path is a symlink. It's always false on this platform.
func IsSymlinkOpen(error) bool {
	return false
}

// IsBusyOpen reports whether err, from opening a lock file, means that
// another process holds the file in a way that will soon end. It's always
// false on this platform.
func IsBusyOpen(error) bool {
	return false
}

// IsRemovedOpen reports whether err, from opening the lock file at path,
// means that the open failed because another process was removing the file.
// It's always false on this platform.
func IsRemovedOpen(string, error) bool {
	return false
}

// Unlock returns errors.ErrUnsupported.
func Unlock(*os.File) error {
	return errz.Err(errors.ErrUnsupported)
}
