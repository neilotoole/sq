// Package run holds the run.Run construct, which encapsulates CLI state
// for a command execution.
package run

import (
	"context"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/versioncheck"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/mdcache"
)

type runKey struct{}

// NewContext returns ctx with ru added as a value.
func NewContext(ctx context.Context, ru *Run) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}

	return context.WithValue(ctx, runKey{}, ru)
}

// FromContext extracts the Run added to ctx via NewContext. It panics
// if no Run is present; this is a deliberate fail-fast, since every
// command path installs a Run before any code that reads it runs.
func FromContext(ctx context.Context) *Run {
	return ctx.Value(runKey{}).(*Run)
}

// Run is a container for injectable resources passed
// to all cobra exec funcs. The Close method should be invoked when
// the Run is no longer needed.
type Run struct {
	// Out is the output destination, typically a decorated writer over
	// [Run.Stdout]. This writer should generally be used for program output,
	// not [Run.Stdout].
	Out io.Writer

	// Stdout is the original stdout file descriptor, which is typically
	// the actual os.Stdout. Output should generally be written to [Run.Out]
	// except for a few rare circumstances, such as executing an external
	// program.
	Stdout io.Writer

	// ErrOut is the error output destination, typically a decorated writer
	// over [Run.Stderr]. This writer should generally be used for error output,
	// not [Run.Stderr].
	ErrOut io.Writer

	// Stderr is the original stderr file descriptor, which is typically
	// the actual os.Stderr. Error output should generally be written to
	// [Run.ErrOut] except for a few rare circumstances, such as executing an
	// external program.
	Stderr io.Writer

	// ConfigStore manages config persistence.
	ConfigStore config.Store

	// OutputFile is the file that Stdout writes to if --output is set, or else
	// nil. It isn't closed by [Run.Close]: once the run is closed, the CLI
	// either commits or discards it.
	OutputFile *ioz.OutputFile

	// Stdin typically is os.Stdin, but can be changed for testing.
	Stdin *os.File

	// Cmd is the command instance provided by cobra for
	// the currently executing command. This field will
	// be set before the command's runFunc is invoked.
	Cmd *cobra.Command

	// Config is the run's config.
	Config *config.Config

	// OptionsRegistry is a registry of CLI options.Opt instances.
	OptionsRegistry *options.Registry

	// DriverRegistry is a registry of driver implementations.
	DriverRegistry *driver.Registry

	// ExtraDriverProviders holds driver providers, by driver type, that
	// cli.FinishRunInit registers with DriverRegistry after the built-in
	// providers. sq itself never sets it: tests use it to add a fake driver.
	// A provider added to DriverRegistry directly would be dropped, because
	// the command's pre-run rebuilds the registry.
	ExtraDriverProviders map[drivertype.Type]driver.Provider

	// IngestEngine is the engine of each scratch DB that sq ingests a document
	// into. If nil, cli.FinishRunInit uses SQLite. sq itself never sets it: tests
	// use it to have sq use DuckDB. The ingest cache still expects SQLite, so with
	// another database, a run can't use a document source that an earlier run
	// cached. See driver.OptJoinEngine for the engine that executes joins.
	IngestEngine driver.ScratchEngine

	// SecretRegistry resolves ${scheme:path} placeholders in source Locations
	// at connect time, and holds the secrets to mask in errors and the log. It's
	// created by initRun, and preRun registers the resolvers.
	SecretRegistry *secret.Registry

	// Shutdown lets a driver ask for more time if the user interrupts sq. It's
	// nil if nothing handles interrupts, as in tests.
	Shutdown *shutdown.Grace

	// Files manages file access.
	Files *files.Files

	// UpdateChecker looks up the latest sq release. If nil, cli.FinishRunInit
	// sets a checker that caches in the Files cache dir. Tests set one with a
	// fake fetch, so that no test reaches the network.
	UpdateChecker *versioncheck.Checker

	// UpdateSession is the background version check for this command, or nil
	// if the command doesn't check.
	UpdateSession *versioncheck.Session

	// Grips mediates access to driver.Grip instances.
	Grips *driver.Grips

	// MDCache caches source metadata.
	MDCache *mdcache.Cache

	// Writers holds the various writer types that
	// the CLI uses to print output.
	Writers *output.Writers

	// Theme is the color theme resolved for this run: the theme named by
	// the theme option or --theme flag, resolved for the terminal's
	// background and color depth. It's set by preRun before the writers are
	// created; if nil, the writers use the built-in default theme.
	Theme *theme.Palette

	// ThemeBackground is the result of terminal background detection for
	// this run, if it ran. It's for the theme browser, and for diagnostics,
	// such as "sq config theme ls".
	ThemeBackground *termz.Background

	// Cleanup holds cleanup functions, except log closing, which
	// is held by LogCloser.
	Cleanup *cleanup.Cleanup

	// LogCloser contains any log-closing action (such as closing
	// a log file). It may be nil. Execution of this function
	// should be more-or-less the final cleanup action performed by the CLI,
	// and absolutely must happen after all other cleanup actions.
	LogCloser func() error

	// Args is the arg slice supplied by cobra for
	// the currently executing command. This field will
	// be set before the command's runFunc is invoked.
	Args []string

	// DataWritten is set once the command has changed data in a source, and is about to
	// say so. If the user interrupted sq, its --output file is gone by then, so the error
	// must not suggest that nothing was saved.
	DataWritten bool
}

// Close should be invoked to dispose of any open resources
// held by ru. If an error occurs during Close and ru.Log
// is not nil, that error is logged at WARN level before
// being returned. Note that Run.LogCloser must be invoked separately.
func (ru *Run) Close() error {
	if ru == nil {
		return nil
	}

	lg.From(ru.Cmd).Debug("Closing run")
	return errz.Wrap(ru.Cleanup.Run(), "close run")
}

// DB is a convenience method that gets the sqlz.DB and driver.SQLDriver
// for src, opened in the given access mode.
func (ru *Run) DB(ctx context.Context, src *source.Source, mode driver.AccessMode) (sqlz.DB, driver.SQLDriver, error) {
	grip, err := ru.Grips.Open(ctx, src, mode)
	if err != nil {
		return nil, nil, err
	}
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, nil, err
	}

	return db, grip.SQLDriver(), nil
}

// NewQueryContext returns a *libsq.QueryContext constructed from ru.
func NewQueryContext(ru *Run, args map[string]any) *libsq.QueryContext {
	return &libsq.QueryContext{
		Collection: ru.Config.Collection,
		Grips:      ru.Grips,
		Args:       args,
	}
}
