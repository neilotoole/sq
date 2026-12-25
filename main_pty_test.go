//go:build darwin || linux

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/term"

	"github.com/neilotoole/sq/testh/tu"
)

// TestInterruptPasswordPrompt verifies that an interrupt at the password
// prompt restores the terminal, where echo is off during the prompt (gh2321).
func TestInterruptPasswordPrompt(t *testing.T) {
	t.Parallel()

	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	require.NoError(t, err)
	defer ptmx.Close()
	name, err := ptyName(ptmx)
	require.NoError(t, err)
	tty, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	require.NoError(t, err)
	defer tty.Close()
	getState := func() *term.State {
		state, stateErr := term.GetState(int(tty.Fd()))
		require.NoError(t, stateErr)
		return state
	}
	want := getState()

	cmd := newSQCmd(t, tu.TempDir(t), "", "add", "postgres://alice@localhost/db", "--skip-verify", "-p")
	cmd.Stdin = tty
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	require.NoError(t, cmd.Start())

	// The terminal's state changes when sq turns off echo.
	deadline := time.Now().Add(2 * time.Minute)
	for reflect.DeepEqual(want, getState()) {
		require.True(t, time.Now().Before(deadline), "sq did not turn off echo")
		time.Sleep(10 * time.Millisecond)
	}
	require.NoError(t, cmd.Process.Signal(os.Interrupt))

	err = cmd.Wait()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok, "want *exec.ExitError, got: %v", err)
	require.Equal(t, 1, exitErr.ExitCode(), "stderr: %s", stderr.String())
	require.Equal(t, "Password: [ENTER] \nsq: canceled\n", stderr.String())
	require.Equal(t, want, getState())
}
