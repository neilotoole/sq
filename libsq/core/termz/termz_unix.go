//go:build !windows

package termz

import (
	"os"

	"golang.org/x/term"
)

func isColorTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}
