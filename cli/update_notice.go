package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/versioncheck"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// noticeIsTerminal is a seam for testing.
var noticeIsTerminal = termz.IsTerminal

// noticeIsGroupLeader is a seam for testing.
var noticeIsGroupLeader = versioncheck.IsProcessGroupLeader

// startUpdateSession starts the background version check for cmd, and
// returns nil if the command, the user or the build doesn't allow it. All
// of those are decided here, before any request starts.
func startUpdateSession(
	ctx context.Context, ru *run.Run, cmd *cobra.Command, o options.Options, completing bool,
) *versioncheck.Session {
	if ru.UpdateChecker == nil || !OptVersionNotify.Get(o) {
		return nil
	}

	inv := versioncheck.Invocation{
		Getenv:     os.Getenv,
		Command:    cmd.CommandPath(),
		Completing: completing,
		Version:    cmd.Flags().Changed(flag.Version),
		Help:       isCommandGroup(cmd),
		// Some commands, such as "sq db dump catalog", write the --output file
		// themselves, so ru.Stdout is still the terminal.
		StdoutTerminal: noticeIsTerminal(ru.Stdout) && !cmdFlagChanged(cmd, flag.FileOutput),
		StderrTerminal: noticeIsTerminal(ru.Stderr),
		GroupLeader:    noticeIsGroupLeader(),
	}
	allowed, reason := versioncheck.InvocationAllows(inv)
	if allowed && versioncheck.IsDevVersion(buildinfo.Version) {
		allowed, reason = false, reasonDevBuild
	}
	if !allowed {
		lg.FromContext(ctx).Debug("Version check skipped", "reason", reason)
		return nil
	}

	return ru.UpdateChecker.Start(ctx, buildinfo.Version)
}

// printUpdateNotice finishes the command's version check, and tells the user
// on stderr if a new release is available. Call it only after the command
// has succeeded and the run is closed, so that the notice can't land above
// an error or among progress bars.
func printUpdateNotice(ctx context.Context, ru *run.Run) {
	if ru == nil || ru.UpdateSession == nil {
		return
	}

	latest := ru.UpdateSession.Finish(ctx, versioncheck.ExitGrace)
	if latest == "" || ru.ErrOut == nil || ru.Writers == nil || ru.Writers.PrErr == nil {
		return
	}

	w, pr := ru.ErrOut, ru.Writers.PrErr
	fmt.Fprintln(w)
	pr.Muted.Fprint(w, "sq ")
	pr.UpdateAvailable.Fprint(w, latest)
	pr.Muted.Fprintf(w, " is available (you have %s).", buildinfo.Version)
	if hint := versioncheck.UpgradeHint(versionChannel()); hint != "" {
		pr.Muted.Fprint(w, " To upgrade: "+hint)
	}
	fmt.Fprintln(w)
	pr.Muted.Fprintln(w, "Check the CHANGELOG first: https://sq.io/changelog. To turn off these notices: "+
		"sq config set "+OptVersionNotify.Key()+" false")
}
