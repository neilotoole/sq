package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/cobraz"
	"github.com/neilotoole/sq/cli/run"
)

// guardCompletionDiagnostics runs after Cobra installs its hidden completion
// command. Cobra's completion handler bypasses FlagErrorFunc and sends raw
// arguments to stderr and BASH_COMP_DEBUG_FILE on errors. Check the request
// before that handler runs, and let Cobra handle successful requests as usual.
func guardCompletionDiagnostics(cmd *cobra.Command, args []string) {
	if cmd.Name() != cobra.ShellCompRequestCmd {
		return
	}

	// Cobra's completion command requires at least the word being completed.
	word := args[len(args)-1]
	target, finishedArgs, err := cmd.Root().Find(args[:len(args)-1])
	var diagnostic string
	switch {
	case err != nil:
		target = cmd
		diagnostic = "could not find the command"
	case !target.DisableFlagParsing && needsCompletionFlagProbe(finishedArgs, word):
		diagnostic = checkCompletionFlags(target, finishedArgs, word)
	}
	if diagnostic == "" {
		return
	}

	cmd.Run = func(_ *cobra.Command, _ []string) {
		cobra.CompErrorln("shell completion: " + diagnostic)
		_, _ = fmt.Fprintf(target.OutOrStdout(), ":%d\n", cobra.ShellCompDirectiveDefault)
		target.PrintErrln("Completion ended with directive: " + cobraz.ShellCompDirectiveDefaultText)
	}
}

// needsCompletionFlagProbe reports whether finished flags or an attached flag
// value at the cursor can cause a completion diagnostic. A bare flag prefix
// is matched against flag names without parsing the word.
func needsCompletionFlagProbe(finishedArgs []string, word string) bool {
	return strings.HasPrefix(word, "-") && strings.Contains(word, "=") ||
		slices.ContainsFunc(finishedArgs, func(arg string) bool {
			return len(arg) > 1 && arg[0] == '-'
		})
}

// checkCompletionFlags parses on a fresh command tree because parsing mutates
// flag values and Changed state. The live tree goes through Cobra's own
// parsing and completion with its original state.
func checkCompletionFlags(target *cobra.Command, args []string, word string) string {
	probeRoot := newCommandTree(&run.Run{Out: io.Discard, ErrOut: io.Discard})
	probe, _, err := probeRoot.Find(commandWords(target))
	if err != nil || probe.Name() != target.Name() {
		return "could not find the command"
	}
	probe.InitDefaultHelpFlag()
	probe.InitDefaultVersionFlag()

	args, unknownFlag := completionFlagArgs(probe.Flags(), args, word)
	// Cobra tests whether flags are still accepted by comparing the positional
	// arg counts with and without a trailing --. An unknown flag at the
	// cursor is ordinary text once flag parsing has stopped.
	_ = probe.ParseFlags(append(slices.Clone(args), "--"))
	argCountWithDash := probe.Flags().NArg()
	if err := probe.ParseFlags(args); err != nil {
		if invalid, ok := errors.AsType[*pflag.InvalidValueError](err); ok {
			return "invalid value for --" + invalid.GetFlag().Name
		}
		if missing, ok := errors.AsType[*pflag.ValueRequiredError](err); ok {
			return "missing value for --" + missing.GetFlag().Name
		}
		if _, ok := errors.AsType[*pflag.NotExistError](err); ok {
			return "unknown flag"
		}
		return "could not parse flags"
	}
	if unknownFlag && argCountWithDash <= probe.Flags().NArg() {
		return "unknown flag"
	}
	return ""
}

// completionFlagArgs mirrors Cobra's checkIfFlagCompletion. A flag that
// takes a separate value is removed while that value is being completed, so
// the parser sees only finished flags. An attached value is part of word.
func completionFlagArgs(flags *pflag.FlagSet, args []string, word string) ([]string, bool) {
	if strings.HasPrefix(word, "-") {
		name, _, attached := strings.Cut(word, "=")
		if !attached {
			return args, false
		}
		if name != "--" {
			return args, lookupCompletionFlag(flags, name) == nil
		}
	}
	if len(args) == 0 {
		return args, false
	}
	last := args[len(args)-1]
	if len(last) < 2 || last == "--" || last[0] != '-' || strings.Contains(last, "=") {
		return args, false
	}
	flag := lookupCompletionFlag(flags, last)
	if flag == nil {
		return args, true
	}
	if flag.NoOptDefVal == "" {
		return args[:len(args)-1], false
	}
	return args, false
}

// lookupCompletionFlag follows Cobra's completion lookup, including the
// last shorthand in a group such as -Mo.
func lookupCompletionFlag(flags *pflag.FlagSet, token string) *pflag.Flag {
	name, long := strings.CutPrefix(token, "--")
	if !long {
		name = token[len(token)-1:]
	}
	if len(name) == 1 {
		return flags.ShorthandLookup(name)
	}
	return flags.Lookup(name)
}
