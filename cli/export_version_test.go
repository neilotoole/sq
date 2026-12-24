package cli

import (
	"io"
)

// SetVersionIsTerminalForTest replaces the terminal check that "sq version"
// uses to decide whether to look up the latest release, for tests in package
// cli_test. Call restore to undo it.
func SetVersionIsTerminalForTest(isTerminal func(io.Writer) bool) (restore func()) {
	old := versionIsTerminal
	versionIsTerminal = isTerminal
	return func() { versionIsTerminal = old }
}
