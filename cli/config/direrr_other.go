//go:build !windows

package config

import (
	"errors"
	"syscall"
)

// isReadOnlyFS returns true if err is from a write to a read-only file system.
func isReadOnlyFS(err error) bool {
	return errors.Is(err, syscall.EROFS)
}
