//go:build darwin || linux

package tu

import (
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// OpenPTY opens a pseudo-terminal. What's written to ptmx is typed at tty. Both
// are closed when the test ends.
func OpenPTY(t testing.TB) (ptmx, tty *os.File) {
	t.Helper()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ptmx.Close() })
	name, err := ptyName(ptmx)
	require.NoError(t, err)
	tty, err = os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tty.Close() })
	return ptmx, tty
}
