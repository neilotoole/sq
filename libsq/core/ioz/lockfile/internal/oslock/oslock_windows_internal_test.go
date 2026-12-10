//go:build windows

package oslock

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// TestNTPath verifies the NT paths that the probe opens. A \\?\ or \??\ path
// is passed through as is, as Win32 does; any other path is normalized
// first.
func TestNTPath(t *testing.T) {
	testCases := []struct {
		path string
		want string
	}{
		{path: `C:\a\..\b\pid.lock`, want: `\??\C:\b\pid.lock`},
		{path: `\\.\C:\a\..\b\pid.lock`, want: `\??\C:\b\pid.lock`},
		{path: `\\?\C:\a\..\b\pid.lock`, want: `\??\C:\a\..\b\pid.lock`},
		{path: `\??\C:\a\..\b\pid.lock`, want: `\??\C:\a\..\b\pid.lock`},
		{path: `\\server\share\a\..\pid.lock`, want: `\??\UNC\server\share\pid.lock`},
	}
	for _, tc := range testCases {
		t.Run(tc.path, func(t *testing.T) {
			got, err := ntPath(tc.path)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestIsRemovalStatus verifies which probe results show that an open failed
// because the lock file was being removed.
func TestIsRemovalStatus(t *testing.T) {
	require.True(t, isRemovalStatus(nil))
	require.True(t, isRemovalStatus(windows.STATUS_DELETE_PENDING))
	require.True(t, isRemovalStatus(windows.STATUS_FILE_DELETED))
	require.True(t, isRemovalStatus(windows.STATUS_SHARING_VIOLATION))
	require.True(t, isRemovalStatus(windows.STATUS_OBJECT_PATH_NOT_FOUND))
	require.False(t, isRemovalStatus(windows.STATUS_ACCESS_DENIED))
	require.False(t, isRemovalStatus(windows.STATUS_FILE_IS_A_DIRECTORY))
	require.False(t, isRemovalStatus(windows.STATUS_OBJECT_NAME_INVALID))
}
