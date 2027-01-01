//go:build !windows

package versioncheck_test

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/versioncheck"
)

// TestIsProcessGroupLeader runs itself as a child process, because the group of
// the test process depends on how the tests were started.
func TestIsProcessGroupLeader(t *testing.T) {
	const envar = "SQ_TEST_GROUP_LEADER"
	if os.Getenv(envar) != "" {
		fmt.Fprintf(os.Stdout, "leader=%v\n", versioncheck.IsProcessGroupLeader())
		return
	}

	for _, leader := range []bool{true, false} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestIsProcessGroupLeader$", "-test.v")
		cmd.Env = append(os.Environ(), envar+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: leader}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		require.Contains(t, string(out), fmt.Sprintf("leader=%v\n", leader))
	}
}
