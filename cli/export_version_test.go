package cli

import (
	"io"

	"github.com/neilotoole/sq/cli/updatecheck"
)

// SetVersionIsTerminalForTest replaces the terminal check that "sq version"
// uses to decide whether to look up the latest release, for tests in package
// cli_test. Call restore to undo it.
func SetVersionIsTerminalForTest(isTerminal func(io.Writer) bool) (restore func()) {
	old := versionIsTerminal
	versionIsTerminal = isTerminal
	return func() { versionIsTerminal = old }
}

// SetVersionChannelForTest replaces the install channel that "sq version"
// detects, for tests in package cli_test. Call restore to undo it.
func SetVersionChannelForTest(ch updatecheck.Channel) (restore func()) {
	old := versionChannel
	versionChannel = func() updatecheck.Channel { return ch }
	return func() { versionChannel = old }
}
