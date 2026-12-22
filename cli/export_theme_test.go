package cli

import (
	"context"
	"io"

	"github.com/neilotoole/sq/cli/themebrowse"
)

// SetThemeBrowserForTest replaces the theme browser's terminal check and the
// browser itself, for tests in package cli_test. Call restore to undo it.
func SetThemeBrowserForTest(isTerminal func(io.Writer) bool,
	run func(ctx context.Context, in io.Reader, out io.Writer, cfg themebrowse.Config) (string, error),
) (restore func()) {
	oldTerm, oldRun := browseIsTerminal, browseRun
	browseIsTerminal, browseRun = isTerminal, run
	return func() { browseIsTerminal, browseRun = oldTerm, oldRun }
}
