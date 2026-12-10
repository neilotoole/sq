//go:build windows

package oslock

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNTPath verifies the NT paths that the probe opens. A \\?\ path is
// passed through as is, as Win32 does; any other path is normalized first.
func TestNTPath(t *testing.T) {
	testCases := []struct {
		path string
		want string
	}{
		{path: `C:\a\..\b\pid.lock`, want: `\??\C:\b\pid.lock`},
		{path: `\\.\C:\a\..\b\pid.lock`, want: `\??\C:\b\pid.lock`},
		{path: `\\?\C:\a\..\b\pid.lock`, want: `\??\C:\a\..\b\pid.lock`},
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
