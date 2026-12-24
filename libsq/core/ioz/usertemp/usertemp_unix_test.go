//go:build !windows

package usertemp

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func TestDir(t *testing.T) {
	tmp := tu.TempDir(t)
	t.Setenv("TMPDIR", tmp)
	require.Equal(t, filepath.Join(tmp, "sq-"+strconv.Itoa(os.Geteuid())), Dir())
}

func TestMake(t *testing.T) {
	// The system temp dir doesn't exist yet: Make creates it too.
	t.Setenv("TMPDIR", filepath.Join(tu.TempDir(t), "a", "b"))

	for range 2 { // The second call finds the dir there already.
		dir, err := Make()
		require.NoError(t, err)
		require.Equal(t, Dir(), dir)
		fi, err := os.Lstat(dir)
		require.NoError(t, err)
		require.Equal(t, os.ModeDir|0o700, fi.Mode())
	}
}

func TestMake_TightensPerms(t *testing.T) {
	t.Setenv("TMPDIR", tu.TempDir(t))
	require.NoError(t, os.Mkdir(Dir(), 0o700))
	// Mkdir's mode is subject to the umask, so set the mode separately.
	require.NoError(t, os.Chmod(Dir(), 0o777))

	dir, err := Make()
	require.NoError(t, err)
	fi, err := os.Lstat(dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
}

func TestMake_Symlink(t *testing.T) {
	tmp := tu.TempDir(t)
	t.Setenv("TMPDIR", tmp)
	target := filepath.Join(tmp, "elsewhere")
	require.NoError(t, os.Mkdir(target, 0o700))
	require.NoError(t, os.Symlink(target, Dir()))

	_, err := Make()
	require.ErrorContains(t, err, "is not a directory")
}

func TestMake_File(t *testing.T) {
	t.Setenv("TMPDIR", tu.TempDir(t))
	require.NoError(t, os.WriteFile(Dir(), nil, 0o600))

	_, err := Make()
	require.Error(t, err)
}

// TestSecure_OtherOwner verifies that a dir that belongs to another user is
// rejected. It checks this user's dir against another uid, as only root can
// change a dir's owner.
func TestSecure_OtherOwner(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, secure(dir, os.Geteuid()))
	require.ErrorContains(t, secure(dir, os.Geteuid()+1), "is owned by another user")
}
