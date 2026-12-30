package config

import (
	"errors"

	"golang.org/x/sys/windows"
)

// isReadOnlyFS returns true if err is from a write to a read-only volume.
// Windows returns ERROR_WRITE_PROTECT, which doesn't match syscall.EROFS or
// fs.ErrPermission.
func isReadOnlyFS(err error) bool {
	return errors.Is(err, windows.ERROR_WRITE_PROTECT)
}
