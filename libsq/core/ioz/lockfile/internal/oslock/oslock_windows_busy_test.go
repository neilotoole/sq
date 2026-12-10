//go:build windows

package oslock_test

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
	"github.com/neilotoole/sq/testh/tu"
)

// openErr opens path the way the lock file is opened, and returns the
// error (nil on success, closing the file).
func openErr(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// TestIsBusyOpen_sharingViolation verifies the pre-existing case: a
// sharing violation means a holder is mid-removal.
func TestIsBusyOpen_sharingViolation(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	require.NoError(t, os.WriteFile(fp, []byte("1234\n"), 0o600))

	// Hold the file open with DELETE access but no read/write share, so
	// the lock-file open fails with a sharing violation.
	h, err := ntOpen(t, fp,
		windows.FILE_GENERIC_READ|windows.DELETE, windows.FILE_SHARE_DELETE)
	require.NoError(t, err)
	defer func() { _ = windows.CloseHandle(h) }()

	require.ErrorIs(t, openErr(fp), windows.ERROR_SHARING_VIOLATION)
	require.True(t, oslock.IsBusyOpen(fp, openErr(fp)))
}

// TestIsBusyOpen_deletePending verifies #1739: opening a delete-pending
// lock file fails with ERROR_ACCESS_DENIED, but IsBusyOpen probes it and
// reports busy, so Lock retries instead of failing at once.
func TestIsBusyOpen_deletePending(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	require.NoError(t, os.WriteFile(fp, []byte("1234\n"), 0o600))

	// Open with DELETE denied to others (no FILE_SHARE_DELETE), then mark
	// the file for deletion: it stays until the handle closes.
	h, err := ntOpen(t, fp,
		windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	require.NoError(t, err)
	defer func() { _ = windows.CloseHandle(h) }()

	var disp uint32 = windows.FILE_DISPOSITION_DELETE
	err = windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{},
		(*byte)(unsafe.Pointer(&disp)), uint32(unsafe.Sizeof(disp)),
		windows.FileDispositionInformation)
	require.NoError(t, err)

	// The lock-file open cannot share the pending deletion.
	opened := openErr(fp)
	require.ErrorIs(t, opened, windows.ERROR_ACCESS_DENIED)
	require.True(t, oslock.IsBusyOpen(fp, opened),
		"delete-pending must report busy")
}

// TestIsBusyOpen_readOnly verifies that a read-only lock file is a real
// error: IsBusyOpen must not report busy for it.
func TestIsBusyOpen_readOnly(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	require.NoError(t, os.WriteFile(fp, []byte("1234\n"), 0o600))
	require.NoError(t, os.Chmod(fp, 0o400))
	t.Cleanup(func() { _ = os.Chmod(fp, 0o600) })

	opened := openErr(fp)
	require.Error(t, opened)
	require.False(t, oslock.IsBusyOpen(fp, opened),
		"read-only lock file must fail fast, not retry as busy")
}

// TestIsBusyOpen_dir verifies that a directory at the lock path is a real
// error, not busy.
func TestIsBusyOpen_dir(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	require.NoError(t, os.Mkdir(fp, 0o755))

	opened := openErr(fp)
	require.Error(t, opened)
	require.False(t, oslock.IsBusyOpen(fp, opened),
		"a directory at the lock path must fail fast, not retry as busy")
}

// TestIsBusyOpen_otherErrors verifies that errors other than sharing and
// access-denied never report busy, and that the probe only runs for
// access-denied.
func TestIsBusyOpen_otherErrors(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	require.NoError(t, os.WriteFile(fp, []byte("1234\n"), 0o600))

	require.False(t, oslock.IsBusyOpen(fp, nil))
	require.False(t, oslock.IsBusyOpen(fp, os.ErrNotExist))
	require.False(t, oslock.IsBusyOpen(fp, windows.ERROR_FILE_NOT_FOUND))
	require.True(t, oslock.IsBusyOpen(fp, windows.ERROR_SHARING_VIOLATION))
	// A bare access-denied on a healthy, openable file probes to a
	// successful open, which reports busy: the denial was transient.
	require.True(t, oslock.IsBusyOpen(fp, windows.ERROR_ACCESS_DENIED),
		"probe of a healthy file opens successfully, so the denial was transient")
}

// ntOpen opens path with NtCreateFile, mirroring the probe's shape.
func ntOpen(t *testing.T, path string, access, share uint32) (windows.Handle, error) {
	t.Helper()

	objectName, err := windows.NewNTUnicodeString(`\??\` + path)
	require.NoError(t, err)
	oa := &windows.OBJECT_ATTRIBUTES{
		ObjectName: objectName,
		Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	oa.Length = uint32(unsafe.Sizeof(*oa))

	var h windows.Handle
	err = windows.NtCreateFile(&h, access, oa, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL, share, windows.FILE_OPEN,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		0, 0)
	return h, err
}
