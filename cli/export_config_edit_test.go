package cli

import "io"

// SetConfigEditIsTerminalForTest replaces the check that sq config edit makes
// of whether stdin is a terminal. Call restore to undo it.
func SetConfigEditIsTerminalForTest(fn func(io.Writer) bool) (restore func()) {
	old := configEditIsTerminal
	configEditIsTerminal = fn
	return func() { configEditIsTerminal = old }
}
