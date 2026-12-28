//go:build !windows

package ioz

import (
	"os"
	"syscall"
)

// keepOwner sets the owner and group of the file at path to those of fi, to the
// extent that the user is allowed to.
func keepOwner(path string, fi os.FileInfo) {
	if stat, ok := fi.Sys().(*syscall.Stat_t); ok {
		// Most users can change only the group.
		_ = os.Chown(path, -1, int(stat.Gid))
		_ = os.Chown(path, int(stat.Uid), -1)
	}
}
