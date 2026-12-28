//go:build !windows

package ioz_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestOutputFile_GroupNotKept verifies that nobody gains access to a replaced
// file if it can't keep its group. The test needs a file with a group that the
// user isn't in. On macOS, a file gets the group of its dir, which is wheel for
// /tmp. On Linux, that's so only if /tmp has the setgid bit, so this normally skips.
func TestOutputFile_GroupNotKept(t *testing.T) {
	t.Parallel()
	gid := func(fpath string) uint32 {
		return tu.MustStat(t, fpath).Sys().(*syscall.Stat_t).Gid //nolint:forcetypeassert
	}

	fpath := filepath.Join(tu.TempDir(t), "out")

	for _, tc := range []struct{ before, after os.FileMode }{
		{0o640, 0o600},
		{0o660, 0o600},
		{0o604, 0o600},
		{0o644, 0o644},
		{0o664, 0o644},
		{0o600, 0o600},
	} {
		f, err := os.CreateTemp("/tmp", "sq-test-")
		require.NoError(t, err)
		require.NoError(t, f.Close())
		t.Cleanup(func() { _ = os.Remove(f.Name()) })
		require.NoError(t, os.Chmod(f.Name(), tc.before))
		oldGID := gid(f.Name())
		if err = os.Rename(f.Name(), fpath); err != nil {
			t.Skipf("can't move the file: %v", err)
		}

		o, err := ioz.NewOutputFile(t.Context(), fpath)
		require.NoError(t, err)
		require.NoError(t, o.Commit(t.Context()))
		if gid(fpath) == oldGID {
			t.Skip("the user can set the file's group")
		}
		require.Equal(t, tc.after, tu.MustStat(t, fpath).Mode().Perm(), "before: %o", tc.before)
	}
}
