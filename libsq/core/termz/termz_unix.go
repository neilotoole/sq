//go:build !windows

package termz

import (
	"io"
	"os"

	"golang.org/x/term"
)

func isColorTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// windowsTrueColor is always false on non-Windows platforms.
func windowsTrueColor(io.Writer) bool {
	return false
}
