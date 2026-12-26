//go:build darwin || linux

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/term"

	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestInterruptPasswordPrompt verifies that an interrupt at the password
// prompt restores the terminal, where echo is off during the prompt (gh2321).
func TestInterruptPasswordPrompt(t *testing.T) {
	t.Parallel()

	_, tty := tu.OpenPTY(t)
	getState := func() *term.State {
		state, stateErr := term.GetState(int(tty.Fd()))
		require.NoError(t, stateErr)
		return state
	}
	echoEnabled := func() bool {
		echo, echoErr := termz.EchoEnabled(int(tty.Fd()))
		require.NoError(t, echoErr)
		return echo
	}
	want := getState()
	require.True(t, echoEnabled())

	tmpDir := tu.TempDir(t)
	cmd := newSQCmd(t, tmpDir, "", "add", "postgres://alice@localhost/db", "--skip-verify", "-p")
	cmd.Stdin = tty
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	require.NoError(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.After(2 * time.Minute)
	for echoEnabled() {
		select {
		case err := <-done:
			t.Fatalf("sq exited before it turned off echo: %v, stderr: %s", err, stderr.String())
		case <-deadline:
			t.Fatal("sq did not turn off echo")
		case <-time.After(10 * time.Millisecond):
		}
	}
	require.NoError(t, cmd.Process.Signal(os.Interrupt))

	err := <-done
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok, "want *exec.ExitError, got: %v", err)
	require.Equal(t, 1, exitErr.ExitCode(), "stderr: %s", stderr.String())
	require.Equal(t, "Password: [ENTER] \nsq: canceled\n", stderr.String())
	require.Equal(t, want, getState())
	require.Empty(t, sqTempDirs(t, tmpDir))
}
