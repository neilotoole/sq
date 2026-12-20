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
	"strings"
	"sync"
	"time"

	"github.com/c2h5oh/datasize"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/cobraz"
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
	msgInvalidArgs       = "invalid args"
	msgNoActiveSrc       = "no active data source"
	msgEmptyQueryString  = "query string is empty"
	msgSrcNoData         = "source has no data"
	msgSrcEmptyTableName = "source has empty table name"
)

// Execute handles schema requests before bootstrapping the command's Run.
func Execute(ctx context.Context, stdin *os.File, stdout, stderr io.Writer, args []string) error {
	if handled, err := tryDiscovery(stdout, stderr, args); handled {
		return err
	}
	ru, log, err := newRun(ctx, stdin, stdout, stderr, args)
	if err != nil {
		// This may be unnecessary, but we are extra-paranoid about
		// closing ru before exiting the program.
		if closeErr := ru.Close(); closeErr != nil && log != nil {
			log.Error("Failed to close run", lga.Err, closeErr)
		}
		if ru.LogCloser != nil {
			_ = ru.LogCloser()
		}
		PrintError(ctx, ru, err)
		return err
	}

	ctx = lg.NewContext(ctx, log)
	return executeWith(ctx, ru, args)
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
	return executeWith(ctx, ru, args)
}

func executeWith(ctx context.Context, ru *run.Run, args []string) (err error) {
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

	ctx = options.NewContext(ctx, options.Merge(options.FromContext(ctx), ru.Config.Options))
	log := lg.FromContext(ctx)
	log.Info("EXECUTE", "args", strings.Join(args, " "))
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

	var pprofDone func()
	if pprofDone, err = maybeStartPprof(ctx, args); err != nil {
		return err
	} else if pprofDone != nil {
		defer pprofDone()
	}

	rootCmd, _ := newCommandTree(ru)

	switch {
	case len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd):
		// Look for `sq __complete X` or `sq __completeNoDesc X`
		if !OptShellCompletionLog.Get(options.FromContext(ctx)) {
			log.Debug("Discarding shell completion logging",
				lga.Opt, OptShellCompletionLog.Key(), lga.Val, false)
			ctx = lg.NewContext(ctx, lg.Discard())
		}

		if hasMatchingChildCommand(rootCmd, args[1]) {
			// If there is a matching child command, we let rootCmd
			// handle it, as per normal.
			rootCmd.SetArgs(args)
		} else {
			// There's no command matching the first argument
			// to "__complete" / "__completeNoDesc".
			// Therefore, we assume that we want to perform completion
			// for the "slq" command (which is the pseudo-root command).
			effectiveArgs := append([]string{args[0], "slq"}, args[1:]...)
			rootCmd.SetArgs(effectiveArgs)
		}
	case len(args) > 0 && args[0] == cobraz.ShellCompGenScriptsCmd:
		// Look for `sq completion [bash|zsh|X]`, which is cobra's built-in cmd
		// to generate shell completion scripts. This is NOT the same cmd as the
		// cobra.ShellCompRequestCmd ("__complete") which actually returns
		// completion values. The cobraz.ShellCompGenScriptsCmd cmd won't be in the
		// command tree (the call to rootCmd.Find below won't return it), so we need
		// to look specifically for its name in the args, and when found, we
		// let rootCmd take over, which will eventually find that built-in cmd.
		rootCmd.SetArgs(args)
	default:
		args, err = commandArgs(rootCmd, args)
		if err != nil {
			lg.WarnIfCloseError(log, "Problem closing run", ru)
			return err
		}
		rootCmd.SetArgs(args)
	}

	rootCmd.SetContext(ctx)
	// Execute rootCmd; cobra will find the appropriate
	// sub-command, and ultimately execute that command.
	cmd, err := rootCmd.ExecuteContextC(ctx)
	if err != nil && ru.Cmd == nil {
		// Cobra validates arguments before PreRunE. Keep the parsed flags
		// for PrintError even when the command never reached that hook.
		ru.Cmd = cmd
	}
	lg.WarnIfCloseError(log, "Problem closing run", ru)

	return err
}

// commandArgs makes implicit SLQ queries explicit before Cobra parses flags.
// For example, Cobra reports @sakila.actor as an unknown command on the
// root. The hidden slq command accepts it and also owns the --arg syntax.
func commandArgs(root *cobra.Command, args []string) ([]string, error) {
	cmd, _, err := root.Find(args)
	if cmd == root {
		return preprocessFlagArgVars(append([]string{"slq"}, args...))
	}
	return args, errz.Err(err)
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
	rootCmd.SetOut(ru.Out)
	rootCmd.SetErr(ru.ErrOut)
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
	addCmd(ru, driverCmd, newDriverListCmd(registry))

	configCmd := addCmd(ru, rootCmd, newConfigCmd())
	addCmd(ru, configCmd, newConfigListCmd())
	addCmd(ru, configCmd, newConfigGetCmd())
	addCmd(ru, configCmd, newConfigSetCmd())
	addCmd(ru, configCmd, newConfigLocationCmd(registry))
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
	addCmd(ru, cacheCmd, newCacheLocationCmd(registry))
	addCmd(ru, cacheCmd, newCacheStatCmd(registry))
	addCmd(ru, cacheCmd, newCacheEnableCmd())
	addCmd(ru, cacheCmd, newCacheDisableCmd())
	addCmd(ru, cacheCmd, newCacheClearCmd())
	addCmd(ru, cacheCmd, newCacheTreeCmd())

	schemaCmd := addCmd(ru, rootCmd, newJSONSchemaCmd())
	addCmd(ru, schemaCmd, newJSONSchemaErrorCmd(registry))

	// addCmd(ru, rootCmd, newCompletionCmd())
	addCmd(ru, rootCmd, newVersionCmd(registry))
	addCmd(ru, rootCmd, newManCmd())

	xCmd := addCmd(ru, rootCmd, newXCmd())
	addCmd(ru, xCmd, newXLockSrcCmd())
	addCmd(ru, xCmd, newXLockConfigCmd())
	addCmd(ru, xCmd, newXProgressCmd())

	return rootCmd, registry
}

// hasMatchingChildCommand returns true if s is a full or prefix
// match for any of cmd's children. For example, if cmd has
// children [inspect, ls, rm], then "insp" or "ls" would return true.
// Note that there's special handling for cobraz.ShellCompGenScriptsCmd.
func hasMatchingChildCommand(cmd *cobra.Command, s string) bool {
	if strings.HasPrefix(cobraz.ShellCompGenScriptsCmd, s) { //nolint:gocritic // argOrder
		return true
	}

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
