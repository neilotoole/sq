//go:build unix && !aix

package oslock

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestIsBusyLock verifies which flock errors mean "another handle holds the
// lock". A Linux CIFS (SMB) mount reports a conflicting lock as EACCES;
// local filesystems never return EACCES from flock, as permissions are
// checked at open.
func TestIsBusyLock(t *testing.T) {
	require.True(t, isBusyLock(unix.EWOULDBLOCK))
	require.True(t, isBusyLock(unix.EAGAIN))
	require.True(t, isBusyLock(unix.EACCES))
	require.False(t, isBusyLock(unix.EBADF))
	require.False(t, isBusyLock(unix.ENOLCK))
}
