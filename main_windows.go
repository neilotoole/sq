package main

import "os"

// exitBrokenPipe ends the process after the reader of stdout went away.
// Windows has no SIGPIPE, and before sq detected a closed stdout, it exited 0
// without a message in that case, so it still does.
func exitBrokenPipe() {
	os.Exit(0) //nolint:revive // Only called from main's exit path.
}
