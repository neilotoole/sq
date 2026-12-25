package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func TestCheckSkillParent_FileAncestor(t *testing.T) {
	file := filepath.Join(tu.TempDir(t), ".claude")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	dir := filepath.Join(file, "skills")

	// Simulate Windows reporting a missing path instead of ENOTDIR.
	lstat := func(name string) (os.FileInfo, error) {
		if name == dir {
			return nil, fs.ErrNotExist
		}
		return os.Lstat(name)
	}
	require.ErrorContains(t, checkSkillParent(dir, lstat, os.Stat), file+" is not a directory")
}
