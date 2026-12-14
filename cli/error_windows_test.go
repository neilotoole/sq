package cli_test

import (
	"io/fs"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
)

// TestIsStdoutBrokenPipe_windows verifies that the errors Windows returns for
// a write to a pipe whose reader went away are matched.
func TestIsStdoutBrokenPipe_windows(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ERROR_BROKEN_PIPE, syscall.Errno(232)} {
		err := &fs.PathError{Op: "write", Path: os.Stdout.Name(), Err: errno}
		require.True(t, cli.IsStdoutBrokenPipe(err), "errno %d", errno)
	}
}
