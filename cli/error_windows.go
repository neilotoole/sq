package cli

import (
	"errors"
	"syscall"
)

// errNoData is ERROR_NO_DATA, "The pipe is being closed", which the syscall
// package doesn't define. os/exec treats it as a broken pipe too.
const errNoData = syscall.Errno(232)

// isBrokenPipeErrno returns true if err is the error from writing to a pipe
// whose reader went away. On Windows, that's ERROR_NO_DATA or
// ERROR_BROKEN_PIPE, not EPIPE.
func isBrokenPipeErrno(err error) bool {
	return errors.Is(err, errNoData) || errors.Is(err, syscall.ERROR_BROKEN_PIPE) ||
		errors.Is(err, syscall.EPIPE)
}

// brokenPipeEndsProcess is false because Windows has no SIGPIPE: a write to a
// closed stdout never ended the process, so a later error must still be
// reported.
const brokenPipeEndsProcess = false
