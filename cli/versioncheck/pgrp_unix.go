//go:build !windows

package versioncheck

import (
	"os"

	"golang.org/x/sys/unix"
)

// IsProcessGroupLeader reports whether sq is the leader of its process group.
// An interactive shell puts each command that the user types in a new group.
// The first command of a pipeline leads its group. A shell that runs a script
// keeps the script's commands in its own group.
func IsProcessGroupLeader() bool {
	return unix.Getpgrp() == os.Getpid()
}
