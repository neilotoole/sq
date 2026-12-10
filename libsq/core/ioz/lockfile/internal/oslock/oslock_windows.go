//go:build windows

package oslock

import (
	"errors"
	"os"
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
// if another file handle holds the lock.
func TryLock(f *os.File) error {
	err := control(f, func(h windows.Handle) error {
		return windows.LockFileEx(h,
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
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

// IsBusyOpen reports whether err, from opening the lock file at path,
// means that another process holds the file in a way that will soon end.
// That is ERROR_SHARING_VIOLATION: Go opens files without
// FILE_SHARE_DELETE, so while a releasing holder removes the lock file,
// which opens it for deletion, other opens of the file fail with a sharing
// violation.
//
// Opening a file that is pending deletion can instead fail with
// ERROR_ACCESS_DENIED (Win32 maps STATUS_DELETE_PENDING to it). That is
// ambiguous: a read-only lock file or a denying ACL fails the same way.
// So, on ERROR_ACCESS_DENIED, probe path with NtCreateFile and classify
// its NTSTATUS: see classifyProbe. A probe result that means a holder
// was mid-removal reports busy, so Lock retries until its timeout;
// anything else keeps the original error, failing fast. See #1739.
func IsBusyOpen(path string, err error) bool {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false
	}
	return probeBusy(path)
}

// classifyProbe maps a probe NtCreateFile result to whether the lock file
// was mid-removal. The logic is a pure helper so it can be reviewed and
// tested without a filesystem race. opened reports a successful probe
// open; status is the NTSTATUS when the probe failed.
//
//   - STATUS_DELETE_PENDING: still being removed by the holder.
//   - STATUS_OBJECT_NAME_NOT_FOUND: removal finished after the failed
//     open; the next attempt recreates the file.
//   - STATUS_SHARING_VIOLATION: another handle has it open.
//   - successful open: the transient contention is already over.
//
// Anything else - in particular STATUS_ACCESS_DENIED, from a read-only
// file, a denying ACL, or a directory at the lock path - is a real error,
// not busy.
func classifyProbe(opened bool, status windows.NTStatus) bool {
	if opened {
		return true
	}
	// Not a switch: NTStatus has thousands of values, and every other
	// one is a real error here.
	return status == windows.STATUS_DELETE_PENDING ||
		status == windows.STATUS_OBJECT_NAME_NOT_FOUND ||
		status == windows.STATUS_SHARING_VIOLATION
}

// probeBusy probes path with NtCreateFile, using the same access,
// sharing and disposition as the real lock-file open in
// lockfile.openLockFile (os.OpenFile with O_RDWR|O_CREATE, which Go opens
// as GENERIC_READ|GENERIC_WRITE, shared read/write, no share-delete).
// It reports whether that probe means the file was mid-removal.
func probeBusy(path string) bool {
	objectName, err := windows.NewNTUnicodeString(`\??\` + path)
	if err != nil {
		return false
	}
	oa := &windows.OBJECT_ATTRIBUTES{
		ObjectName: objectName,
		Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	oa.Length = uint32(unsafe.Sizeof(*oa))

	var h windows.Handle
	err = windows.NtCreateFile(&h,
		windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE,
		oa, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		windows.FILE_OPEN_IF,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		0, 0)
	if err != nil {
		var status windows.NTStatus
		return errors.As(err, &status) && classifyProbe(false, status)
	}
	_ = windows.CloseHandle(h)
	return classifyProbe(true, 0)
}

// Unlock releases the lock on f taken by TryLock.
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
