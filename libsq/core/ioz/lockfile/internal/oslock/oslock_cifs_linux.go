//go:build linux

package oslock

import (
	"os"

	"golang.org/x/sys/unix"
)

// Filesystem types of Linux CIFS (SMB) mounts, as reported by statfs.
const (
	cifsMagic = 0xFF534D42
	smb2Magic = 0xFE534D42
)

// isCIFS reports whether f is on a Linux CIFS (SMB) mount.
func isCIFS(f *os.File) bool {
	var st unix.Statfs_t
	err := control(f, func(fd int) error { return unix.Fstatfs(fd, &st) })
	if err != nil {
		return false
	}
	typ := uint32(st.Type) //nolint:gosec // Filesystem magic numbers fit in 32 bits.
	return typ == cifsMagic || typ == smb2Magic
}
