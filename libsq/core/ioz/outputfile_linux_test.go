package ioz_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestOutputFile_ACL verifies that a replaced file keeps its ACL, and doesn't
// gain one from its dir. If the ACL were lost, its mask would become the
// permissions of the file's group.
func TestOutputFile_ACL(t *testing.T) {
	t.Parallel()
	const access, dirDefault = "system.posix_acl_access", "system.posix_acl_default"

	// The owner and user 12345 can read and write. The group has no access.
	acl := binary.LittleEndian.AppendUint32(nil, 2) // Version
	for _, e := range []struct {
		tag, perm uint16
		id        uint32
	}{
		{0x01, 6, 0xffffffff}, // Owner
		{0x02, 6, 12345},      // Named user
		{0x04, 0, 0xffffffff}, // Group
		{0x10, 6, 0xffffffff}, // Mask
		{0x20, 0, 0xffffffff}, // Other
	} {
		acl = binary.LittleEndian.AppendUint16(acl, e.tag)
		acl = binary.LittleEndian.AppendUint16(acl, e.perm)
		acl = binary.LittleEndian.AppendUint32(acl, e.id)
	}

	getACL := func(fpath string) []byte {
		buf := make([]byte, 1024)
		n, err := unix.Getxattr(fpath, access, buf)
		if err != nil {
			require.ErrorIs(t, err, unix.ENODATA)
			return nil
		}
		return buf[:n]
	}
	replace := func(fpath string) {
		o, err := ioz.NewOutputFile(t.Context(), fpath)
		require.NoError(t, err)
		require.NoError(t, o.Commit(t.Context()))
	}

	dir := tu.TempDir(t)
	withACL, noACL := filepath.Join(dir, "with"), filepath.Join(dir, "without")
	for _, fpath := range []string{withACL, noACL} {
		require.NoError(t, os.WriteFile(fpath, nil, 0o600))
	}
	if err := unix.Setxattr(withACL, access, acl, 0); err != nil {
		require.ErrorIs(t, err, unix.ENOTSUP)
		t.Skip("the filesystem doesn't support ACLs")
	}

	replace(withACL)
	require.Equal(t, acl, getACL(withACL))
	require.Equal(t, os.FileMode(0o660), tu.MustStat(t, withACL).Mode().Perm())

	// New files in the dir now inherit the ACL.
	require.NoError(t, unix.Setxattr(dir, dirDefault, acl, 0))
	require.NoError(t, os.Chmod(noACL, 0o640))
	replace(noACL)
	require.Nil(t, getACL(noACL))
	require.Equal(t, os.FileMode(0o640), tu.MustStat(t, noACL).Mode().Perm())
}
