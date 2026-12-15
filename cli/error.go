package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
)

// PrintError is the centralized function for printing
// and logging errors. This func has a lot of (possibly needless)
// redundancy; ultimately err will print if non-nil (even if
// ctx, or ru, or any of ru's fields are nil).
func PrintError(ctx context.Context, ru *run.Run, err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	log := lg.FromContext(ctx)

	if err == nil {
		log.Warn("PrintError called with nil error")
		return
	}

	if errors.Is(err, errz.ErrNoMsg) {
		// errNoMsg is a sentinel err that sq doesn't want to print
		return
	}

	cmdName := "unknown"
	var cmd *cobra.Command
	if ru != nil && ru.Cmd != nil {
		cmd = ru.Cmd
		cmdName = ru.Cmd.Name()
	}

	logErr := commandErrorForLog(cmd, err)
	if IsStdoutBrokenPipe(err) {
		// The reader of stdout went away, as in "sq ... | head". That's not
		// something to report: the user closed the pipe on purpose.
		log.Info("Stdout closed by reader", lga.Err, logErr)
		return
	}

	attrs := []any{lga.Cmd, cmdName}
	if logErr != nil {
		attrs = append(attrs, lga.Err, logErr, lga.Stack, errz.Stacks(logErr))
	}
	log.Error("EXECUTION FAILED", attrs...)

	humanErr := humanizeError(err)
	if ru != nil {
		if wrtrs := ru.Writers; wrtrs != nil && wrtrs.Error != nil {
			// If we have an errorWriter, we print to it
			// and return.
			wrtrs.Error.Error(err, humanErr)
			return
		}

		// Else we don't have an error writer, so we fall through
	}

	// If we get this far, something went badly wrong in bootstrap
	// (probably the config is corrupt).
	// At this point, we could just print err to os.Stderr and be done.
	// However, our philosophy is to always provide the ability
	// to output errors in json if possible. So, even though cobra
	// may not have initialized and our own config may be borked, we
	// will still try to determine if the user wants the error
	// in json, specified via flags (by directly using the pflag
	// package) or via sq config's default output format.

	opts := options.Options{}
	if ru != nil && ru.Config != nil && ru.Config.Options != nil {
		opts = ru.Config.Options
	} else if ru != nil && ru.OptionsRegistry != nil {
		opts, _ = ru.OptionsRegistry.Process(opts)
	}

	// getPrinting requires a cleanup.Cleanup, so we get or create one.
	var clnup *cleanup.Cleanup
	if ru != nil && ru.Cleanup != nil {
		clnup = ru.Cleanup
	} else {
		clnup = cleanup.New()
	}
	// getOutputConfig works even if cmd is nil
	fm := getFormat(cmd, opts)
	var errOut io.Writer
	var pr *output.Printing
	if ru != nil && ru.Stdout != nil && ru.Stderr != nil {
		outCfg := getOutputConfig(cmd, ru.Files, clnup, fm, opts, ru.Stdout, ru.Stderr)
		if outCfg != nil {
			errOut, pr = outCfg.errOut, outCfg.errOutPr
		}
	}
	if errOut == nil {
		errOut = os.Stderr
	}
	if pr == nil {
		// Deep fallback: getOutputConfig didn't run (e.g. ru or its
		// Stdout/Stderr was nil), so we can't tell whether errOut is a color
		// terminal. NewPrinting enables color by default; disable it here so
		// the fallback never writes ANSI codes to a redirected stderr.
		pr = output.NewPrinting()
		pr.EnableColor(false)
	}

	// Execute the cleanup before we print the error.
	if cleanErr := clnup.Run(); cleanErr != nil {
		log.Error("Cleanup failed", lga.Err, cleanErr)
	}

	if bootstrapIsFormatJSON(ru) {
		// The user wants JSON, either via defaults or flags.
		jw := jsonw.NewErrorWriter(log, errOut, pr)
		jw.Error(err, humanErr)
		return
	}

	var pe *ast.ParseError
	if errors.As(err, &pe) && len(pe.Issues) > 0 {
		if OptErrorFormatTextVerbose.Get(opts) {
			commonw.RenderParseError(errOut, pr, pe)
		} else {
			commonw.RenderParseErrorSummary(errOut, pr, pe)
		}
		return
	}

	// Not JSON and not a renderable parse error: print the human form to
	// errOut, consistent with the JSON and parse-error paths above. pr carries
	// the correct color setting for errOut (getOutputConfig matches errOutPr to
	// the errOut writer; the pr == nil fallback above forces no color), so
	// there's no need for a separate terminal check against os.Stderr.
	pr.Error.Fprintln(errOut, "sq: "+humanErr.Error())
}

// commandErrorForLog omits errors from commands using --arg because even
// the driver's own error text can include rendered SQL or argument values.
func commandErrorForLog(cmd *cobra.Command, err error) error {
	if cmdFlagChanged(cmd, flag.Arg) {
		return nil
	}
	return err
}

// bootstrapIsFormatJSON is a last-gasp attempt to check if the user
// supplied --json=true on the command line, to determine if a
// bootstrap error (hopefully rare) should be output in JSON.
func bootstrapIsFormatJSON(ru *run.Run) bool {
	// If no Run, assume false
	if ru == nil {
		return false
	}

	defaultFormat := format.Text
	if ru.Config != nil {
		defaultFormat = OptFormat.Get(ru.Config.Options)
	}

	// If args were provided, create a new flag set and check
	// for the --json flag.
	if len(ru.Args) > 0 {
		flagSet := pflag.NewFlagSet("bootstrap", pflag.ContinueOnError)

		jsonFlag := flagSet.BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
		err := flagSet.Parse(ru.Args)
		if err != nil {
			return false
		}

		// No --json flag, return true if the config file default is JSON
		if jsonFlag == nil {
			return defaultFormat == format.JSON
		}

		return *jsonFlag
	}

	// No args, return true if the config file default is JSON
	return defaultFormat == format.JSON
}

func panicOn(err error) {
	if err != nil {
		panic(err)
	}
}

// humanizeError wrangles an error to make it more human-friendly before
// printing to stderr. The returned err may be a different error from the
// one passed in. This should be the final step before printing an error;
// the original error should have already been logged.
func humanizeError(err error) error {
	if err == nil {
		return nil
	}

	// writeReport is what a canceled --insert wrote, when its message is
	// kept: see keepCanceledErr.
	var writeReport string

	switch {
	// Friendlier messages for context errors. These take precedence
	// over the HumanReadable check below: cancellation and timeout
	// reflect the user's own action (or their deadline), and a
	// confident domain diagnosis of the interrupted operation would
	// mislead.
	default:
	case errors.Is(err, bufio.ErrTooLong):
		err = errz.Errorf(
			"%s: maybe adjust config '%s'",
			err.Error(),
			scannerz.OptScanBufLimit.Key(),
		)
	case errors.Is(err, context.Canceled) && keepCanceledErr(err):
		// A canceled write that may have changed the destination keeps its
		// message, which says what was written.
		if pwe, ok := errors.AsType[*libsq.PartialWriteError](err); ok {
			writeReport = pwe.Report()
		}
	case errors.Is(err, context.Canceled):
		err = errz.New("canceled")
	case errors.Is(err, context.DeadlineExceeded):
		errMsg := err.Error()
		deadlineMsg := context.DeadlineExceeded.Error()
		if errMsg != deadlineMsg {
			// The error is a wrapped context.DeadlineExceeded, we
			// trim off the ": context deadline exceeded" suffix.
			return errz.New(strings.TrimSuffix(errMsg, ": "+deadlineMsg))
		}
		// For generic context.DeadlineExceeded errors, we
		// just return "timeout".
		err = errz.New("timeout")
	}

	// An error anywhere in the chain that implements errz.HumanReadable
	// supplies its own concise user-facing message, replacing the full
	// rendered chain (which remains in the log and in verbose output). A
	// kept write report stays in front of it: the human message replaced
	// the whole chain, which dropped the counts of rows a canceled --insert
	// wrote (#1858).
	if hr, ok := errors.AsType[errz.HumanReadable](err); ok {
		if writeReport != "" {
			return errz.New(writeReport + ": " + hr.HumanError())
		}
		return errz.New(hr.HumanError())
	}

	return err
}

// keepCanceledErr reports whether humanizeError keeps a canceled err as is,
// rather than printing "canceled": err holds a libsq.PartialWriteError, and
// either that write may have changed the destination, or err also holds an
// error other than a cancellation, such as the source's error.
func keepCanceledErr(err error) bool {
	pwe, ok := errors.AsType[*libsq.PartialWriteError](err)
	if !ok {
		return false
	}
	return pwe.MayHaveChanged() || hasNonCancelErr(err)
}

// hasNonCancelErr reports whether err, or any error that it combines, is
// other than a context cancellation.
func hasNonCancelErr(err error) bool {
	for err != nil {
		if multi, ok := err.(interface{ Unwrap() []error }); ok {
			return slices.ContainsFunc(multi.Unwrap(), hasNonCancelErr)
		}
		if !errors.Is(err, context.Canceled) {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

// IsStdoutBrokenPipe returns true if err is a failed write to stdout because
// the reader of the pipe went away, as in "sq ... | head" once head exits.
// A broken pipe on any other file, or on a network connection, is not
// matched: that's a real error.
func IsStdoutBrokenPipe(err error) bool {
	pathErr, ok := errors.AsType[*fs.PathError](err)
	return ok && pathErr.Op == "write" && pathErr.Path == os.Stdout.Name() &&
		isBrokenPipeErrno(pathErr.Err)
}
