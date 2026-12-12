//go:build windows

package lockfiletest

import (
	"errors"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// fileAddFile is the FILE_ADD_FILE access right: creating a file in a dir.
const fileAddFile = 0x2

// DenyCreate denies the current user the right to create files in dir, by
// adding a deny entry to its DACL, until test cleanup restores the DACL.
// A deny entry applies even to an administrator, as on CI runners.
func DenyCreate(tb testing.TB, dir string) {
	tb.Helper()

	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(tb, err)
	orig, _, err := sd.DACL()
	require.NoError(tb, err)

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(tb, err)
	// The trustee holds the SID's address, which TrusteeValueFromSID
	// requires to be pinned while it's in use.
	var pinner runtime.Pinner
	pinner.Pin(user.User.Sid)
	defer pinner.Unpin()
	deny := windows.EXPLICIT_ACCESS{
		AccessPermissions: fileAddFile,
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{deny}, orig)
	require.NoError(tb, err)
	require.NoError(tb, windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil))

	tb.Cleanup(func() {
		if errSet := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION, nil, nil, orig, nil); errSet != nil {
			tb.Errorf("restore DACL of %s: %v", dir, errSet)
		}
	})
}

// isRemovingOpen reports whether err, from opening a lock file, can mean that
// a releasing holder is removing the file: an open of a file that is pending
// deletion fails with ERROR_ACCESS_DENIED (see oslock.IsRemovedOpen).
func isRemovingOpen(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
