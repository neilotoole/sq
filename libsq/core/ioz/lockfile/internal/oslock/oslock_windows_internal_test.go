//go:build windows

package oslock

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// TestClassifyProbe verifies which probe NtCreateFile results mean the
// lock file was mid-removal (#1739). Only those report busy; a real
// access denial, such as a read-only file or a directory at the lock
// path, must not be retried.
func TestClassifyProbe(t *testing.T) {
	// Mid-removal results: busy.
	require.True(t, classifyProbe(true, 0), "successful open")
	require.True(t, classifyProbe(true, windows.STATUS_ACCESS_DENIED),
		"successful open wins over the status")
	require.True(t, classifyProbe(false, windows.STATUS_DELETE_PENDING))
	require.True(t, classifyProbe(false, windows.STATUS_OBJECT_NAME_NOT_FOUND))
	require.True(t, classifyProbe(false, windows.STATUS_SHARING_VIOLATION))

	// Real errors: not busy.
	require.False(t, classifyProbe(false, windows.STATUS_ACCESS_DENIED),
		"read-only file or denying ACL")
	require.False(t, classifyProbe(false, windows.STATUS_FILE_IS_A_DIRECTORY),
		"directory at the lock path")
	require.False(t, classifyProbe(false, windows.STATUS_NOT_A_DIRECTORY))
	require.False(t, classifyProbe(false, windows.STATUS_INVALID_PARAMETER))
	require.False(t, classifyProbe(false, windows.STATUS_SUCCESS))
}
