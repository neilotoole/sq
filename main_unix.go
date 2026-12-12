//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// exitBrokenPipe ends the process the way the Go runtime does when a program
// doesn't handle SIGPIPE: killed by SIGPIPE, which the shell reports as exit
// status 141. That's also what jq and most other tools do. The runtime offers
// no direct way to do this: a SIGPIPE sent with kill is ignored. But once
// SIGPIPE is no longer handled, a write to the broken stdout makes the runtime
// kill the process. The os.Exit is a fallback, in case that write succeeds.
func exitBrokenPipe() {
	signal.Reset(syscall.SIGPIPE)
	_, _ = os.Stdout.Write([]byte{'\n'})
	os.Exit(128 + int(syscall.SIGPIPE)) //nolint:revive // Only called from main's exit path.
}
