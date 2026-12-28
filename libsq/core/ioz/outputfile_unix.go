//go:build !windows

package ioz

import (
	"os"
	"syscall"
)

// keepOwner sets the owner and group of the file at path to those of fi, to the
// extent that the user is allowed to. It returns true if the group is the same.
func keepOwner(path string, fi os.FileInfo) bool {
	want, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	// Most users can change only the group, and only to one that they're in.
	_ = os.Chown(path, -1, int(want.Gid))
	_ = os.Chown(path, int(want.Uid), -1)

	// Don't go by the error: the group can already be the same.
	if fi, err := os.Stat(path); err == nil {
		if got, ok := fi.Sys().(*syscall.Stat_t); ok {
			return got.Gid == want.Gid
		}
	}
	return false
}
