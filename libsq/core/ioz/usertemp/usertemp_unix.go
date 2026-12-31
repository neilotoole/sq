//go:build !windows

package usertemp

import (
	"os"
	"strconv"
	"syscall"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func dirName() string {
	return "sq-" + strconv.Itoa(os.Geteuid())
}

// secure verifies that dir is a directory, and not a symlink to one, that's
// owned by uid. It removes any permissions that other users have on it.
func secure(dir string, uid int) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return errz.Err(err)
	}
	if !fi.IsDir() {
		return errz.Errorf("temp dir is not a directory: %s", dir)
	}
	stat, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return errz.Errorf("temp dir has no owner information: %s", dir)
	}
	if int(stat.Uid) != uid {
		return errz.Errorf("temp dir is owned by another user (uid %d): %s", stat.Uid, dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return errz.Err(os.Chmod(dir, 0o700)) //nolint:gosec // A dir needs the execute bit.
	}
	return nil
}
