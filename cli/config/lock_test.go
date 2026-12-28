package config_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/testh/tu"
)

func TestWrapLockErr(t *testing.T) {
	dir := tu.TempDir(t)
	lock := lockfile.Lockfile(filepath.Join(dir, "config.pid.lock"))
	newDir := filepath.Join(dir, "new")
	newDirLock := lockfile.Lockfile(filepath.Join(newDir, "config.pid.lock"))

	pathErr := func(cause error) error {
		return errz.Err(&fs.PathError{Op: "open", Path: lock.String(), Err: cause})
	}

	require.NoError(t, config.WrapLockErr(nil, lock))

	for _, cause := range []error{syscall.EACCES, syscall.EROFS} {
		t.Run(cause.Error(), func(t *testing.T) {
			err := config.WrapLockErr(pathErr(cause), lock)
			require.EqualError(t, err, "can't save config: directory isn't writable: "+dir)
			require.ErrorIs(t, err, cause)

			err = config.WrapLockErr(pathErr(cause), newDirLock)
			require.EqualError(t, err, "can't save config: can't create directory: "+newDir)
			require.ErrorIs(t, err, cause)
		})
	}

	t.Run("other_error", func(t *testing.T) {
		err := config.WrapLockErr(errz.New("locked by other process"), lock)
		require.EqualError(t, err, "acquire config lock: locked by other process")
	})

	t.Run("lock_file_not_writable", func(t *testing.T) {
		// The problem is the lock file, and not its directory: name the file.
		require.NoError(t, os.WriteFile(lock.String(), nil, 0o400))
		err := config.WrapLockErr(pathErr(syscall.EACCES), lock)
		require.ErrorContains(t, err, "acquire config lock: open "+lock.String())
	})
}
