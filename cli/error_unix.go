//go:build !windows

package cli

import (
	"errors"
	"syscall"
)

// isBrokenPipeErrno returns true if err is the error from writing to a pipe
// whose reader went away.
func isBrokenPipeErrno(err error) bool {
	return errors.Is(err, syscall.EPIPE)
}

// brokenPipeEndsProcess is true because, before sq handled SIGPIPE, a write to
// a closed stdout killed the process, so no later error was ever reported.
const brokenPipeEndsProcess = true
