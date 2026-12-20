package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/run"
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

	log.Error("EXECUTION FAILED",
		lga.Err, err, lga.Cmd, cmdName, lga.Stack, errz.Stacks(err))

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
		reg.Add(OptErrorFormat, OptMonochrome, OptVerbose, OptCompact)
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

	if OptErrorFormat.Get(opts) == format.JSON {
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
	// rendered chain (which remains in the log and in verbose output).
	if hr, ok := errors.AsType[errz.HumanReadable](err); ok {
		return errz.New(hr.HumanError())
	}

	return err
}
