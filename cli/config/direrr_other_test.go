//go:build !windows

package config_test

import "syscall"

// errReadOnlyFS is the error from a write to a read-only file system.
const errReadOnlyFS = syscall.EROFS
