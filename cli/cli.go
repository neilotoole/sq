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
	"errors"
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
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/driver"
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

// Execute handles schema requests before bootstrapping the command's Run. If the
// caller cancels ctx because the user interrupted sq, grace says how long the
// command can take to finish. It can be nil.
func Execute(ctx context.Context, grace *shutdown.Grace, stdin *os.File, stdout, stderr io.Writer,
	args []string,
) error {
	if handled, err := tryDiscovery(stdout, stderr, args); handled {
		return err
	}
	ru := &run.Run{Stdin: stdin, Stdout: stdout, Stderr: stderr, Shutdown: grace}
	return execute(ctx, ru, args, true)
}

// ExecuteWith invokes the cobra CLI framework, ultimately
// resulting in a command being executed. This function always closes ru.
func ExecuteWith(ctx context.Context, ru *run.Run, args []string) error {
	if handled, err := tryDiscovery(ru.Stdout, ru.Stderr, args); handled {
		lg.WarnIfCloseError(lg.FromContext(ctx), "Problem closing run", ru)
		if ru.LogCloser != nil {
			_ = ru.LogCloser()
		}
		return err
	}
	return execute(ctx, ru, args, false)
}

// commandExitError reserves exit code 1 for sq diff comparisons that found
// differences. Other diff errors exit with 2, even before command execution.
func commandExitError(cmd *cobra.Command, err error) error {
	if cmd != nil && cmd.Name() == "diff" && !errors.Is(err, errz.ErrNoMsg) {
		return errz.WithExitCode(err, 2)
	}
	return err
}

func execute(ctx context.Context, ru *run.Run, args []string, bootstrap bool) (err error) {
	defer func() {
		if ru != nil && ru.LogCloser != nil {
			_ = ru.LogCloser()
		}
	}()

	var invokedCmd *cobra.Command
	defer func() {
		if err == nil {
			return
		}
		if ru != nil {
			ru.UpdateSession.Stop()
		}
		err = commandExitError(invokedCmd, err)
		PrintError(ctx, ru, err)
	}()

	// This does nothing if the output has been committed.
	defer func() { ru.OutputFile.Discard() }()

	rootCmd, _ := newCommandTree(ru)
	rawArgs := args
	completion := len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd)
	routingArgs := args
	var argErr error
	var bootstrapArgs []string
	var bootstrapCmd *cobra.Command
	if completion {
		if len(args) > 1 {
			routingArgs = slices.Concat(args[:1], normalizeLeadingShortFlags(rootCmd, args[1:len(args)-1]), args[len(args)-1:])
		}
		args, bootstrapCmd = completionArgs(rootCmd, routingArgs)
		bootstrapArgs = args[1:]
		rootCmd.PersistentPreRun = guardCompletionDiagnostics
	} else {
		routingArgs = normalizeLeadingShortFlags(rootCmd, args)
		// Combine --arg NAME VALUE (or --argjson) before a bootstrap flag reader can
		// interpret VALUE as a flag such as --config.
		args, invokedCmd, argErr = prepareArgs(rootCmd, routingArgs)
		bootstrapArgs = args
		bootstrapCmd = invokedCmd
	}
	log := lg.FromContext(ctx)
	if bootstrap {
		log, err = initRun(ctx, ru, bootstrapArgs, bootstrapCmd)
		if err != nil {
			if closeErr := ru.Close(); closeErr != nil && log != nil {
				log.Error("Failed to close run", lga.Err, closeErr)
			}
			return err
		}
		ctx = lg.NewContext(ctx, log)
	}

	ctx = options.NewContext(ctx, options.Merge(options.FromContext(ctx), ru.Config.Options))
	log.Info("EXECUTE", "cmd", logCommand(rootCmd, routingArgs), "argc", len(rawArgs))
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

	if argErr != nil {
		lg.WarnIfCloseError(log, "Problem closing run", ru)
		return argErr
	}

	var pprofDone func()
	if pprofDone, err = maybeStartPprof(ctx, bootstrapArgs); err != nil {
		return err
	} else if pprofDone != nil {
		defer pprofDone()
	}

	if completion && !OptShellCompletionLog.Get(options.FromContext(ctx)) {
		log.Debug("Discarding shell completion logging",
			lga.Opt, OptShellCompletionLog.Key(), lga.Val, false)
		ctx = lg.NewContext(ctx, lg.Discard())
	}

	rootCmd.SetArgs(args)
	rootCmd.SetContext(ctx)
	help := captureHelp(rootCmd)
	// Execute rootCmd; cobra will find the appropriate
	// sub-command, and ultimately execute that command.
	cmd, err := rootCmd.ExecuteContextC(ctx)
	if err == nil {
		err = help.write(cmd, ru)
	}
	if err != nil && ru.Cmd == nil {
		// Cobra validates arguments before PreRunE. Keep the parsed flags
		// for PrintError even when the command never reached that hook.
		ru.Cmd = cmd
	}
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
			log.Info("Command error replaced by closed stdout", lga.Err, commandErrorForLog(ru.Cmd, err))
			err = errz.Wrap(outErr, "write output")
		}
	}
	lg.WarnIfCloseError(log, "Problem closing run", ru)

	if err == nil && ru.OutputFile != nil {
		// The output can replace a file that the command read, such as a CSV
		// source. Closing the run closed that file: Windows can't replace an
		// open file.
		err = commitOutputFile(ctx, ru.OutputFile)
		if ru.DataWritten && errors.Is(err, context.Canceled) {
			err = driver.NewCanceledWriteError(err)
		}
	}
	if err == nil {
		// Don't do this in a deferred func, where err is also nil if the
		// command panics.
		printUpdateNotice(ctx, ru)
	}
	return err
}

// prepareArgs identifies the command, routes an implicit query to slq, and
// converts each query variable to a single flag value.
func prepareArgs(root *cobra.Command, args []string) ([]string, *cobra.Command, error) {
	cmd, err := findCommand(root, args)
	if err != nil && cmd != root {
		return args, cmd, err
	}
	if pwErr := rejectAttachedPassword(cmd, args); pwErr != nil {
		return args, cmd, pwErr
	}

	// An unknown command at the root is a query, as are args that select
	// the root itself.
	if cmd == root {
		args = append([]string{"slq"}, args...)
	} else if cmd.Name() != "slq" {
		return args, cmd, nil
	}
	args, err = preprocessFlagArgVars(cmd, args, false)
	return args, cmd, err
}

// rejectAttachedPassword returns a safe error when an arg attaches a value to
// the boolean --password flag, as in "-phunter2". pflag would otherwise take
// the remaining characters as short flags and echo them in its error.
func rejectAttachedPassword(cmd *cobra.Command, args []string) error {
	f := cmd.Flags().ShorthandLookup(flag.PasswordPromptShort)
	if f == nil || f.Name != flag.PasswordPrompt {
		return nil
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--"+flag.PasswordPrompt+"=") ||
			strings.HasPrefix(arg, "-"+flag.PasswordPromptShort) && !strings.HasPrefix(arg, "--") &&
				len(arg) > 2 {
			return errz.Errorf("flag -%s/--%s does not take a value; pipe the password on stdin or omit it to be prompted",
				flag.PasswordPromptShort, flag.PasswordPrompt)
		}
	}
	return nil
}

// cobraMu exists because cobra relies upon package-level
// constructs. This does not sit well with parallel tests.
var cobraMu sync.Mutex

// newCommandTree builds sq's command tree, returning
// the root Cobra command and its command metadata.
func newCommandTree(ru *run.Run) (rootCmd *cobra.Command, registry commandRegistry) {
	cobraMu.Lock()
	defer cobraMu.Unlock()

	rootCmd = newRootCmd()
	rootCmd.DisableAutoGenTag = true
	out := ru.Out
	if out == nil && ru.Stdout != nil {
		// ru.Out is set later, by preRun, but Cobra writes completion
		// output without running preRun. Record its write errors too.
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

	registry = make(commandRegistry)
	helpCmd := addCmd(ru, rootCmd, newHelpCmd(registry))
	rootCmd.SetHelpCommand(helpCmd)

	// From the end user's perspective, slqCmd is *effectively* the
	// root cmd. We need to perform some trickery to make it output help
	// such that "sq help" and "sq --help" output the same thing.
	slqCmd := newSLQCmd()
	slqCmd.SetHelpFunc(func(_ *cobra.Command, _ []string) {
		panicOn(rootCmd.Help())
	})

	addCmd(ru, rootCmd, slqCmd)

	addCmd(ru, rootCmd, newSrcAddCmd(registry))
	addCmd(ru, rootCmd, newSrcCommand(registry))
	addCmd(ru, rootCmd, newGroupCommand(registry))
	addCmd(ru, rootCmd, newListCmd(registry))
	addCmd(ru, rootCmd, newMoveCmd(registry))
	addCmd(ru, rootCmd, newRemoveCmd(registry))

	addCmd(ru, rootCmd, newInspectCmd(registry))
	addCmd(ru, rootCmd, newExploreCmd(registry))
	addCmd(ru, rootCmd, newPingCmd())
	addCmd(ru, rootCmd, newSQLCmd())

	tblCmd := addCmd(ru, rootCmd, newTblCmd())
	addCmd(ru, tblCmd, newTblCopyCmd(registry))
	addCmd(ru, tblCmd, newTblTruncateCmd(registry))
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
	addCmd(ru, driverCmd, newDriverListCmd(registry))

	configCmd := addCmd(ru, rootCmd, newConfigCmd())
	addCmd(ru, configCmd, newConfigListCmd(registry))
	addCmd(ru, configCmd, newConfigGetCmd(registry))
	addCmd(ru, configCmd, newConfigSetCmd())
	addCmd(ru, configCmd, newConfigLocationCmd(registry))
	addCmd(ru, configCmd, newConfigEditCmd())
	addCmd(ru, configCmd, newConfigExportCmd())
	configThemeCmd := addCmd(ru, configCmd, newConfigThemeCmd())
	addCmd(ru, configThemeCmd, newConfigThemeLsCmd(registry))
	addCmd(ru, configThemeCmd, newConfigThemeSetCmd())
	addCmd(ru, configThemeCmd, newConfigThemeShowCmd(registry))
	addCmd(ru, configThemeCmd, newConfigThemeBrowseCmd())
	configKeyringCmd := addCmd(ru, configCmd, newConfigKeyringCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringLsCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringPruneCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringCreateCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringUpdateCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringGetCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringRmCmd())
	addCmd(ru, configKeyringCmd, newConfigKeyringMigrateCmd())

	cacheCmd := addCmd(ru, rootCmd, newCacheCmd())
	addCmd(ru, cacheCmd, newCacheLocationCmd(registry))
	addCmd(ru, cacheCmd, newCacheStatCmd(registry))
	addCmd(ru, cacheCmd, newCacheEnableCmd())
	addCmd(ru, cacheCmd, newCacheDisableCmd())
	addCmd(ru, cacheCmd, newCacheClearCmd())
	addCmd(ru, cacheCmd, newCacheTreeCmd())

	schemaCmd := addCmd(ru, rootCmd, newJSONSchemaCmd())
	addCmd(ru, schemaCmd, newJSONSchemaConfigCmd(registry))
	addCmd(ru, schemaCmd, newJSONSchemaErrorCmd(registry))
	addCmd(ru, schemaCmd, newJSONSchemaThemeCmd(registry))

	skillCmd := addCmd(ru, rootCmd, newSkillCmd())
	addCmd(ru, skillCmd, newSkillLsCmd())
	addCmd(ru, skillCmd, newSkillInstallCmd())
	addCmd(ru, skillCmd, newSkillStatusCmd())

	// addCmd(ru, rootCmd, newCompletionCmd())
	addCmd(ru, rootCmd, newVersionCmd(registry))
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
	fixBashCompletion(rootCmd)

	return rootCmd, registry
}

// completionArgs routes a completion request and clears SLQ binding values.
// Return the command being completed so bootstrap can use its config rules.
func completionArgs(root *cobra.Command, args []string) ([]string, *cobra.Command) {
	if len(args) == 1 {
		return append(args[:1:1], "slq"), root
	}

	finalArgs, word := args[1:len(args)-1], args[len(args)-1]
	cmd, err := findCommand(root, finalArgs)
	if err == nil && cmd == root && onlyGlobalFlags(root, finalArgs) && hasMatchingChildCommand(root, word) {
		return args, root
	}

	commandArgs := args[1:]
	if err != nil || cmd == root {
		cmd = root
		commandArgs = append([]string{"slq"}, commandArgs...)
	}
	commandArgs, _ = preprocessFlagArgVars(cmd, commandArgs, true)
	return append(args[:1:1], commandArgs...), cmd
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

// normalizeLeadingShortFlags makes shorthand values explicit for Cobra
// command lookup and completion. Use the selected command's flag arity so a
// token such as "-Mo" can remain the value of another flag, as in db exec -c.
func normalizeLeadingShortFlags(root *cobra.Command, args []string) []string {
	if !slices.ContainsFunc(args, isGroupedShortFlag) {
		return args
	}
	cmd, _ := findCommand(root, args)

	var normalized []string
	start := 0
	for i := 0; i < len(args); {
		arg := args[i]
		flags := cmd.Flags()
		n := leadingFlagArgCount(flags, args[i:])
		if n == 0 && cmd != root {
			// Cobra may have mistaken a grouped flag's value for a
			// command, such as "completion" in "-Mo completion 1+2".
			flags = root.Flags()
			n = leadingFlagArgCount(flags, args[i:])
		}
		if n == 0 || n > len(args)-i {
			break
		}

		switch {
		case n == 2 && isGroupedShortFlag(arg):
			normalized = append(normalized, args[start:i]...)
			normalized = append(normalized, arg[:len(arg)-1], "-"+arg[len(arg)-1:])
			start = i + 1
		case n == 2 && len(arg) == 2 && arg[0] == '-' && isGroupedShortFlag(args[i+1]):
			// A value like "-Mo" must stay attached to its flag so
			// Cobra does not try to complete the value of "-o".
			normalized = append(normalized, args[start:i]...)
			normalized = append(normalized, arg+"="+args[i+1])
			start = i + 2
		case n == 1 && isGroupedShortFlag(arg):
			if joined := joinShortFlagValue(flags, arg); joined != arg {
				normalized = append(normalized, args[start:i]...)
				normalized = append(normalized, joined)
				start = i + 1
			}
		}
		i += n
	}
	if normalized != nil {
		return append(normalized, args[start:]...)
	}
	return args
}

func isGroupedShortFlag(arg string) bool {
	return len(arg) > 2 && arg[0] == '-' && arg[1] != '-'
}

// joinShortFlagValue adds "=" before an attached value in a recognized
// shorthand group, such as "-co" becoming "-c=o".
func joinShortFlagValue(flags *pflag.FlagSet, arg string) string {
	for i := 1; i < len(arg)-1; i++ {
		if arg[i+1] == '=' {
			break
		}
		if flags.ShorthandLookup(arg[i:i+1]).NoOptDefVal == "" {
			return arg[:i+1] + "=" + arg[i+1:]
		}
	}
	return arg
}

func leadingFlagArgCount(flags *pflag.FlagSet, args []string) int {
	switch {
	case isJoinedQueryVarFlag(args[0]):
		return 1
	case isQueryVarFlag(args[0]):
		if len(args) > 1 && strings.Contains(args[1], ":") {
			return 2
		}
		return 3
	default:
		return flagArgCount(flags, args[0])
	}
}

// findCommand locates the command invoked by args. It skips
// leading "--arg NAME VALUE" and "--argjson NAME VALUE" bindings because
// cobra would take VALUE for the command. Only slq accepts those flags, so
// for any other child command cobra must also find that command in the
// original args.
func findCommand(root *cobra.Command, args []string) (*cobra.Command, error) {
	rawArgs := args
	varFlag := "--" + flag.Arg
	if i := slices.IndexFunc(args, isQueryVarFlag); i >= 0 {
		varFlag = args[i]
		flags := root.LocalFlags()
		trimmed := make([]string, 0, len(args))
		for len(args) > 0 {
			// Leave the command and its arguments intact. A flag before
			// the command can itself take "--arg" or "--" as its value.
			n := leadingFlagArgCount(flags, args)
			if n == 0 || n > len(args) {
				break
			}
			if !isQueryVarFlag(args[0]) || n != 3 {
				trimmed = append(trimmed, args[:n]...)
			}
			args = args[n:]
		}
		args = append(trimmed, args...)
	}

	cmd, _, err := root.Find(args)
	if err == nil && cmd != root && cmd.Name() != "slq" && len(args) != len(rawArgs) {
		if rawCmd, _, rawErr := root.Find(rawArgs); rawErr != nil || rawCmd != cmd {
			return root, errz.Errorf("flag %s comes before command %q", varFlag, cmd.Name())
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
		return preRun(cmd, ru, false)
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
