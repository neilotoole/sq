package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	v0_34_0 "github.com/neilotoole/sq/cli/config/yamlstore/upgrades/v0.34.0" //nolint:revive
	v0_54_0 "github.com/neilotoole/sq/cli/config/yamlstore/upgrades/v0.54.0" //nolint:revive
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/versioncheck"
	"github.com/neilotoole/sq/drivers/bigquery"
	"github.com/neilotoole/sq/drivers/cassandra"
	"github.com/neilotoole/sq/drivers/clickhouse"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/json"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/drivers/oracle"
	"github.com/neilotoole/sq/drivers/parquet"
	"github.com/neilotoole/sq/drivers/postgres"
	"github.com/neilotoole/sq/drivers/rqlite"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/drivers/sqlserver"
	"github.com/neilotoole/sq/drivers/userdriver"
	"github.com/neilotoole/sq/drivers/userdriver/xmlud"
	"github.com/neilotoole/sq/drivers/xlsx"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/slogbuf"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/env"
	"github.com/neilotoole/sq/libsq/core/secret/file"
	"github.com/neilotoole/sq/libsq/core/secret/keyring"
	"github.com/neilotoole/sq/libsq/core/secret/op"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/mdcache"
)

// getRun is a convenience function for getting Run
// from the cmd.Context().
func getRun(cmd *cobra.Command) *run.Run {
	ru := run.FromContext(cmd.Context())
	if ru.Cmd == nil {
		// ru.Cmd is usually set by the cmd.preRun that is added
		// by addCmd. But some commands (I'm looking at you __complete) don't
		// interact with that mechanism. So, we set the field here for those
		// odd cases.
		ru.Cmd = cmd
	}
	return ru
}

// initRun loads config and sets up logging. preRun and FinishRunInit
// complete the initialization once cobra has parsed the command.
func initRun(ctx context.Context, ru *run.Run, args []string, cmd *cobra.Command) (*slog.Logger, error) {
	// logbuf holds log records until defaultLogging is completed.
	log, logbuf := slogbuf.New()
	log = log.With(lga.Pid, os.Getpid())

	ru.OptionsRegistry = &options.Registry{}
	RegisterDefaultOpts(ru.OptionsRegistry)

	upgrades := yamlstore.UpgradeRegistry{
		v0_34_0.Version: v0_34_0.Upgrade,
		v0_54_0.Version: v0_54_0.Upgrade,
	}

	ctx = lg.NewContext(ctx, log)

	var configErr error
	ru.Config, ru.ConfigStore, configErr = yamlstore.Load(ctx,
		args, ru.OptionsRegistry, upgrades)
	// Skills can run without a default config directory. Keep errors from
	// loading an existing config or an explicit --config or SQ_CONFIG path.
	if configErr != nil && isSkillCmd(cmd) {
		if _, _, dirErr := yamlstore.ConfigDir(args); dirErr != nil {
			ru.Config, ru.ConfigStore, configErr = config.New(), config.DiscardStore{}, nil
		}
	}

	// The log masks the secrets that are added to this registry's scrubber. preRun registers the
	// resolvers.
	ru.SecretRegistry = secret.NewRegistry()
	scrubber := ru.SecretRegistry.Scrubber()

	log, logHandler, logCloser, logErr := defaultLogging(ctx, args, ru.Config)
	ru.Cleanup = cleanup.New()
	ru.LogCloser = logCloser
	if logErr != nil {
		_, h := stderrLogger()
		h = scrubber.Handler(h)
		_ = logbuf.Flush(ctx, h)
		return slog.New(h), logErr
	}

	if logHandler != nil {
		logHandler = scrubber.Handler(logHandler)
		log = slog.New(logHandler)
		if err := logbuf.Flush(ctx, logHandler); err != nil {
			return log, err
		}
	}

	if log == nil {
		log = lg.Discard()
	}

	log = log.With(lga.Pid, os.Getpid())
	// Set default log, which also sets the stdlib pkg "log" default, just
	// in case any poorly-behaved libs try to use those default loggers.
	slog.SetDefault(log)
	// Forward databricks-sql-go's warn-and-above log lines to the log.
	databricks.SetLogger(log)

	if ru.Config == nil {
		ru.Config = config.New()
	}

	if configErr != nil {
		// configErr is more important, return that first
		return log, configErr
	}

	return log, nil
}

// preRun is invoked by cobra prior to the command's RunE being
// invoked. It sets up the driver registry, databases, writers and related
// fundamental components. Subsequent invocations of this method
// are no-op.
func preRun(cmd *cobra.Command, ru *run.Run, completing bool) error {
	if ru == nil {
		return errz.New("Run is nil")
	}

	if ru.Writers != nil {
		// If ru.Writers is already set, then this function has already been
		// called on ru. That's ok, just return.
		return nil
	}

	ctx := cmd.Context()
	if ru.Cleanup == nil {
		ru.Cleanup = cleanup.New()
	}

	// If the --input=some/file flag is set, then we need
	// to override ru.Stdin (which is typically stdin) to point
	// it at the input source file.
	if cmdFlagChanged(ru.Cmd, flag.Input) {
		fpath, _ := ru.Cmd.Flags().GetString(flag.Input)
		fpath, err := filepath.Abs(fpath)
		if err != nil {
			return errz.Wrapf(err, "failed to get absolute path for --%s", flag.Input)
		}

		f, err := os.Open(fpath)
		if err != nil {
			return errz.Wrapf(err, "failed to open file specified by flag --%s", flag.Input)
		}
		ru.Stdin = f
	}

	cmdOpts, err := getOptionsFromCmd(ru.Cmd)
	if err != nil {
		return err
	}

	// --no-redact is deprecated in favor of --reveal (see #717). Warn
	// whenever the user explicitly sets the deprecated flag: both
	// --no-redact and --no-redact=false are meaningful (the latter
	// forces redaction over config; see #785). No stderr nudge, so
	// existing scripts stay quiet on the user-facing side.
	if cmdFlagChanged(ru.Cmd, flag.NoRedact) {
		lg.FromContext(ctx).Warn(
			"--no-redact is deprecated; use --reveal instead",
			lga.Cmd, ru.Cmd.CommandPath(),
		)
	}

	// Help and embedded skills need writers but no drivers or cache.
	// --version runs execVersion instead and needs the cache.
	if cmd.Name() != "help" && (!isSkillCmd(cmd) || cmd.Flags().Changed(flag.Version)) {
		// Set up the secret registry before FinishRunInit constructs ru.Grips,
		// which captures the registry to resolve placeholders in source Locations.
		// Don't replace the one from initRun: the log uses its scrubber. There's
		// none if initRun wasn't called, as in tests.
		if ru.SecretRegistry == nil {
			ru.SecretRegistry = secret.NewRegistry()
		}
		ru.SecretRegistry.Register("keyring", keyring.NewStore())
		ru.SecretRegistry.Register("env", env.NewResolver())
		ru.SecretRegistry.Register("file", file.NewResolver())
		ru.SecretRegistry.Register("op", op.NewResolver())

		// The options in ctx don't include those from flags.
		initCtx := options.NewContext(ctx, options.Merge(options.FromContext(ctx), cmdOpts))
		if err = FinishRunInit(initCtx, ru); err != nil {
			return err
		}
	}

	// Completion must leave the --output file alone.
	if !completing {
		if err = initOutputFile(ctx, ru); err != nil {
			return err
		}
	}

	cmd.SetContext(ctx)

	// A --theme error is returned only after the writers exist, so that the
	// error is printed with the command's flags (--monochrome, the error
	// format) and the default theme.
	themeErr := resolveTheme(ctx, ru, cmdOpts, completing)

	var outCfg *outputConfig
	ru.Writers, outCfg = newWriters(ru, cmdOpts)
	ru.Out = outCfg.out
	ru.ErrOut = outCfg.errOut
	initShutdownNotify(cmd.Context(), ru, cmdOpts)
	if themeErr != nil {
		return themeErr
	}

	// Stamp the output's Printing with a generation timestamp, so inspect's
	// Markdown/HTML schema documents can render a "generated by sq" line.
	if outCfg.outPr != nil {
		outCfg.outPr.GeneratedAt = time.Now().UTC()
	}

	if cmdRequiresConfigLock(cmd) {
		var unlock func()
		if unlock, err = lockReloadConfig(cmd); err != nil {
			return err
		}
		ru.Cleanup.Add(unlock)
	}

	ru.UpdateSession = startUpdateSession(ctx, ru, cmd, cmdOpts, completing)
	return nil
}

// initShutdownNotify has ru.Shutdown show its messages on ru.ErrOut. The ctx has
// the progress bar, if any, which makes way for the message. If errors are in JSON,
// the messages are only logged, so that a program can still parse stderr.
func initShutdownNotify(ctx context.Context, ru *run.Run, o options.Options) {
	log := lg.FromContext(ctx)
	errOut := progress.FromContext(ctx).HideOnWriter(ru.ErrOut)
	isJSON := OptErrorFormat.Get(o) == format.JSON
	ru.Shutdown.SetNotify(func(msg string) {
		log.Info("Interrupted, but not done yet", "waiting", msg)
		if !isJSON {
			_, _ = fmt.Fprintln(errOut, msg)
		}
	})
}

// FinishRunInit finishes setting up ru.
//
// TODO: This run.Run initialization mechanism is a bit of a mess.
// There's logic in initRun, preRun, FinishRunInit, as well as testh.Helper.init.
// Surely the init logic can be consolidated.
//
// The options in ctx should include those from flags, because some of them
// determine how ru is set up, such as driver.OptJoinEngine.
func FinishRunInit(ctx context.Context, ru *run.Run) error {
	if ru.Cleanup == nil {
		ru.Cleanup = cleanup.New()
	}

	cfg, log := ru.Config, lg.FromContext(ctx)

	engines := driver.ScratchEngines{Ingest: ru.IngestEngine, Join: sqlite3.ScratchEngine{}}
	if engines.Ingest == nil {
		engines.Ingest = sqlite3.ScratchEngine{}
	}
	if driver.OptJoinEngine.Get(options.FromContext(ctx)) == driver.JoinEngineDuckDB {
		engines.Join = duckdb.ScratchEngine{}
	}

	var err error
	// The Files instance may already have been created. If not, create it.
	if ru.Files == nil {
		var cfgLock lockfile.Lockfile
		if cfgLock, err = ru.ConfigStore.Lockfile(); err != nil {
			return err
		}
		cfgLockFunc := newProgressLockFunc(
			cfgLock,
			"acquire config lock",
			config.OptConfigLockTimeout.Get(options.FromContext(ctx)),
		)

		// We use cache and temp dirs with paths based on a hash of the config's
		// location. This ensures that multiple sq instances using different
		// configs don't share the same cache/temp dir.
		sum := checksum.Sum([]byte(ru.ConfigStore.Location()))

		var tmpDir string
		if tmpDir, err = files.MakeDefaultTempDir(); err != nil {
			lg.WarnIfFuncError(log, lga.Cleanup, ru.Cleanup.Run)
			return err
		}

		ru.Files, err = files.New(
			ctx,
			ru.OptionsRegistry,
			cfgLockFunc,
			filepath.Join(tmpDir, sum),
			filepath.Join(files.DefaultCacheDir(), sum),
		)
		if err != nil {
			lg.WarnIfFuncError(log, lga.Cleanup, ru.Cleanup.Run)
			return err
		}
	}

	// Note: it's important that files.Close is invoked
	// after databases.Close (hence added to clnup first),
	// because databases could depend upon the existence of
	// files (such as a sqlite db file).
	ru.Cleanup.AddE(ru.Files.Close)

	if ru.UpdateChecker == nil {
		ru.UpdateChecker = &versioncheck.Checker{CacheDir: ru.Files.CacheDir()}
	}

	ru.DriverRegistry = driver.NewRegistry(log)
	dr := ru.DriverRegistry

	ru.Grips = driver.NewGrips(dr, ru.Files, ru.SecretRegistry, engines)
	ru.Cleanup.AddC(ru.Grips)
	ru.MDCache = mdcache.New(log, cfg.Collection, ru.Grips)
	ru.Cleanup.AddC(ru.MDCache)

	dr.AddProvider(drivertype.SQLite, &sqlite3.Provider{Log: log})
	dr.AddProvider(drivertype.Rqlite, &rqlite.Provider{Log: log, Shutdown: ru.Shutdown})
	dr.AddProvider(drivertype.DuckDB, &duckdb.Provider{Log: log})
	dr.AddProvider(drivertype.Pg, &postgres.Provider{
		Log: log, Scrubber: ru.SecretRegistry.Scrubber(), Shutdown: ru.Shutdown,
	})
	dr.AddProvider(drivertype.MSSQL, &sqlserver.Provider{
		Log: log, Scrubber: ru.SecretRegistry.Scrubber(), Shutdown: ru.Shutdown,
	})
	dr.AddProvider(drivertype.MySQL, &mysql.Provider{
		Log: log, Scrubber: ru.SecretRegistry.Scrubber(), Shutdown: ru.Shutdown,
	})
	dr.AddProvider(drivertype.ClickHouse, &clickhouse.Provider{Log: log, Scrubber: ru.SecretRegistry.Scrubber()})
	dr.AddProvider(drivertype.Oracle, &oracle.Provider{Log: log, Scrubber: ru.SecretRegistry.Scrubber()})
	dr.AddProvider(drivertype.Databricks, &databricks.Provider{Log: log})
	dr.AddProvider(drivertype.Cassandra, &cassandra.Provider{Log: log, Shutdown: ru.Shutdown})
	dr.AddProvider(drivertype.BigQuery, &bigquery.Provider{Log: log, Shutdown: ru.Shutdown})
	csvp := &csv.Provider{Log: log, Ingester: ru.Grips, Files: ru.Files}
	dr.AddProvider(drivertype.CSV, csvp)
	dr.AddProvider(drivertype.TSV, csvp)
	ru.Files.AddDriverDetectors(csv.DetectCSVOrTSV)

	jsonp := &json.Provider{Log: log, Ingester: ru.Grips, Files: ru.Files}
	dr.AddProvider(drivertype.JSON, jsonp)
	dr.AddProvider(drivertype.JSONA, jsonp)
	dr.AddProvider(drivertype.JSONL, jsonp)
	sampleSize := driver.OptIngestSampleSize.Get(cfg.Options)
	ru.Files.AddDriverDetectors(
		json.DetectJSON(sampleSize),
		json.DetectJSONA(sampleSize),
		json.DetectJSONL(sampleSize),
	)

	dr.AddProvider(drivertype.XLSX, &xlsx.Provider{Log: log, Ingester: ru.Grips, Files: ru.Files})
	ru.Files.AddDriverDetectors(xlsx.DetectXLSX)
	dr.AddProvider(drivertype.Parquet, &parquet.Provider{
		Log:      log,
		Registry: dr,
		Files:    ru.Files,
	})
	ru.Files.AddDriverDetectors(parquet.DetectParquet)
	// One day we may have more supported user driver genres.
	userDriverImporters := map[string]userdriver.IngestFunc{
		xmlud.Genre: xmlud.Ingest,
	}

	for i, udd := range cfg.Ext.UserDrivers {
		errs := userdriver.ValidateDriverDef(udd)
		if len(errs) > 0 {
			err = errz.Combine(errs...)
			err = errz.Wrapf(err, "failed validation of user driver definition [%d] {%s} from config",
				i, udd.Name)
			return err
		}

		importFn, ok := userDriverImporters[udd.Genre]
		if !ok {
			return errz.Errorf("unsupported genre {%s} for user driver {%s} specified via config",
				udd.Genre, udd.Name)
		}

		// For each user driver definition, we register a
		// distinct userdriver.Provider instance.
		udp := &userdriver.Provider{
			Log:       log,
			DriverDef: udd,
			IngestFn:  importFn,
			Ingester:  ru.Grips,
			Files:     ru.Files,
		}

		ru.DriverRegistry.AddProvider(drivertype.Type(udd.Name), udp)
		ru.Files.AddDriverDetectors(udp.Detectors()...)
	}

	for typ, p := range ru.ExtraDriverProviders {
		dr.AddProvider(typ, p)
	}

	return nil
}

// cmdMarkRequiresConfigLock marks cmd as requiring a config lock.
// Thus, before the command's RunE is invoked, the config lock
// is acquired (in preRun), and released on cleanup.
func cmdMarkRequiresConfigLock(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = make(map[string]string)
	}
	cmd.Annotations["config.lock"] = "true"
}

// cmdRequiresConfigLock returns true if cmdMarkRequiresConfigLock was
// previously invoked on cmd.
func cmdRequiresConfigLock(cmd *cobra.Command) bool {
	return cmd != nil && cmd.Annotations != nil && cmd.Annotations["config.lock"] == "true"
}

// lockReloadConfig acquires the lock for the config store, and updates the
// run (as found on cmd's context) with a fresh copy of the config, loaded
// after lock acquisition. If there's no config persisted in the store,
// the run's config is left untouched. (That run config will later be
// saved to the store, if appropriate.)
//
// The config lock should be acquired before making any changes to config.
// Timeout and progress options from ctx are honored.
// The caller is responsible for invoking the returned unlock func.
// Example usage:
//
//	if unlock, err := lockReloadConfig(cmd); err != nil {
//		return err
//	} else {
//		defer unlock()
//	}
//
// However, in practice, most commands will invoke cmdMarkRequiresConfigLock
// instead of explicitly invoking lockReloadConfig.
func lockReloadConfig(cmd *cobra.Command) (unlock func(), err error) {
	return lockReloadConfigContext(cmd.Context())
}

// lockReloadConfigContext is lockReloadConfig for the run in ctx.
func lockReloadConfigContext(ctx context.Context) (unlock func(), err error) {
	ru := run.FromContext(ctx)
	if ru.ConfigStore == nil {
		return nil, errz.New("config store is nil")
	}

	lock, err := ru.ConfigStore.Lockfile()
	if err != nil {
		return nil, errz.Wrap(err, "failed to get config lock")
	}

	lockTimeout := config.OptConfigLockTimeout.Get(options.FromContext(ctx))
	bar := progress.FromContext(ctx).NewTimeoutWaiter(
		"Acquire config lock",
		time.Now().Add(lockTimeout),
	)

	err = lock.Lock(ctx, lockTimeout)
	bar.Stop()
	if err != nil {
		return nil, config.WrapDirErr(err, filepath.Dir(lock.String()), "acquire config lock")
	}

	if ru.ConfigStore.Exists() {
		var cfg *config.Config
		if cfg, err = ru.ConfigStore.Load(ctx); err != nil {
			// An error occurred reloading config; release the lock before returning.
			if unlockErr := lock.Unlock(); unlockErr != nil {
				lg.FromContext(ctx).Warn("Failed to release config lock",
					lga.Lock, lock, lga.Err, unlockErr)
			}
			return nil, err
		}

		// Assign the newly-reloaded config to the run.
		ru.Config = cfg
	} // Else, the config doesn't currently exist on disk; no reload required.

	return func() {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			lg.FromContext(ctx).Warn("Failed to release config lock",
				lga.Lock, lock, lga.Err, unlockErr)
		}
	}, nil
}

// lockUpdateConfig acquires the config lock, reloads config, calls fn to
// change it, saves it, and releases the lock. It may replace ru.Config and
// ru.Writers.Source (but no other writer), so the caller should read them only
// after it returns.
//
// Unlike with cmdMarkRequiresConfigLock, the lock isn't held while the command
// writes output, which can be slow: --expand can resolve secrets.
func lockUpdateConfig(cmd *cobra.Command, fn func(cfg *config.Config) error) error {
	unlock, err := lockReloadConfig(cmd)
	if err != nil {
		return err
	}
	defer unlock()

	if err = refreshSourceRedaction(cmd); err != nil {
		return err
	}

	ctx := cmd.Context()
	ru := run.FromContext(ctx)
	if err = fn(ru.Config); err != nil {
		return err
	}

	return ru.ConfigStore.Save(ctx, ru.Config)
}

// newProgressLockFunc returns a new lockfile.LockFunc that acquires lock, which
// is the config lock, and displays a progress bar while doing so.
func newProgressLockFunc(lock lockfile.Lockfile, msg string, timeout time.Duration) lockfile.LockFunc {
	return func(ctx context.Context) (unlock func(), err error) {
		bar := progress.FromContext(ctx).NewTimeoutWaiter(
			msg,
			time.Now().Add(timeout),
		)
		err = lock.Lock(ctx, timeout)
		bar.Stop()
		if err != nil {
			return nil, config.WrapDirErr(err, filepath.Dir(lock.String()), msg)
		}
		return func() {
			if err = lock.Unlock(); err != nil {
				lg.FromContext(ctx).With(lga.Lock, lock, "for", msg).
					Warn("Failed to release lock", lga.Err, err)
			}
		}, nil
	}
}

// cmdMarkPlainStdout indicates that the command's stdout should
// not be decorated in any way, e.g. with color or progress bars.
// This is useful for binary output.
func cmdMarkPlainStdout(cmd *cobra.Command) {
	// FIXME: implement this in newWriters or such?
	if cmd.Annotations == nil {
		cmd.Annotations = make(map[string]string)
	}
	cmd.Annotations["stdout.plain"] = "true"
}

// cmdRequiresPlainStdout returns true if cmdMarkPlainStdout was
// previously invoked on cmd.
func cmdRequiresPlainStdout(cmd *cobra.Command) bool {
	return cmd != nil && cmd.Annotations != nil && cmd.Annotations["stdout.plain"] == "true"
}
