package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/explore"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

func newExploreCmd(reg commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:  "explore [@HANDLE|@HANDLE.TABLE|.TABLE]",
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: (&handleTableCompleter{
			max: 1, address: explore.Address,
		}).complete,
		RunE:  execExplore,
		Short: "EARLY BETA: Interactively explore data sources",
		Long: `EARLY BETA: Browse sources, tables and columns in the terminal.

Expect bugs and incomplete features. Keyboard shortcuts, flags and
behavior may change between releases. Please report bugs at
https://github.com/neilotoole/sq/issues/new/choose

Start on the active source, or give @HANDLE to open its tables directly.
Use @HANDLE.TABLE or .TABLE to start on a specific table.
Double-quote unusual table names, as in '@sakila."odd name"'.

The browser needs at least 60 columns and 12 rows. For more room to
preview data, use 80 columns or more.

Move with the arrow keys or h/j/k/l. Press enter to browse a source or
expand a table or group, / to filter, and r to preview rows. Press esc
inside a table group to collapse it. Press f to list foreign keys,
enter to follow one, and b to return. Press ? for all keys or q to
quit. Browsing leaves the active source unchanged.

The browser needs an interactive terminal. In scripts, use "sq inspect"
instead.`,
		Example: `  # Browse sources.
  $ sq explore

  # Open the actor table.
  $ sq explore @sakila.actor`,
	}

	cmd.Flags().Int(flag.ExplorePreviewRows, 100, flag.ExplorePreviewRowsUsage)
	cmd.Flags().String(flag.ActiveSchema, "", flag.ActiveSchemaUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.ActiveSchema,
		activeSchemaCompleter{getSchemaTargetViaQuery}.complete))
	reg.describe(cmd, []helpArgument{{
		Name: "target", Description: "Source or table to explore. Omit for the active source.",
		Forms: []argumentForm{
			{Name: "source", Syntax: "@HANDLE", Description: "Browse a source."},
			{Name: "table", Syntax: "@HANDLE.TABLE", Description: "Select a table in the named source."},
			{Name: "table", Syntax: ".TABLE", Description: "Select a table in the active source."},
		},
	}})
	return cmd
}

// The explore browser's terminal check, and the browser itself. Tests replace
// them, since go test has no terminal.
var (
	exploreIsTerminal = termz.IsTerminal
	exploreRun        = explore.Run
)

func execExplore(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	// Check this first, before reading stdin or connecting to a source.
	if err := checkExploreTerminal(ru); err != nil {
		return err
	}

	var req inspectRequest
	if len(args) != 0 {
		var err error
		req.handle, req.table, err = explore.ParseAddress(args[0])
		if err != nil {
			return errz.Wrap(err, "invalid input")
		}
	}
	src, err := req.resolveSource(ctx, ru)
	if err != nil {
		return err
	}

	modified, err := processFlagActiveSchema(cmd, src)
	if err != nil {
		return err
	}
	// The user can move to any source without leaving the browser.
	if err = applyCollectionOptions(cmd, ru.Config.Collection); err != nil {
		return err
	}

	if modified {
		if err = verifySourceCatalogSchema(ctx, ru, src, driver.ModeReadOnly); err != nil {
			return err
		}
	}

	previewRows, _ := cmd.Flags().GetInt(flag.ExplorePreviewRows)

	if previewRows < 1 {
		return errz.New("--preview-rows must be positive")
	}

	// Collection.Sources returns config-file (insertion) order; sort by
	// handle to match sq ls. The slice is a copy, safe to sort in place.
	sources := ru.Config.Collection.Sources()
	source.Sort(sources)

	cfg := explore.Config{
		Sources:       sources,
		FocusedSrc:    src,
		FocusedTable:  req.table,
		Active:        ru.Config.Collection.Active(),
		OpenTables:    len(args) > 0,
		Pr:            ru.Writers.PrOut,
		PreviewRows:   previewRows,
		Progress:      progressEnabled(src.Options),
		ProgressDelay: OptProgressDelay.Get(src.Options),
	}

	// The TUI draws its own progress indicator. Keep the metadata and
	// ingest workers from writing progress bars over the alternate screen.
	if prog := progress.FromContext(ctx); prog != nil {
		prog.Stop()
		ctx = progress.NewContext(ctx, nil)
	}

	return exploreRun(ctx, ru, cfg, ru.Stdin, ru.Stdout)
}

// checkExploreTerminal returns an error if the browser can't run: it needs a
// terminal for both input and output.
func checkExploreTerminal(ru *run.Run) error {
	switch {
	case !exploreIsTerminal(ru.Stdout):
		return errz.New("explore: stdout isn't a terminal")
	case ru.Stdin == nil || !exploreIsTerminal(ru.Stdin):
		return errz.New("explore: stdin isn't a terminal")
	}
	return nil
}
