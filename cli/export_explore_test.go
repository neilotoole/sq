package cli

import (
	"context"
	"io"

	"github.com/neilotoole/sq/cli/explore"
	"github.com/neilotoole/sq/cli/run"
)

// SetExploreForTest replaces the explore browser's terminal check and the
// browser itself, for tests in package cli_test. Call restore to undo it.
func SetExploreForTest(isTerminal func(io.Writer) bool,
	runFn func(ctx context.Context, ru *run.Run, cfg explore.Config, in io.Reader, out io.Writer) error,
) (restore func()) {
	oldTerm, oldRun := exploreIsTerminal, exploreRun
	exploreIsTerminal, exploreRun = isTerminal, runFn
	return func() { exploreIsTerminal, exploreRun = oldTerm, oldRun }
}
