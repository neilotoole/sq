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

// SetInstallChannelForTest replaces the install channel that sq detects,
// for tests in package cli_test. Call restore to undo it.
func SetInstallChannelForTest(ch updatecheck.Channel) (restore func()) {
	old := installChannel
	installChannel = func() updatecheck.Channel { return ch }
	return func() { installChannel = old }
}

// SetNoticeIsTerminalForTest replaces the terminal check that decides
// whether a command may show an update notice, for tests in package
// cli_test. Call restore to undo it.
func SetNoticeIsTerminalForTest(isTerminal func(io.Writer) bool) (restore func()) {
	old := noticeIsTerminal
	noticeIsTerminal = isTerminal
	return func() { noticeIsTerminal = old }
}
