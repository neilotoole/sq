package proj

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestFindProjDir verifies that findProjDir locates the sq project root
// by walking up from a directory inside the repo. The test's own cwd
// (the testh/proj package dir) is inside the repo, so the walk must succeed.
func TestFindProjDir(t *testing.T) {
	cwd, err := os.Getwd()
	require.NoError(t, err)

	got, ok := findProjDir(cwd)
	require.True(t, ok, "should locate sq project root from package cwd")
	require.True(t, isProjDir(got), "returned dir must contain sq's go.mod")
}

// TestFindProjDir_NotFound verifies that findProjDir returns ok=false when
// no ancestor of startDir is the sq project root. A temp dir is (on normal
// systems) outside the repo tree, so the walk reaches the filesystem root
// without a match.
func TestFindProjDir_NotFound(t *testing.T) {
	// tu imports proj, so proj's tests can't use tu.TempDir.
	tmpDir := t.TempDir() //nolint:forbidigo // See above.
	if tmpDir == projDir || strings.HasPrefix(tmpDir, projDir+string(os.PathSeparator)) {
		t.Skip("TMPDIR is inside the sq checkout; test's outside-the-tree assumption is violated")
	}

	got, ok := findProjDir(tmpDir)
	require.False(t, ok, "temp dir outside repo must not resolve to a proj dir")
	require.Empty(t, got)
}

// TestProjDirIgnoresExternalEnv is the regression test for the worktree
// footgun: even when SQ_ROOT is set in the environment, resolution must
// derive from cwd and ignore the external value.
func TestProjDirIgnoresExternalEnv(t *testing.T) {
	// tu imports proj, so proj's tests can't use tu.TempDir.
	bogus := filepath.Join(t.TempDir(), "not-the-real-root") //nolint:forbidigo // See above.
	t.Setenv(EnvRoot, bogus)

	cwd, err := os.Getwd()
	require.NoError(t, err)

	got, ok := findProjDir(cwd)
	require.True(t, ok)
	require.True(t, isProjDir(got), "must derive from cwd, not the bogus SQ_ROOT env")
}

func TestExternalRootWarning(t *testing.T) {
	// External set and differing from derived: warns, naming both paths and
	// telling the developer to unset it.
	msg, warn := externalRootWarning("/some/other/root", "/real/root")
	require.True(t, warn)
	require.Contains(t, msg, "/some/other/root")
	require.Contains(t, msg, "/real/root")
	require.Contains(t, msg, "Unset")

	// External set but matching derived: still warns (proactive nag).
	msg, warn = externalRootWarning("/real/root", "/real/root")
	require.True(t, warn)
	require.Contains(t, msg, "/real/root")

	// Unset: no warning.
	_, warn = externalRootWarning("", "/real/root")
	require.False(t, warn)

	// Whitespace-only: treated as unset, no warning.
	_, warn = externalRootWarning("   ", "/real/root")
	require.False(t, warn)
}
