//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/testh/tu"
)

// TestRestoreTerminal verifies that the terminal is restored even if the
// abandoned term.ReadPassword changes it only after the cancellation.
func TestRestoreTerminal(t *testing.T) {
	for _, delay := range []time.Duration{0, 20 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			_, tty := tu.OpenPTY(t)
			fd := int(tty.Fd())
			want, err := term.GetState(fd)
			require.NoError(t, err)

			changed := make(chan error, 1)
			change := func() {
				_, rawErr := term.MakeRaw(fd)
				changed <- rawErr
			}
			if delay == 0 {
				change()
			} else {
				time.AfterFunc(delay, change)
			}
			// The wait ends when echo goes off. The limit is generous
			// because a loaded machine can delay the change.
			restoreTerminal(t.Context(), fd, want, time.Minute)
			require.NoError(t, <-changed)

			got, err := term.GetState(fd)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

// TestRestoreTerminal_OtherChange verifies that restoreTerminal keeps waiting
// for echo to go off if something else about the terminal changes first. On
// macOS, Ctrl-C itself makes such a change: it clears the PENDIN flag.
func TestRestoreTerminal_OtherChange(t *testing.T) {
	_, tty := tu.OpenPTY(t)
	fd := int(tty.Fd())
	want, err := term.GetState(fd)
	require.NoError(t, err)

	require.NoError(t, tu.UpdateTermios(tty, func(tio *unix.Termios) { tio.Iflag ^= unix.IXON }))
	changed := make(chan error, 1)
	time.AfterFunc(20*time.Millisecond, func() {
		changed <- tu.UpdateTermios(tty, func(tio *unix.Termios) { tio.Lflag &^= unix.ECHO })
	})
	restoreTerminal(t.Context(), fd, want, time.Minute)
	require.NoError(t, <-changed)

	got, err := term.GetState(fd)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// TestRestoreTerminal_NoChange verifies that restoreTerminal gives up if echo
// doesn't go off.
func TestRestoreTerminal_NoChange(t *testing.T) {
	_, tty := tu.OpenPTY(t)
	fd := int(tty.Fd())
	want, err := term.GetState(fd)
	require.NoError(t, err)
	restoreTerminal(t.Context(), fd, want, 10*time.Millisecond)
	got, err := term.GetState(fd)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// TestReadPassword_AlreadyCanceled verifies that there's no password prompt if
// the command is already canceled.
func TestReadPassword_AlreadyCanceled(t *testing.T) {
	_, tty := tu.OpenPTY(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var errOut bytes.Buffer
	ru := &run.Run{Stdin: tty, ErrOut: &errOut, Writers: &output.Writers{PrErr: output.NewPrinting()}}
	passwd, err := readPassword(ctx, ru)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, passwd)
	require.Empty(t, errOut.String())
}
