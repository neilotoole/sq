// Package cli implements sq's CLI. The spf13/cobra library
// provides the core command processing.
//
// Although cobra provides excellent functionality, it has some issues.
// Most prominently, its documentation suggests reliance
// upon package-level constructs for initializing the
// command tree (bad for testing).
//
// Thus, this cmd package deviates from cobra's suggested
// usage pattern by eliminating all pkg-level constructs
// (which makes testing easier).
//
// All interaction with cobra should happen inside this package, or
// via the utility cli/cobraz package.
// That is to say, the spf13/cobra package should not be imported
// anywhere outside this package and cli/cobraz.
//
// The entry point to this pkg is the Execute function.
package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/c2h5oh/datasize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/pprofile"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/runtimez"
	"github.com/neilotoole/sq/libsq/files"
)

func init() { //nolint:gochecknoinits
	cobra.EnableCommandSorting = false
}

const (
	msgInvalidArgs      = "invalid args"
	msgNoActiveSrc      = "no active data source"
	msgEmptyQueryString = "query string is empty"
)

// Execute builds a Run using ctx and default settings and executes args.
func Execute(ctx context.Context, stdin *os.File, stdout, stderr io.Writer, args []string) error {
	ru := &run.Run{Stdin: stdin, Stdout: stdout, Stderr: stderr}
	return execute(ctx, ru, args, true)
}

// ExecuteWith invokes the cobra CLI framework with an initialized run.
// This function always closes ru.
func ExecuteWith(ctx context.Context, ru *run.Run, args []string) error {
	return execute(ctx, ru, args, false)
}

func execute(ctx context.Context, ru *run.Run, args []string, bootstrap bool) (err error) {
	defer func() {
		if ru != nil && ru.LogCloser != nil {
			_ = ru.LogCloser()
		}
	}()

	defer func() {
		if err != nil {
			PrintError(ctx, ru, err)
		}
	}()

	rootCmd := newCommandTree(ru)
	rawArgs := args
	completion := len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd)
	// Combine --arg NAME VALUE before any flag reader sees VALUE. Otherwise
	// a literal such as "--config" can change which source the query reads.
	args, argErr := prepareArgs(rootCmd, args, completion)
	log := lg.FromContext(ctx)
	if bootstrap {
		log, err = initRun(ctx, ru, args)
		if err != nil {
			if closeErr := ru.Close(); closeErr != nil && log != nil {
				log.Error("Failed to close run", lga.Err, closeErr)
			}
			return err
		}
		ctx = lg.NewContext(ctx, log)
	}

	ctx = options.NewContext(ctx, options.Merge(options.FromContext(ctx), ru.Config.Options))
	log.Info("EXECUTE", "cmd", logCommand(rootCmd, rawArgs), "argc", len(rawArgs))
	log.Info("Build info", "build", buildinfo.Get())
	log.Info(
		"Config", "config_version", ru.Config.Version,
		lga.Path, ru.ConfigStore.Location(),
	)

	ctx = run.NewContext(ctx, ru)

	memStatRefreshFreq := OptDebugTrackMemory.Get(options.FromContext(ctx))
	if memStatRefreshFreq > 0 {
		// runtimez.MemStatsRefresh = memStatRefreshFreq

		// Debug setting to log peak memory usage on exit.
		peakSys, peakAllocs, totalAllocs, gcPause := runtimez.StartMemStatsTracker(ctx)
		defer func() {
			log.Info(
				"Memory stats",
				"sys_peak", datasize.ByteSize(peakSys.Load()).HR(),
				"heap_peak", datasize.ByteSize(peakAllocs.Load()).HR(),
				"heap_total", datasize.ByteSize(totalAllocs.Load()).HR(),
				"gc_pause", time.Duration(gcPause.Load()).String(), //nolint:gosec
			)
		}()
	}

	if argErr != nil && !completion {
		lg.WarnIfCloseError(log, "Problem closing run", ru)
		return argErr
	}

	var pprofDone func()
	if pprofDone, err = maybeStartPprof(ctx, args); err != nil {
		return err
	} else if pprofDone != nil {
		defer pprofDone()
	}

	if completion {
		// Cobra needs the original words, including the one being completed.
		args = rawArgs
		if !OptShellCompletionLog.Get(options.FromContext(ctx)) {
			log.Debug("Discarding shell completion logging",
				lga.Opt, OptShellCompletionLog.Key(), lga.Val, false)
			ctx = lg.NewContext(ctx, lg.Discard())
		}

		if isChildCmdCompletion(rootCmd, args[1:]) {
			// The completion is for a child command, or for a child
			// command's name, so we let rootCmd handle it, as per normal.
			rootCmd.SetArgs(args)
		} else {
			// The completion isn't for a child command. Therefore, we
			// assume that we want to perform completion for the "slq"
			// command (which is the pseudo-root command).
			effectiveArgs := append([]string{args[0], "slq"}, args[1:]...)
			rootCmd.SetArgs(effectiveArgs)
		}
	} else {
		rootCmd.SetArgs(args)
	}

	rootCmd.SetContext(ctx)
	// Execute rootCmd; cobra will find the appropriate
	// sub-command, and ultimately execute that command.
	err = rootCmd.ExecuteContext(ctx)
	if outErr := outWriteErr(ru, rootCmd); outErr != nil {
		switch {
		case err == nil:
			// The command succeeded only because a writer ignored a failed
			// write.
			err = errz.Wrap(outErr, "write output")
		case brokenPipeEndsProcess && IsStdoutBrokenPipe(outErr):
			// A closed stdout, as in "sq ... | head", takes precedence over
			// the command's own error: before sq handled SIGPIPE, that failed
			// write ended the process, so no later error was seen.
			log.Info("Command error replaced by closed stdout", lga.Err, err)
			err = errz.Wrap(outErr, "write output")
		}
	}
	lg.WarnIfCloseError(log, "Problem closing run", ru)

	return err
}

// prepareArgs routes an implicit query to slq and converts each query
// variable to a single flag value. Completion uses the result only during
// bootstrap, since the user may still be typing a flag or its value.
func prepareArgs(root *cobra.Command, args []string, completion bool) ([]string, error) {
	if completion {
		args = args[1:]
	}
	cmd, err := findCommand(root, args)
	if err != nil && cmd != root {
		return args, err
	}

	// An unknown command at the root is a query, as are args that select
	// the root itself.
	if cmd == root {
		args = append([]string{"slq"}, args...)
	} else if cmd.Name() != "slq" {
		return args, nil
	}
	return preprocessFlagArgVars(cmd, args)
}

// cobraMu exists because cobra relies upon package-level
// constructs. This does not sit well with parallel tests.
var cobraMu sync.Mutex

// newCommandTree builds sq's command tree, returning
// the root cobra command.
func newCommandTree(ru *run.Run) (rootCmd *cobra.Command) {
	cobraMu.Lock()
	defer cobraMu.Unlock()

	rootCmd = newRootCmd()
	rootCmd.DisableAutoGenTag = true
	out := ru.Out
	if out == nil && ru.Stdout != nil {
		// ru.Out is set later, by preRun, but cobra writes help and completion
		// output without running preRun. Record its write errors too, for
		// outWriteErr.
		out = newErrRecorder(ru.Stdout)
	}
	rootCmd.SetOut(out)
	rootCmd.SetErr(ru.ErrOut)

	// sq prints errors itself, via PrintError. addCmd silences each of sq's
	// commands, but cobra adds some of its own, such as "completion", and
	// would print their errors and usage text before PrintError does.
	// Silencing the root silences those too.
	rootCmd.SilenceErrors = true
	rootCmd.SilenceUsage = true
	rootCmd.Flags().SortFlags = false
	rootCmd.PersistentFlags().SortFlags = false

	helpCmd := addCmd(ru, rootCmd, newHelpCmd())
	rootCmd.SetHelpCommand(helpCmd)

	// From the end user's perspective, slqCmd is *effectively* the
	// root cmd. We need to perform some trickery to make it output help
	// such that "sq help" and "sq --help" output the same thing.
	slqCmd := newSLQCmd()
	slqCmd.SetHelpFunc(func(_ *cobra.Command, _ []string) {
		panicOn(rootCmd.Help())
	})

	addCmd(ru, rootCmd, slqCmd)

	addCmd(ru, rootCmd, newSrcAddCmd())
	addCmd(ru, rootCmd, newSrcCommand())
	addCmd(ru, rootCmd, newGroupCommand())
	addCmd(ru, rootCmd, newListCmd())
	addCmd(ru, rootCmd, newMoveCmd())
	addCmd(ru, rootCmd, newRemoveCmd())

	addCmd(ru, rootCmd, newInspectCmd())
	addCmd(ru, rootCmd, newPingCmd())
	addCmd(ru, rootCmd, newSQLCmd())
	addCmd(ru, rootCmd, newScratchCmd())

	tblCmd := addCmd(ru, rootCmd, newTblCmd())
	addCmd(ru, tblCmd, newTblCopyCmd())
	addCmd(ru, tblCmd, newTblTruncateCmd())
	addCmd(ru, tblCmd, newTblDropCmd())

	dbCmd := addCmd(ru, rootCmd, newDBCmd())
	addCmd(ru, dbCmd, newDBExecCmd())
	dbDumpCmd := addCmd(ru, dbCmd, newDBDumpCmd())
	addCmd(ru, dbDumpCmd, newDBDumpCatalogCmd())
	addCmd(ru, dbDumpCmd, newDBDumpClusterCmd())
	dbRestoreCmd := addCmd(ru, dbCmd, newDBRestoreCmd())
	addCmd(ru, dbRestoreCmd, newDBRestoreCatalogCmd())
	addCmd(ru, dbRestoreCmd, newDBRestoreClusterCmd())

	addCmd(ru, rootCmd, newDiffCmd())

	driverCmd := addCmd(ru, rootCmd, newDriverCmd())
	addCmd(ru, driverCmd, newDriverListCmd())

	configCmd := addCmd(ru, rootCmd, newConfigCmd())
	addCmd(ru, configCmd, newConfigListCmd())
	addCmd(ru, configCmd, newConfigGetCmd())
	addCmd(ru, configCmd, newConfigSetCmd())
	addCmd(ru, configCmd, newConfigLocationCmd())
	addCmd(ru, configCmd, newConfigEditCmd())
	addCmd(ru, configCmd, newConfigExportCmd())
	configKeyringCmd := addCmd(ru, configCmd, newConfigKeyringCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringLsCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringPruneCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringCreateCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringUpdateCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringGetCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringRmCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringMigrateCmd())

	cacheCmd := addCmd(ru, rootCmd, newCacheCmd())
	addCmd(ru, cacheCmd, newCacheLocationCmd())
	addCmd(ru, cacheCmd, newCacheStatCmd())
	addCmd(ru, cacheCmd, newCacheEnableCmd())
	addCmd(ru, cacheCmd, newCacheDisableCmd())
	addCmd(ru, cacheCmd, newCacheClearCmd())
	addCmd(ru, cacheCmd, newCacheTreeCmd())

	// addCmd(ru, rootCmd, newCompletionCmd())
	addCmd(ru, rootCmd, newVersionCmd())
	addCmd(ru, rootCmd, newManCmd())

	xCmd := addCmd(ru, rootCmd, newXCmd())
	addCmd(ru, xCmd, newXLockSrcCmd())
	addCmd(ru, xCmd, newXLockConfigCmd())
	addCmd(ru, xCmd, newXProgressCmd())

	// Cobra adds its built-in "completion" command, which generates shell
	// completion scripts, when rootCmd executes. Add it now, so that it's in
	// the command tree when ExecuteWith looks for the command that the args
	// invoke, as in "sq --config X completion bash".
	rootCmd.InitDefaultCompletionCmd()

	return rootCmd
}

// isChildCmdCompletion reports whether a shell completion request is for one
// of root's child commands, as opposed to the "slq" pseudo-root command. The
// args are those that follow "__complete": the last element is the word being
// completed, and the elements before it can include flags, as in
// "sq --config X inspect @". Like cobra, it skips flags (and their values) to
// find the command, so a flag before the subcommand doesn't hide it.
func isChildCmdCompletion(root *cobra.Command, args []string) bool {
	if len(args) == 0 {
		return false
	}

	finalArgs, toComplete := args[:len(args)-1], args[len(args)-1]
	cmd, err := findCommand(root, finalArgs)
	switch {
	case err != nil:
		// An arg before the word being completed isn't a command name,
		// so the args are an SLQ query, as in "sq @sakila .actor".
		return false
	case cmd != root:
		return true
	case !onlyGlobalFlags(root, finalArgs):
		// A query flag, such as --json, or "--" comes before the word being
		// completed, so the word is part of a query, as in "sq --json .act".
		return false
	default:
		// The args before the word being completed are all global flags, so
		// the word is in the command position, as in "sq --config X insp".
		return hasMatchingChildCommand(root, toComplete)
	}
}

// onlyGlobalFlags reports whether args consists only of root's persistent
// (global) flags and their values, such as "--config X -v". It returns false
// for any other arg, including "--", a flag that only the query command
// accepts, such as "--json" or "--arg", and a positional arg.
func onlyGlobalFlags(root *cobra.Command, args []string) bool {
	for i := 0; i < len(args); {
		n := flagArgCount(root.PersistentFlags(), args[i])
		if n == 0 {
			return false
		}
		i += n
	}
	return true
}

// flagArgCount returns the number of args a recognized flag consumes,
// including the flag itself, or zero for an unknown flag or a positional arg.
func flagArgCount(flags *pflag.FlagSet, arg string) int {
	switch {
	case arg == "--", !strings.HasPrefix(arg, "-"), arg == "-":
		return 0
	case strings.HasPrefix(arg, "--"):
		name, _, hasVal := strings.Cut(arg[2:], "=")
		f := flags.Lookup(name)
		if f == nil {
			return 0
		}
		if !hasVal && f.NoOptDefVal == "" {
			return 2
		}
	default:
		// A shorthand can take the rest of the arg as its value (-oFILE),
		// or the next arg if it ends the group (-Mo FILE).
		shorthands := arg[1:]
		for j := range len(shorthands) {
			f := flags.ShorthandLookup(shorthands[j : j+1])
			if f == nil {
				return 0
			}
			if j+1 < len(shorthands) && shorthands[j+1] == '=' {
				return 1
			}
			if f.NoOptDefVal == "" {
				if j == len(shorthands)-1 {
					return 2
				}
				return 1
			}
		}
	}
	return 1
}

// findCommand returns the command that args invoke, which is root if args
// don't name one of root's child commands, such as when args are an SLQ
// query. Like cobra's Command.Find, it skips flags, so that a flag before the
// command doesn't hide it. It also skips the space form of the query command's
// --arg flag, "--arg NAME VALUE", which takes two values: Find would take
// VALUE for the command. Only the query command accepts --arg, so if --arg
// comes before a child command's name, which is when cobra, which doesn't skip
// VALUE, would find a different command, findCommand returns an error, as Find
// does when args don't name a child command.
func findCommand(root *cobra.Command, args []string) (*cobra.Command, error) {
	const flg = "--" + flag.Arg
	rawArgs := args
	if slices.Contains(args, flg) {
		trimmed := make([]string, 0, len(args))
		for i := 0; i < len(args); i++ {
			switch {
			case args[i] == "--":
				trimmed = append(trimmed, args[i:]...)
				i = len(args)
			case args[i] == flg && i+2 < len(args) && !strings.Contains(args[i+1], ":"):
				// Cobra already skips both forms with a joined NAME:VALUE.
				i += 2
			default:
				trimmed = append(trimmed, args[i])
			}
		}
		args = trimmed
	}

	cmd, _, err := root.Find(args)
	if err == nil && cmd != root && len(args) != len(rawArgs) {
		if rawCmd, _, rawErr := root.Find(rawArgs); rawErr != nil || rawCmd != cmd {
			return root, errz.Errorf("flag --%s comes before command %q", flag.Arg, cmd.Name())
		}
	}
	return cmd, errz.Err(err)
}

// hasMatchingChildCommand returns true if s is a full or prefix
// match for any of cmd's children. For example, if cmd has
// children [inspect, ls, rm], then "insp" or "ls" would return true.
func hasMatchingChildCommand(cmd *cobra.Command, s string) bool {
	for _, child := range cmd.Commands() {
		if strings.HasPrefix(child.Name(), s) {
			return true
		}
	}
	return false
}

// addCmd adds the command returned by cmdFn to parentCmd.
func addCmd(ru *run.Run, parentCmd, cmd *cobra.Command) *cobra.Command {
	cmd.DisableFlagsInUseLine = true
	cmd.Flags().SortFlags = false
	cmd.PersistentFlags().SortFlags = false

	if cmd.Name() != "help" {
		// Don't add the --help flag to the help command.
		cmd.Flags().Bool(flag.Help, false, "help for "+cmd.Name())
	}

	cmd.DisableAutoGenTag = true

	cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		ru.Cmd = cmd
		ru.Args = args
		return preRun(cmd, ru)
	}

	runE := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed(flag.Version) {
			// Bit of a hack: flag --version on any command
			// results in execVersion being invoked
			return execVersion(cmd, args)
		}

		return runE(cmd, args)
	}

	// We handle the errors ourselves (rather than let cobra do it)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true

	parentCmd.AddCommand(cmd)

	return cmd
}

func maybeStartPprof(ctx context.Context, osArgs []string) (done func(), err error) {
	optMode := pprofile.OptMode
	o := options.FromContext(ctx)

	// Because we start pprof before cobra has parsed the flags, we need to
	// manually check the flags here.
	fval, ok, err := getBootstrapFlagValue(optMode.Flag().Name, string(optMode.Flag().Short), optMode.Flag().Usage, osArgs)
	if err != nil {
		return nil, err
	}

	var mode string
	if ok && fval != "" {
		mode = fval
	} else {
		mode = optMode.Get(o)
	}

	if mode == pprofile.ModeOff {
		return func() {}, nil
	}

	pprofDir := filepath.Join(files.DefaultCacheDir(), "pprof")
	return pprofile.Start(ctx, mode, pprofDir)
}
