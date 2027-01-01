package cli

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func newInspectCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:  "inspect [@HANDLE|@HANDLE.TABLE|.TABLE]",
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: (&handleTableCompleter{
			max: 1,
		}).complete,
		RunE:  execInspect,
		Short: "Inspect data source schema and stats",
		Long: `Inspect a data source, table or view. With no target, sq inspects piped
input if present, otherwise the active source. Use @HANDLE.TABLE for a
table in a particular source or .TABLE for a table in the active source.

By default, source inspection includes tables and views. This can take
time for large schemas. To limit the output, choose one of these flags
when inspecting a source.

  --overview   Skip detailed metadata for each table and view.
  --dbprops    Show only the database properties.
  --catalogs   List the catalogs available through the source.
  --schemata   List the schemas in the source's active catalog.

In JSON and YAML, -v (--verbose) adds db_properties when available.
Use --overview -v to see the database version and settings together.
SQLite and rqlite settings can include a table_list pragma that lists
tables and views. In text output, -v shows more detail.

Use --jsonschema to preview the JSON output structure without connecting
to the source. The source need not exist.

Both --markdown and --html include a Mermaid entity-relationship diagram.
Use --html with --output to save a standalone page.`,
		Example: `  # Inspect active data source.
  $ sq inspect

  # Inspect @pg1 data source.
  $ sq inspect @pg1

  # Inspect @pg1 data source, showing verbose output.
  $ sq inspect -v @pg1

  # Show output in JSON (useful for piping to jq).
  $ sq inspect --json @pg1

  # Show the JSON Schema for the overview without connecting to @pg1.
  $ sq inspect @pg1 --overview --jsonschema

  # Show the JSON Schema for table metadata.
  $ sq inspect @pg1.actor --jsonschema

  # Show output in YAML.
  $ sq inspect --yaml @pg1

  # Show output as a Markdown schema doc with a Mermaid ER diagram.
  $ sq inspect --markdown @pg1

  # Show output as a standalone HTML schema doc with a Mermaid ER diagram.
  $ sq inspect --html @pg1

  # Write the HTML schema doc to a file instead of stdout.
  $ sq inspect --html @pg1 -o pg1-schema.html

  # Show source metadata without per-table details.
  $ sq inspect @pg1 --overview

  # Include the database settings in the overview (YAML or JSON).
  $ sq inspect @pg1 --overview -v --yaml

  # Show just the database settings.
  $ sq inspect @pg1 --dbprops --yaml

  # List the schemas in @pg1.
  $ sq inspect --schemata @pg1

  # List the catalogs in @pg1.
  $ sq inspect --catalogs @pg1

  # Inspect table "actor" in @pg1 data source.
  $ sq inspect @pg1.actor

  # Inspect "actor" in active data source.
  $ sq inspect .actor

  # Inspect a non-default schema in source @my1.
  $ sq inspect @my1 --src.schema information_schema

  # Inspect piped data.
  $ cat data.xlsx | sq inspect`,
	}

	addOptionFlag(cmd.Flags(), OptFormat)
	// Only suggest the formats inspect actually implements a metadata writer
	// for; any other format falls back to text output (see newWriters), so
	// offering e.g. csv/xlsx/xml here would imply support that doesn't exist.
	setFlagSupportedValues(cmd, OptFormat.Flag().Name,
		format.Text.String(),
		format.JSON.String(),
		format.YAML.String(),
		format.Markdown.String(),
		format.HTML.String(),
		format.MermaidERD.String(),
		format.SVGERD.String(),
		format.PNGERD.String(),
	)
	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	schemas.add(cmd, inspectContracts, inspectSchemaMode)
	schemas.describe(cmd, inspectArguments(), inspectModes()...)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	// Override the generic flag usage: for inspect these emit a schema
	// document (with a Mermaid ER diagram), not a Markdown/HTML data table.
	cmd.Flags().Bool(flag.Markdown, false, "Output a Markdown schema document")
	cmd.Flags().Bool(flag.HTML, false, "Output a standalone HTML schema document")
	// Modifier for --html / -f=html: inline assets (Mermaid.js) for offline use.
	addOptionFlag(cmd.Flags(), OptHTMLEmbedAssets)

	cmd.Flags().BoolP(flag.InspectOverview, flag.InspectOverviewShort, false, flag.InspectOverviewUsage)
	cmd.Flags().BoolP(flag.InspectDBProps, flag.InspectDBPropsShort, false, flag.InspectDBPropsUsage)
	cmd.Flags().BoolP(flag.InspectCatalogs, flag.InspectCatalogsShort, false, flag.InspectCatalogsUsage)
	cmd.Flags().BoolP(flag.InspectSchemata, flag.InspectSchemataShort, false, flag.InspectSchemataUsage)

	setFlagDescription(cmd, OptFormat.Flag().Name, "Choose a format for metadata or a schema diagram.")
	setFlagDescription(cmd, flag.InspectOverview, "Omit the top-level tables, table_count and view_count fields. "+
		"Use --overview -v with JSON or YAML to include db_properties when available.")
	setFlagDescription(cmd, flag.InspectDBProps, "Return the underlying database's driver-specific properties.")
	setFlagDescription(cmd, flag.InspectCatalogs, "List the catalogs available through the source.")
	setFlagDescription(cmd, flag.InspectSchemata, "List the database schemas in the active catalog.")
	cmd.MarkFlagsMutuallyExclusive(inspectModeFlags()...)

	cmd.Flags().String(flag.ActiveSchema, "", flag.ActiveSchemaUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.ActiveSchema,
		activeSchemaCompleter{getActiveSourceViaArgs}.complete))

	// The driver flag can be used if data is piped to sq over stdin.
	cmd.Flags().String(flag.IngestDriver, "", flag.IngestDriverUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.IngestDriver, completeIngestDriverType))
	// The ingest flags the query commands take, so that piped data that
	// needs one, such as a semicolon-delimited CSV, can be inspected as it's
	// queried (#1709).
	addOptionFlag(cmd.Flags(), driver.OptIngestHeader)
	addOptionFlag(cmd.Flags(), csv.OptDelim)
	panicOn(cmd.RegisterFlagCompletionFunc(csv.OptDelim.Key(), completeStrings(csv.NamedDelims()...)))
	addOptionFlag(cmd.Flags(), csv.OptEmptyAsNull)
	addOptionFlag(cmd.Flags(), driver.OptIngestCache)
	addOptionFlag(cmd.Flags(), csv.OptTextColumns)

	cmd.Flags().StringP(flag.FileOutput, flag.FileOutputShort, "", flag.FileOutputUsage)

	cmd.Flags().StringP(flag.Input, flag.InputShort, "", flag.InputUsage)
	panicOn(cmd.Flags().MarkHidden(flag.Input)) // Hide for now; this is mostly used for testing.
	return cmd
}

// inspectRequest captures the output mode before any source is resolved.
type inspectRequest struct {
	handle string
	table  string
	mode   string
}

const (
	inspectSource = "source"
	inspectTable  = "table"
)

func inspectArguments() []helpArgument {
	return []helpArgument{{
		Name: "target", Description: "Source or table to inspect. Omit for piped input or the active source.",
		Forms: []argumentForm{
			{Name: inspectSource, Syntax: "@HANDLE", Description: "Inspect a source."},
			{Name: inspectTable, Syntax: "@HANDLE.TABLE", Description: "Inspect a table in the named source."},
			{Name: inspectTable, Syntax: ".TABLE", Description: "Inspect a table in the active source."},
		},
	}}
}

func inspectModes() []modeMetadata {
	modes := []modeMetadata{{name: inspectSource, argument: inspectSource}, {name: inspectTable, argument: inspectTable}}
	for _, name := range []string{flag.InspectOverview, flag.InspectDBProps, flag.InspectCatalogs, flag.InspectSchemata} {
		modes = append(modes, modeMetadata{name: name, argument: inspectSource, flag: name})
	}
	return modes
}

func inspectModeFlags() []string {
	var names []string
	for _, m := range inspectModes() {
		if m.flag != "" {
			names = append(names, m.flag)
		}
	}
	return names
}

func inspectSchemaMode(cmd *cobra.Command, args []string) (string, error) {
	req, err := parseInspectRequest(cmd, args)
	return req.mode, err
}

// parseInspectRequest is shared by execution and --jsonschema. Cobra checks
// argument count and mutual exclusion before either path calls it.
func parseInspectRequest(cmd *cobra.Command, args []string) (inspectRequest, error) {
	req := inspectRequest{mode: inspectSource}
	if len(args) != 0 {
		var err error
		req.handle, req.table, err = source.ParseTableHandle(args[0])
		if err != nil {
			return inspectRequest{}, errz.Wrap(err, "invalid input")
		}
		if req.table != "" {
			req.mode = inspectTable
		}
	}

	for _, m := range inspectModes() {
		if m.flag == "" || !cmdFlagChanged(cmd, m.flag) {
			continue
		}
		if m.argument != req.mode {
			return inspectRequest{}, errz.Errorf("flag --%s is not valid when inspecting a table", m.flag)
		}
		if cmdFlagIsSetTrue(cmd, m.flag) {
			req.mode = m.name
		}
		break
	}
	return req, nil
}

func execInspect(cmd *cobra.Command, args []string) error {
	// inspect is wholly read-only; every open it performs passes the mode
	// as an explicit argument.
	ctx := cmd.Context()
	ru, log := run.FromContext(ctx), lg.FromContext(ctx)

	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}
	fm := getFormat(cmd, o)
	if err = errBinaryFormatToTerminal(
		fm,
		cmdFlagChanged(cmd, flag.FileOutput),
		termz.IsTerminal(ru.Stdout),
	); err != nil {
		return err
	}

	req, err := parseInspectRequest(cmd, args)
	if err != nil {
		return err
	}
	src, err := req.resolveSource(ctx, ru)
	if err != nil {
		return err
	}

	// Handle flag.ActiveSchema (--src.schema=SCHEMA). This func will mutate
	// src's Catalog and Schema fields if appropriate.
	var srcModified bool
	if srcModified, err = processFlagActiveSchema(cmd, src); err != nil {
		return err
	}

	if err = applySourceOptions(cmd, src); err != nil {
		return err
	}

	if srcModified {
		if err = verifySourceCatalogSchema(ctx, ru, src, driver.ModeReadOnly); err != nil {
			return err
		}
	}

	grip, err := ru.Grips.Open(ctx, src, driver.ModeReadOnly)
	if err != nil {
		return errz.Wrapf(err, "failed to inspect %s", src.Handle)
	}

	switch req.mode {
	case inspectTable:
		var tblMeta *metadata.Table
		tblMeta, err = grip.TableMetadata(ctx, req.table, driver.MetadataOpts{})
		if err != nil {
			return err
		}

		bar := newDrawBar(ctx, fm)
		err = ru.Writers.Metadata.TableMetadata(tblMeta)
		bar.Stop()
		if tblMeta.Error != "" {
			// The output has what's known about the table, but the table
			// itself couldn't be read, so the command fails. That takes
			// precedence over a writer error, which may be a consequence: a
			// diagram has nothing to draw for a table without columns.
			if err != nil {
				log.Warn("Failed to write metadata of unreadable table", lga.Table, tblMeta.Name, lga.Err, err)
			}
			return errz.Errorf("failed to read %s.%s: %s", src.Handle, tblMeta.Name, tblMeta.Error)
		}
		return err
	case flag.InspectCatalogs:
		var db *sql.DB
		if db, err = grip.DB(ctx); err != nil {
			return err
		}
		var catalogs []string
		if catalogs, err = grip.SQLDriver().ListCatalogs(ctx, db); err != nil {
			return err
		}

		var currentCatalog string
		if len(catalogs) > 0 {
			currentCatalog = catalogs[0]
		}

		slices.Sort(catalogs)
		return ru.Writers.Metadata.Catalogs(currentCatalog, catalogs)
	case flag.InspectSchemata:
		var db *sql.DB
		if db, err = grip.DB(ctx); err != nil {
			return err
		}
		var schemas []*metadata.Schema
		if schemas, err = grip.SQLDriver().ListSchemaMetadata(ctx, db); err != nil {
			return err
		}

		var currentSchema string
		if src.Schema == "" {
			currentSchema, err = grip.SQLDriver().CurrentSchema(ctx, db)
		} else {
			// Some drivers don't apply the override to the connection, so
			// CurrentSchema can return another schema. Use the schema that
			// source inspect reports, which has the catalog's spelling.
			var srcMeta *metadata.Source
			if srcMeta, err = grip.SourceMetadata(ctx, true, driver.MetadataOpts{SkipRowCounts: true}); err == nil {
				currentSchema = srcMeta.Schema
			}
		}
		if err != nil {
			return err
		}

		return ru.Writers.Metadata.Schemata(currentSchema, schemas)
	case flag.InspectDBProps:
		var db *sql.DB
		if db, err = grip.DB(ctx); err != nil {
			return err
		}
		defer lg.WarnIfCloseError(log, lgm.CloseDB, db)
		var props map[string]any
		if props, err = grip.SQLDriver().DBProperties(ctx, db); err != nil {
			return err
		}

		return ru.Writers.Metadata.DBProperties(props)
	}

	return writeSourceMetadata(ctx, ru, src, grip, fm, req.mode == flag.InspectOverview)
}

// writeSourceMetadata writes the full source or overview for sq inspect.
// Only verbose JSON and YAML include database properties.
func writeSourceMetadata(ctx context.Context, ru *run.Run, src *source.Source, grip driver.Grip,
	fm format.Format, overviewOnly bool,
) error {
	var properties map[string]any
	if OptVerbose.Get(src.Options) && isFormat(fm, format.JSON, format.YAML) {
		// Read settings before metadata queries can change session state. SQLite,
		// for example, registers some pragma modules on their first use.
		db, err := grip.DB(ctx)
		if err != nil {
			return errz.Wrapf(err, "failed to read %s database properties", src.Handle)
		}
		if properties, err = grip.SQLDriver().DBProperties(ctx, db); err != nil {
			return errz.Wrapf(err, "failed to read %s database properties", src.Handle)
		}
	}

	srcMeta, err := grip.SourceMetadata(ctx, overviewOnly, driver.MetadataOpts{})
	if err != nil {
		return errz.Wrapf(err, "failed to read %s source metadata", src.Handle)
	}

	// Reset srcMeta.Location to the stored (template) location for
	// display. Drivers populate srcMeta.Location from the grip's stored
	// src, which doOpen always replaces with the resolver-expanded
	// clone; without this override, sq inspect would always show the
	// resolved value, leaking placeholder targets. The writer layer's
	// expand decorator (see expand_writer.go) then applies --expand
	// expansion centrally, so the displayed value is the stored
	// template by default, or the expanded value when --expand is set.
	// The decorator skips a location that's already resolved, such as that
	// of a stdin source.
	srcMeta.Location = src.Location
	srcMeta.DBProperties = properties

	bar := newDrawBar(ctx, fm)
	err = ru.Writers.Metadata.SourceMetadata(srcMeta, !overviewOnly)
	bar.Stop()
	// Write the warnings even if the writer failed: a diagram has nothing to
	// draw if no table could be read, and the warnings say why.
	writeTableWarnings(ru, src.Handle, srcMeta.Tables)
	return err
}

// newDrawBar returns a progress bar for writing metadata in format fm. Drawing an
// image of a big schema can take many seconds. The other formats are fast, so for
// those, the bar does nothing.
func newDrawBar(ctx context.Context, fm format.Format) progress.Bar {
	var prog *progress.Progress
	if isFormat(fm, format.PNGERD, format.SVGERD) {
		prog = progress.FromContext(ctx)
	}
	return prog.NewWaiter("Draw diagram", progress.OptMemUsage)
}

// writeTableWarnings writes a warning to stderr for each table in tbls that
// couldn't be read (see [metadata.Table.Error]).
func writeTableWarnings(ru *run.Run, handle string, tbls []*metadata.Table) {
	for _, tbl := range tbls {
		if tbl.Error != "" {
			_, _ = fmt.Fprintf(ru.ErrOut, "sq: warning: failed to read %s.%s: %s\n",
				handle, stringz.Printable(tbl.Name), stringz.Printable(tbl.Error))
		}
	}
}

// errBinaryFormatToTerminal returns a guard error when fm is a binary image
// format (png-erd) bound for a terminal without a file target: writing PNG
// bytes to a TTY would corrupt the terminal. It returns nil for any other
// format, when a file output target (-o/--output) is set, or when stdout is
// not a terminal (a pipe, redirect, or file). svg-erd is plain-text image
// markup and needs no such guard.
func errBinaryFormatToTerminal(fm format.Format, fileOutputSet, stdoutIsTerminal bool) error {
	if fm != format.PNGERD || fileOutputSet || !stdoutIsTerminal {
		return nil
	}
	return errz.Errorf(
		"%s is a binary image format and would corrupt the terminal; "+
			"write it to a file with -o/--output (e.g. -o schema.png)", format.PNGERD,
	)
}

// resolveSource looks up the handle, active source or piped input for execution.
func (req inspectRequest) resolveSource(ctx context.Context, ru *run.Run) (*source.Source, error) {
	coll := ru.Config.Collection

	// Piped data is the @stdin source, and the active source, as for the
	// query command, when the target can refer to it: no argument, a table in
	// the active source (.TABLE), @stdin or @active. A target that names
	// another source, such as @sakila or @sakila.actor, doesn't read stdin, so
	// sq inspect works in a shell loop that pipes in its own input. See #1709.
	if req.handle == "" || req.handle == source.StdinHandle || req.handle == source.ActiveHandle {
		stdinSrc, err := checkStdinSource(ctx, ru)
		if err != nil {
			return nil, err
		}
		if stdinSrc != nil {
			if err = coll.Add(stdinSrc); err != nil {
				return nil, err
			}
			// Set the stdin pipe data source as the active source,
			// as it's commonly the only data source the user is acting upon.
			if _, err = coll.SetActive(stdinSrc.Handle, false); err != nil {
				return nil, err
			}
		}
	}

	// An argument such as @sakila or @sakila.actor names the source; one such
	// as .actor uses the active source, which is @stdin when data is piped in.
	if req.handle != "" {
		return coll.Get(req.handle)
	}

	src := coll.Active()
	if src == nil {
		return nil, errz.New("no data source specified and no active data source")
	}
	return src, nil
}
