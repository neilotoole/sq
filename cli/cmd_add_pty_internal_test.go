//go:build darwin || linux

package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/term"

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
			restoreTerminal(t.Context(), fd, want)
			require.NoError(t, <-changed)

			got, err := term.GetState(fd)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}
