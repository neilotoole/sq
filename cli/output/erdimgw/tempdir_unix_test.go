//go:build !windows

package erdimgw_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/usertemp"
	"github.com/neilotoole/sq/testh/tu"
)

// envTempDirChild, when set, tells TestGraphvizTempDir that it's the child
// process. Its value is the TMPDIR that the parent set.
const envTempDirChild = "SQ_TEST_GRAPHVIZ_TEMP_DIR_CHILD"

// TestGraphvizTempDir verifies that go-graphviz, which sets up its cache of
// compiled code in a package init func, puts that cache in the user's own temp
// dir. By default it uses a fixed path in the system temp dir, which on Linux
// is shared with other users. The test runs itself in a child process, so that
// the init func runs with the TMPDIR that the test chooses.
func TestGraphvizTempDir(t *testing.T) {
	if want := os.Getenv(envTempDirChild); want != "" {
		require.Equal(t, want, os.Getenv("TMPDIR"), "TMPDIR should be restored after init")
		return
	}

	runChild := func(t *testing.T, tmp string) {
		t.Helper()
		exe, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestGraphvizTempDir$")
		cmd.Env = append(os.Environ(), "TMPDIR="+tmp, envTempDirChild+"="+tmp)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	t.Run("private", func(t *testing.T) {
		tmp := tu.TempDir(t)
		runChild(t, tmp)
		require.NoDirExists(t, filepath.Join(tmp, "go-graphviz"))
		t.Setenv("TMPDIR", tmp)
		require.DirExists(t, filepath.Join(usertemp.Dir(), "go-graphviz"))
	})

	// If the user's temp dir can't be used, go-graphviz must go without a
	// cache, rather than use the shared one or panic.
	t.Run("unusable", func(t *testing.T) {
		tmp := tu.TempDir(t)
		t.Setenv("TMPDIR", tmp)
		require.NoError(t, os.WriteFile(usertemp.Dir(), nil, 0o600))
		runChild(t, tmp)
		require.NoDirExists(t, filepath.Join(tmp, "go-graphviz"))
	})
}
