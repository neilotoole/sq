//go:build windows

package oslock

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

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
// If it fails, f still holds the lock exclusive: the error never matches
// ErrLost.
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
// deletion, other opens of the file fail with a sharing violation. An open
// can also fail with ERROR_ACCESS_DENIED during the removal: see
// IsRemovedOpen.
func IsBusyOpen(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// IsRemovedOpen reports whether err, from opening the lock file at path,
// means that the open failed because another process was removing the file.
//
// Once a releasing holder marks the lock file for deletion, and until its
// handle closes, the file is pending deletion, and opens fail with
// STATUS_DELETE_PENDING, which Win32 reports as ERROR_ACCESS_DENIED. That
// window is short, but processes contending for one lock hit it, even on a
// local NTFS volume (#1739).
//
// A real permission error, such as a read-only lock file or a dir the user
// can't create files in, is also ERROR_ACCESS_DENIED, and Lock must report
// it rather than retry until the timeout. So, for ERROR_ACCESS_DENIED,
// IsRemovedOpen repeats the open with NtCreateFile, which reports the
// NTSTATUS. By then the removal has usually finished, and the repeated open
// creates the file, as the open that Lock is about to retry would.
//
// Where deletion isn't immediate, such as on FAT or some SMB shares, another
// program that has the file open, such as a virus scanner, can keep it
// pending deletion for longer. The same goes for the lock file's dir, when
// it's removed, as sq cache clear does, while a program such as Explorer
// has it open: creating a file in it fails as the file does. Lock then
// waits, up to its timeout, rather than failing at once: the condition is
// transient, and the wait is the cost of not mistaking it for a permission
// error.
func IsRemovedOpen(path string, err error) bool {
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false
	}
	return isRemovalStatus(probeOpen(path))
}

// isRemovalStatus reports whether st, the result of probeOpen on a lock file
// whose open failed with ERROR_ACCESS_DENIED, is grounds to retry the open
// after a possible removal: the file is still pending deletion, being
// deleted or deleted, its dir is gone, or the open now succeeds. None of
// these proves a removal, but each is transient or already resolved, so a
// retry is safe. Any other status, such as STATUS_ACCESS_DENIED, means the
// failure was real.
func isRemovalStatus(st error) bool {
	switch {
	case st == nil,
		errors.Is(st, windows.STATUS_DELETE_PENDING),
		errors.Is(st, windows.STATUS_FILE_DELETED),
		errors.Is(st, windows.STATUS_SHARING_VIOLATION),
		errors.Is(st, windows.STATUS_OBJECT_PATH_NOT_FOUND):
		return true
	default:
		return false
	}
}

// probeOpen repeats the open of the lock file at path, as os.OpenFile opens
// it for reading and writing, creating it if needed (O_RDWR|O_CREATE),
// closes it, and returns the NTSTATUS, or nil on success. Like os.OpenFile,
// it opens only a non-directory file, so a dir at path fails with
// STATUS_FILE_IS_A_DIRECTORY. If the file doesn't exist and can be created,
// probeOpen creates it, as the open that Lock is about to retry would.
// Unlike os.OpenFile, it doesn't follow a symlink at path, so a symlink
// that replaced the lock file never has its target created: Lock finds the
// symlink when it starts over.
func probeOpen(path string) error {
	nt, err := ntPath(path)
	if err != nil {
		return err
	}
	name, err := windows.NewNTUnicodeString(nt)
	if err != nil {
		return err
	}
	oa := &windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(*oa))
	var (
		h    windows.Handle
		iosb windows.IO_STATUS_BLOCK
	)
	err = windows.NtCreateFile(&h,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.SYNCHRONIZE,
		oa, &iosb, nil, windows.FILE_ATTRIBUTE_NORMAL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		windows.FILE_OPEN_IF,
		windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_NON_DIRECTORY_FILE|
			windows.FILE_OPEN_REPARSE_POINT,
		0, 0)
	if h != 0 {
		// The open succeeded. A success status other than STATUS_SUCCESS,
		// such as STATUS_OPLOCK_BREAK_IN_PROGRESS, comes back as an error.
		_ = windows.CloseHandle(h)
		return nil
	}
	return err
}

// ntPath returns the NT path of path, which NtCreateFile takes: \??\C:\x
// for C:\x, \??\UNC\server\share\x for \\server\share\x, and \??\C:\x for
// \\.\C:\x. A path in the \\?\ namespace maps to \??\ as is, and a path
// already in \??\ is kept: Win32 passes both through without normalization,
// so normalizing them could name a different file. Any other path is
// normalized as Win32 normalizes it, by filepath.Abs, which also resolves a
// relative path.
func ntPath(path string) (string, error) {
	if rest, ok := strings.CutPrefix(path, `\\?\`); ok {
		return `\??\` + rest, nil
	}
	if strings.HasPrefix(path, `\??\`) {
		return path, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if rest, ok := strings.CutPrefix(abs, `\\.\`); ok {
		return `\??\` + rest, nil
	}
	if rest, ok := strings.CutPrefix(abs, `\\`); ok {
		return `\??\UNC\` + rest, nil
	}
	return `\??\` + abs, nil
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
