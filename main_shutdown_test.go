//go:build !windows

package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// TestShutdown verifies how long an interrupted sq waits for its command, and what it
// prints.
func TestShutdown(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		hold string

		// again is when to interrupt sq again, if not zero.
		again      time.Duration
		wantStderr string
		wantMin    time.Duration
		wantMax    time.Duration
	}{
		{
			name: "hold", hold: "3s",
			wantStderr: msgStubHold + "\nsq: canceled\n",
			wantMin:    3 * time.Second, wantMax: 10 * time.Second,
		},
		{
			name: "no_hold", hold: "-20s",
			wantStderr: "sq: hard shutdown (timeout)\n",
			wantMin:    2 * time.Second, wantMax: 10 * time.Second,
		},
		{
			name: "second_interrupt", hold: "20s", again: 1500 * time.Millisecond,
			wantStderr: msgStubHold + "\nsq: hard shutdown\n",
			wantMin:    1500 * time.Millisecond, wantMax: 10 * time.Second,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := newSQCmd(t, tu.TempDir(t), "")
			cmd.Env = append(cmd.Env, envarStubHold+"="+tc.hold)
			stderr := &strings.Builder{}
			cmd.Stderr = stderr
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			line, err := bufio.NewReader(stdout).ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "ready\n", line)

			start := time.Now()
			require.NoError(t, cmd.Process.Signal(os.Interrupt))
			if tc.again > 0 {
				time.Sleep(tc.again)
				require.NoError(t, cmd.Process.Signal(os.Interrupt))
			}
			err = cmd.Wait()
			took := time.Since(start)
			exitErr, ok := errors.AsType[*exec.ExitError](err)
			require.True(t, ok, "want *exec.ExitError, got: %v", err)
			require.Equal(t, 1, exitErr.ExitCode())
			require.Equal(t, tc.wantStderr, stderr.String())
			require.GreaterOrEqual(t, took, tc.wantMin)
			require.Less(t, took, tc.wantMax)
		})
	}
}
