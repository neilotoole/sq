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

// checkCompletionFlags validates the request without changing the values or
// Changed state that Cobra's completion handler will see.
func checkCompletionFlags(target *cobra.Command, args []string, word string) string {
	probe := completionFlagSet(target)
	args, unknownFlag := completionFlagArgs(probe, args, word)
	// Cobra tests whether flags are still accepted by comparing the positional
	// arg counts with and without a trailing --. An unknown flag at the
	// cursor is ordinary text once flag parsing has stopped.
	_ = probe.Parse(append(slices.Clone(args), "--"))
	argCountWithDash := probe.NArg()
	if err := probe.Parse(args); err != nil {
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
	if unknownFlag && argCountWithDash <= probe.NArg() {
		return "unknown flag"
	}
	return ""
}

// completionFlagSet creates independent pflag values for the target's flags.
// A shallow copy would share values, and rebuilding the command tree would
// register another set of callbacks in Cobra's global map (#1928).
func completionFlagSet(target *cobra.Command) *pflag.FlagSet {
	// Match Cobra's completion handler. This also merges inherited flags.
	target.InitDefaultHelpFlag()
	target.InitDefaultVersionFlag()

	probe := pflag.NewFlagSet(target.Name(), pflag.ContinueOnError)
	probe.SetOutput(io.Discard)
	probe.ParseErrorsAllowlist = pflag.ParseErrorsAllowlist(target.FParseErrWhitelist)
	target.Flags().VisitAll(func(f *pflag.Flag) {
		add := probeFlags[f.Value.Type()]
		if add == nil {
			// Type alone can't describe a custom setter or the layouts for
			// a time flag. Leave these out to avoid calling the live setter.
			return
		}
		add(probe, f)
		probe.Lookup(f.Name).NoOptDefVal = f.NoOptDefVal
	})
	return probe
}

// Cobra inherits pflag.CommandLine, so an application embedding sq can use
// more flag types than sq itself. Use pflag's own parsers for each type.
var probeFlags = map[string]func(*pflag.FlagSet, *pflag.Flag){
	"bool":           probeFlag((*pflag.FlagSet).BoolP),
	"boolSlice":      probeFlag((*pflag.FlagSet).BoolSliceP),
	"bytesBase64":    probeFlag((*pflag.FlagSet).BytesBase64P),
	"bytesHex":       probeFlag((*pflag.FlagSet).BytesHexP),
	"count":          func(fs *pflag.FlagSet, f *pflag.Flag) { fs.CountP(f.Name, f.Shorthand, "") },
	"duration":       probeFlag((*pflag.FlagSet).DurationP),
	"durationSlice":  probeFlag((*pflag.FlagSet).DurationSliceP),
	"float32":        probeFlag((*pflag.FlagSet).Float32P),
	"float32Slice":   probeFlag((*pflag.FlagSet).Float32SliceP),
	"float64":        probeFlag((*pflag.FlagSet).Float64P),
	"float64Slice":   probeFlag((*pflag.FlagSet).Float64SliceP),
	"int":            probeFlag((*pflag.FlagSet).IntP),
	"int8":           probeFlag((*pflag.FlagSet).Int8P),
	"int16":          probeFlag((*pflag.FlagSet).Int16P),
	"int32":          probeFlag((*pflag.FlagSet).Int32P),
	"int64":          probeFlag((*pflag.FlagSet).Int64P),
	"intSlice":       probeFlag((*pflag.FlagSet).IntSliceP),
	"int32Slice":     probeFlag((*pflag.FlagSet).Int32SliceP),
	"int64Slice":     probeFlag((*pflag.FlagSet).Int64SliceP),
	"ip":             probeFlag((*pflag.FlagSet).IPP),
	"ipMask":         probeFlag((*pflag.FlagSet).IPMaskP),
	"ipNet":          probeFlag((*pflag.FlagSet).IPNetP),
	"ipNetSlice":     probeFlag((*pflag.FlagSet).IPNetSliceP),
	"ipSlice":        probeFlag((*pflag.FlagSet).IPSliceP),
	"string":         probeFlag((*pflag.FlagSet).StringP),
	"stringArray":    probeFlag((*pflag.FlagSet).StringArrayP),
	"stringSlice":    probeFlag((*pflag.FlagSet).StringSliceP),
	"stringToInt":    probeFlag((*pflag.FlagSet).StringToIntP),
	"stringToInt64":  probeFlag((*pflag.FlagSet).StringToInt64P),
	"stringToString": probeFlag((*pflag.FlagSet).StringToStringP),
	"uint":           probeFlag((*pflag.FlagSet).UintP),
	"uint8":          probeFlag((*pflag.FlagSet).Uint8P),
	"uint16":         probeFlag((*pflag.FlagSet).Uint16P),
	"uint32":         probeFlag((*pflag.FlagSet).Uint32P),
	"uint64":         probeFlag((*pflag.FlagSet).Uint64P),
	"uintSlice":      probeFlag((*pflag.FlagSet).UintSliceP),
}

// probeFlag adapts a pflag constructor to register a fresh value. Only parsing
// matters for validation, so the initial value can be zero.
func probeFlag[T any](register func(*pflag.FlagSet, string, string, T, string) *T) func(*pflag.FlagSet, *pflag.Flag) {
	return func(fs *pflag.FlagSet, f *pflag.Flag) {
		var zero T
		register(fs, f.Name, f.Shorthand, zero, "")
	}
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
