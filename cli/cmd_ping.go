package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// OptPingCmdTimeout controls timeout for the ping command.
// This timeout applies only to the "sq ping" command: this is a different
// value from driver.OptConnOpenTimeout, which applies to generic ping
// operations.
var OptPingCmdTimeout = options.NewDuration(
	"ping.timeout",
	nil,
	time.Second*10,
	"ping command timeout duration",
	"How long the ping command waits before timeout occurs. Example: 500ms or 2m10s.",
)

func newPingCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "ping [@HANDLE|GROUP]*",
		RunE:              execPing,
		ValidArgsFunction: completeHandleOrGroup,
		Short:             "Ping data sources",
		Long: `Ping data sources (or groups of sources) to check connection health.
If no arguments provided, the active data source is pinged. Otherwise, ping
the specified sources or groups.

The exit code is 1 if ping fails for any of the sources.`,
		Example: `  # Ping active data source.
  $ sq ping

  # Ping @my1 and @pg1.
  $ sq ping @my1 @pg1

  # Ping sources in the root group (i.e. all sources).
  $ sq ping /

  # Ping sources in the "prod" and "staging" groups.
  $ sq ping prod staging

  # Ping @my1 with 2s timeout.
  $ sq ping @my1 --ping.timeout 2s

  # Output in TSV format.
  $ sq ping --tsv @my1`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.CSV, flag.CSVShort, false, flag.CSVUsage)
	cmd.Flags().Bool(flag.TSV, false, flag.TSVUsage)
	addOptionFlag(cmd.Flags(), OptCompact)

	addOptionFlag(cmd.Flags(), OptPingCmdTimeout)
	// cmd.Flags().Duration(flag.PingTimeout, time.Second*10, flag.PingTimeoutUsage)
	return cmd
}

func execPing(cmd *cobra.Command, args []string) error {
	ru := run.FromContext(cmd.Context())
	cfg, coll := ru.Config, ru.Config.Collection
	var srcs []*source.Source

	// args can be:
	// [empty] : ping active source
	// @handle1 @handleN: ping multiple sources
	// @handle1 group1: ping sources, or those in groups.

	args = lo.Uniq(args)
	if len(args) == 0 {
		src := cfg.Collection.Active()
		if src == nil {
			return errz.New(msgNoActiveSrc)
		}
		srcs = []*source.Source{src}
	} else {
		for _, arg := range args {
			switch {
			case source.IsValidHandle(arg):
				src, err := coll.Get(arg)
				if err != nil {
					return err
				}
				srcs = append(srcs, src)
			case source.IsValidGroup(arg):
				groupSrcs, err := coll.SourcesInGroup(arg)
				if err != nil {
					return err
				}

				srcs = append(srcs, groupSrcs...)
			default:
				return errz.Errorf("invalid arg: %s", source.RedactArg(arg))
			}
		}
	}

	srcs = lo.Uniq(srcs)

	cmdOpts, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}
	timeout := OptPingCmdTimeout.Get(cmdOpts)

	lg.From(cmd).Debug("Using ping timeout", lga.Val, fmt.Sprintf("%v", timeout))

	// Note: the writer layer's expand decorator (see expand_writer.go)
	// applies --expand expansion to the displayed locations; the
	// original stored sources feed the drivers untouched. The
	// connection must use the original stored source: pingSource
	// resolves it via ResolveSourceSecrets, and resolving an
	// already-expanded clone a second time would unescape '$$' again,
	// corrupting literal locations (e.g. those escaped by the v0.54.0
	// config upgrade, or a resolved secret value containing '$$').
	err = pingSources(cmd.Context(), ru.DriverRegistry, ru.SecretRegistry, ru.Config.Options, srcs, ru.Writers.Ping,
		timeout)
	if errors.Is(err, context.Canceled) {
		// It's common to cancel "sq ping". We don't want to print the cancel message.
		return errz.ErrNoMsg
	}

	return err
}

// pingSources pings each of the sources in srcs, and prints results
// to w. Arg baseOpts is the base config options, which apply to each source
// under the source's own options. If any error occurs pinging any of srcs,
// that error is printed inline as part of the ping results, and an ErrNoMsg
// is returned.
//
// NOTE: This ping code has an ancient lineage, in that it was
// originally laid down before context.Context was a thing. Thus,
// the entire thing could probably be rewritten for simplicity.
func pingSources(ctx context.Context, dp driver.Provider, reg *secret.Registry, baseOpts options.Options,
	srcs []*source.Source, w output.PingWriter, timeout time.Duration,
) error {
	if err := w.Open(srcs); err != nil {
		return err
	}

	log := lg.FromContext(ctx)
	defer lg.WarnIfFuncError(log, "Close ping writer", w.Close)

	resultCh := make(chan pingResult, len(srcs))

	// pingErrExists is set to true if there was an error for
	// any of the pings. This later determines if an error
	// is returned from this func.
	var pingErrExists bool

	for _, src := range srcs {
		go pingSource(ctx, dp, reg, baseOpts, src, timeout, resultCh)
	}

	// This func doesn't check for context.Canceled itself; instead
	// it checks if any of the goroutines return that value on
	// resultCh.
	for range srcs {
		result := <-resultCh

		switch {
		case errors.Is(result.err, context.Canceled):
			// If any one of the goroutines have received context.Canceled,
			// then we'll bubble that up and ignore the remaining goroutines.
			return context.Canceled

		case result.err != nil:
			// The error can be the driver's own timeout, conn.open-timeout,
			// which can be shorter than the ping timeout.
			pingErrExists = true
		}

		err := w.Result(result.src, result.duration, result.err)
		lg.WarnIfError(log, "Print ping result", err)
	}

	// If there's at least one error, we return the
	// sentinel errNoMsg so that sq can os.Exit(1) without printing
	// an additional error message (as the error message will already have
	// been printed by PingWriter).
	if pingErrExists {
		return errz.ErrNoMsg
	}

	return nil
}

// pingSource pings an individual driver.Source. It always returns a
// result on resultCh, even when ctx is done. src is the original
// stored source, which is what the driver connects with (after
// resolution below), and what pingResult carries to the output
// writers; the writer layer's expand decorator handles the --expand
// display view.
func pingSource(ctx context.Context, dp driver.Provider, reg *secret.Registry, baseOpts options.Options,
	src *source.Source, timeout time.Duration, resultCh chan<- pingResult,
) {
	drvr, err := dp.DriverFor(src.Type())
	if err != nil {
		resultCh <- pingResult{src: src, err: err}
		return
	}

	// Resolve any ${scheme:path} placeholders in src.Location before
	// handing the source to the driver. Grips.doOpen does this for the
	// query path; ping calls drvr.Ping directly, so we must do it here.
	// Keep the resolved clone in a separate variable: pingResult carries
	// the stored src to output writers, which serialize src.Location
	// verbatim. We must not leak the resolved plaintext unless the
	// user opted in via --expand.
	resolved, err := driver.ResolveSourceSecrets(ctx, reg, src)
	if err != nil {
		resultCh <- pingResult{src: src, err: err}
		return
	}
	resolved = driver.SourceWithBaseOptions(resolved, baseOpts)

	start := time.Now()
	if timeout > 0 {
		var cancelFn context.CancelFunc
		ctx, cancelFn = context.WithTimeoutCause(ctx, timeout, errPingTimeout)
		defer cancelFn()
	}

	// newResult returns the result of a ping that ended with err. If the ping
	// timeout ended it, its duration is the timeout. Otherwise, it's the time
	// taken, including when a shorter timeout ended it, such as the driver's
	// conn.open-timeout.
	newResult := func(err error) pingResult {
		result := pingResult{src: src, duration: time.Since(start), err: err}
		if errors.Is(err, context.DeadlineExceeded) && errors.Is(context.Cause(ctx), errPingTimeout) {
			result.duration = timeout
		}
		return result
	}

	// Buffered (size 1) so the goroutine's send always completes even when
	// the select below returns on ctx.Done() first; an unbuffered channel
	// would leak the goroutine (blocked on send) on the timeout/cancel path.
	doneCh := make(chan pingResult, 1)

	go func() {
		// Ping is read-only by definition: connectivity check, no writes.
		// It calls drvr.Ping directly (bypassing Grips), passing the mode
		// as an explicit argument.
		doneCh <- newResult(drvr.Ping(ctx, resolved, driver.ModeReadOnly))
	}()

	select {
	case <-ctx.Done():
		resultCh <- newResult(ctx.Err())
	case result := <-doneCh:
		resultCh <- result
	}
}

// errPingTimeout is the cause of a ping's ctx being done if the ping timeout
// ended it, rather than a deadline of the parent ctx.
var errPingTimeout = errors.New("ping timeout")

type pingResult struct {
	err      error
	src      *source.Source
	duration time.Duration
}
