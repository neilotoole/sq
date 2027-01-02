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
// detects, for tests in package cli_test. Call restore to undo it.
func SetVersionChannelForTest(ch versioncheck.Channel) (restore func()) {
	old := versionChannel
	versionChannel = func() versioncheck.Channel { return ch }
	return func() { versionChannel = old }
}

// SetNoticeIsTerminalForTest replaces the terminal check that decides
// whether a command may show a version notice, for tests in package
// cli_test. Call restore to undo it.
func SetNoticeIsTerminalForTest(isTerminal func(io.Writer) bool) (restore func()) {
	old := noticeIsTerminal
	noticeIsTerminal = isTerminal
	return func() { noticeIsTerminal = old }
}

// SetNoticeGroupLeaderForTest replaces the check that sq leads its process
// group, for tests in package cli_test. Call restore to undo it.
func SetNoticeGroupLeaderForTest(leader bool) (restore func()) {
	old := noticeIsGroupLeader
	noticeIsGroupLeader = func() bool { return leader }
	return func() { noticeIsGroupLeader = old }
}
