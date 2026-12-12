//go:build unix && !aix

package oslock

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestIsBusyLock verifies which flock errors mean "another handle holds the
// lock". A Linux CIFS (SMB) mount reports a conflicting lock as EACCES.
// Elsewhere EACCES is a real error, such as an SELinux or AppArmor denial of
// the lock, and must not be retried as busy.
func TestIsBusyLock(t *testing.T) {
	require.True(t, isBusyLock(unix.EWOULDBLOCK, false))
	require.True(t, isBusyLock(unix.EAGAIN, false))
	require.False(t, isBusyLock(unix.EACCES, false))
	require.True(t, isBusyLock(unix.EACCES, true))
	require.False(t, isBusyLock(unix.EBADF, true))
	require.False(t, isBusyLock(unix.ENOLCK, true))
}
