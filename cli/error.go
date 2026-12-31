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

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/execz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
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

	// Argument validation and bootstrap can fail before writer setup.
	// Honor the same error format as newWriters, independently of stdout.
	opts := options.Options{}
	if ru != nil && ru.Config != nil && ru.Config.Options != nil {
		opts = ru.Config.Options
	} else if ru != nil && ru.OptionsRegistry != nil {
		opts, _ = ru.OptionsRegistry.Process(opts)
	}

	if cmd != nil {
		// Ignore unrelated options, which may themselves have caused the error.
		reg := &options.Registry{}
		reg.Add(OptErrorFormat, OptErrorStack, OptMonochrome, OptVerbose, OptCompact)
		if flags, flagErr := getOptionsFromFlags(cmd.Flags(), reg); flagErr == nil {
			opts = options.Merge(opts, flags)
		}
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
		outCfg := getOutputConfig(cmd, ru.Files, clnup, fm, opts, ru.Theme, ru.Stdout, ru.Stderr,
			ru.SecretRegistry.Scrubber())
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
		if ru != nil {
			pr.Scrubber = ru.SecretRegistry.Scrubber()
		}
	}

	// Execute the cleanup before we print the error.
	if cleanErr := clnup.Run(); cleanErr != nil {
		log.Error("Cleanup failed", lga.Err, cleanErr)
	}

	if OptErrorFormat.Get(opts) == format.JSON {
		jw := jsonw.NewErrorWriter(log, errOut, pr)
		jw.Error(err, humanErr)
		return
	}

	tablew.NewErrorWriter(errOut, pr, OptErrorStack.Get(opts), OptErrorFormatTextVerbose.Get(opts)).
		Error(err, humanErr)
}

// commandErrorForLog removes sensitive subprocess diagnostics and omits
// errors from commands using --arg or --argjson. Both can include SQL or
// argument values.
func commandErrorForLog(cmd *cobra.Command, err error) error {
	if cmdFlagChanged(cmd, flag.Arg) || cmdFlagChanged(cmd, flag.ArgJSON) {
		return nil
	}
	return execz.ErrorForLog(err)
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

	scriptErr, isScriptErr := errors.AsType[*libsq.ScriptError](err)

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
	case errors.Is(err, context.Canceled) && isScriptErr && scriptErr.Line > 0:
		// The statement, and those before it, may have changed the database.
		err = errz.New("sql: " + scriptErr.Report())
	case errors.Is(err, context.Canceled) && isScriptErr && scriptErr.Completed() > 0:
		err = errz.New("sql: " + scriptErr.Report() + ": canceled")
	case errz.Has[*driver.CanceledWriteError](err):
		err = errz.New("canceled: the write may have been saved")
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
	// rendered chain (which remains in the log and in verbose output). The
	// report of a failed --insert stays in front of it, so that the counts of
	// the rows it wrote aren't lost with the chain (#1858, #2168). For a SQL
	// script, that's where it failed.
	if hr, ok := errors.AsType[errz.HumanReadable](err); ok {
		if pwe, ok := errors.AsType[*libsq.PartialWriteError](err); ok {
			return errz.New(pwe.Report() + ": " + hr.HumanError())
		}
		if isScriptErr {
			return errz.New("sql: " + scriptErr.Report() + ": " + hr.HumanError())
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
