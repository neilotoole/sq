//go:build !windows

package cli_test

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdSQL_Script_CancelOpen verifies that sq can be canceled while it opens a
// named pipe that has no writer.
func TestCmdSQL_Script_CancelOpen(t *testing.T) {
	t.Parallel()
	fpath := filepath.Join(tu.TempDir(t), "x.sql")
	require.NoError(t, syscall.Mkfifo(fpath, 0o600))
	tr := newScriptRun(t)
	ctx, cancel := context.WithTimeout(tr.Context, 200*time.Millisecond)
	defer cancel()
	tr.Context = ctx

	done := make(chan error, 1)
	go func() { done <- tr.Exec("sql", "--script", fpath) }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(20 * time.Second):
		t.Fatal("still opening the pipe")
	}
}
