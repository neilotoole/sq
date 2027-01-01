package cli

import (
	"io"

	"github.com/neilotoole/sq/cli/versioncheck"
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
// detects, and whether it's running in a container, for tests in package
// cli_test. Call restore to undo it.
func SetVersionChannelForTest(ch versioncheck.Channel, inContainer bool) (restore func()) {
	old := versionChannel
	versionChannel = func() (versioncheck.Channel, bool) { return ch, inContainer }
	return func() { versionChannel = old }
}

// SetNoticeIsTerminalForTest replaces the terminal check that decides
// whether a command may show an update notice, for tests in package
// cli_test. Call restore to undo it.
func SetNoticeIsTerminalForTest(isTerminal func(io.Writer) bool) (restore func()) {
	old := noticeIsTerminal
	noticeIsTerminal = isTerminal
	return func() { noticeIsTerminal = old }
}
