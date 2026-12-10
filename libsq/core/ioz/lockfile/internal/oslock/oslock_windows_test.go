//go:build windows

package oslock_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
)

// TestIsUnsupported verifies the Windows errors that mean the filesystem
// doesn't support byte-range locking. Some network redirectors, such as
// the one for \\wsl$ shares, report ERROR_INVALID_FUNCTION.
func TestIsUnsupported(t *testing.T) {
	require.True(t, oslock.IsUnsupported(windows.ERROR_NOT_SUPPORTED))
	require.True(t, oslock.IsUnsupported(windows.ERROR_INVALID_FUNCTION))
	require.False(t, oslock.IsUnsupported(windows.ERROR_ACCESS_DENIED))
}
