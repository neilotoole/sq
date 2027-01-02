package cli

import (
	"io"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/diff"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/csvw"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

var OptDiffNumLines = options.NewInt(
	"diff.lines",
	&options.Flag{Name: "unified", Short: 'U'},
	3,
	nil,
	"Generate diffs with <n> lines of context",
	`Generate diffs with <n> lines of context, where n >= 0.`,
	options.TagOutput,
)

var OptDiffStopAfter = options.NewInt(
	"diff.stop",
	&options.Flag{Name: "stop", Short: 'n'},
	3,
	nil,
	"Stop after <n> differences",
	`Stop after <n> differences are found. If n <= 0, no limit is applied.`,
	options.TagOutput,
)

var OptDiffHunkMaxSize = options.NewInt(
	"diff.max-hunk-size",
	nil,
	5000,
	nil,
	"Maximum size of individual diff hunks",
	`Maximum size of individual diff hunks. A hunk is a segment of a diff that
contains differing lines, as well as non-differing context lines before and
after the difference. A hunk must be loaded into memory in its entirety; this
setting prevents excessive memory usage. If a hunk would exceed this limit, it
is split into multiple hunks; this still produces a well-formed diff.`,
	options.TagOutput,
)

var OptDiffDataFormat = format.NewOpt(
	"diff.data.format",
	&options.Flag{Name: "format", Short: 'f'},
	format.Text,
	// No validFn here: this opt shares the "format" flag name with OptFormat
	// (see output.go), so getOptionsFromFlags populates it on every command
	// that has a --format flag. A validFn would therefore reject --format
	// values globally, not just for diff — e.g. blocking
	// "sq inspect --format=mermaid-erd". Diff validates its own format against
	// diffFormats in getDiffRecordWriter instead.
	nil,
	"Output format (json, csv…) when comparing data",
	`Specify the output format to use when comparing table data.

Available formats:

  text, vertical,
  csv, tsv,
  json, jsona, jsonl,
  markdown, html, xml, yaml`,
)

// diffFormats contains fewer formats than those in format.All.
// That's because some of them are not text-based, e.g. XLSX,
// and thus cause trouble with the text/line-based diff functionality.
var diffFormats = []format.Format{
	format.Text, format.Vertical, format.CSV, format.TSV,
	format.JSON, format.JSONA, format.JSONL,
	format.Markdown, format.HTML, format.XML, format.YAML,
}

var allDiffModeFlags = []string{
	flag.DiffAll,
	flag.DiffOverview,
	flag.DiffSchema,
	flag.DiffDBProps,
	flag.DiffRowCount,
	flag.DiffData,
}

func newDiffCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "diff @HANDLE1[.TABLE] @HANDLE2[.TABLE] [--data]",
		Short: "BETA: Compare sources, or tables",
		Long: `BETA: Compare metadata, or row data, of sources and tables.

CAUTION: This feature is in beta testing. Please report any issues:

  https://github.com/neilotoole/sq/issues/new/choose

When comparing sources ("source diff"), the default behavior is to diff the
source overview, schema, and table row counts. Table row data is not compared.

When comparing tables ("table diff"), the default is to diff table schema and
row counts. Table row data is not compared.

Use flags to specify the modes you want to compare. The available modes are:

  --overview   source metadata, without schema (source diff only)
  --dbprops    database/server properties (source diff only)
  --schema     schema structure, for database or individual table
  --counts     row count of each table
  --data       row data values
  --all        all of the above

Flag --data diffs the values of each row in the compared tables, until the stop
limit is reached. Use the --stop (-n) flag or the diff.stop config option to
specify the stop limit. The default is 3.

Use --format with --data to specify the format to render the diff records.
Line-based formats (e.g. "text" or "jsonl") are often the most ergonomic,
although "vertical" or "yaml" may be preferable for comparing column values. The
available formats are:

  text, vertical,
  csv, tsv,
  json, jsona, jsonl,
  markdown, html, xml, yaml

The default format can be changed via:

  $ sq config set diff.data.format FORMAT

The --format flag only applies with data diffs (--data). Metadata diffs are
always output in YAML.

Flags --overview and --dbprops are not valid for table diffs.

Some row counts are unknown, such as those of Cassandra tables. With --schema,
unknown counts are left out. If you use --counts without --schema, they are an
error. The other differences are still printed, unless something else fails.

Flag --unified (-U) controls the number of lines to show surrounding a diff.
The default (3) can be changed via:

  $ sq config set diff.lines N

Exit status is 0 if inputs are the same, 1 if different, 2 on any error.`,
		Args: cobra.ExactArgs(2),
		ValidArgsFunction: (&handleTableCompleter{
			handleRequired: true,
			max:            2,
		}).complete,
		RunE: execDiff,
		Example: `  Metadata diff
  -------------

  # Diff sources (compare default elements).
  $ sq diff @prod/sakila @staging/sakila

  # As above, but show 7 lines surrounding each diff.
  $ sq diff @prod/sakila @staging/sakila -U7

  # Diff sources, but only compare source overview.
  $ sq diff @prod/sakila @staging/sakila --overview

  # Diff sources, but only DB properties.
  $ sq diff @prod/sakila @staging/sakila --dbprops

  # Compare source overview, and DB properties.
  $ sq diff @prod/sakila @staging/sakila -OB

  # Diff sources, but only compare schema.
  $ sq diff @prod/sakila @staging/sakila --schema

  # Compare only the row count of each table.
  $ sq diff @prod/sakila @staging/sakila --counts

  # Compare schema table structure, and row counts.
  $ sq diff @prod/sakila @staging/sakila -SN

  # Compare everything, including table data. Caution: can be slow.
  $ sq diff @prod/sakila @staging/sakila --all

  # Compare metadata of actor table in prod vs staging.
  $ sq diff @prod/sakila.actor @staging/sakila.actor

  Row data diff
  -------------

  # Compare data in the actor tables, stopping at the first difference.
  $ sq diff @prod/sakila.actor @staging/sakila.actor --data --stop 1

  # Compare data in the actor tables, but output in JSONL.
  $ sq diff @prod/sakila.actor @staging/sakila.actor --data --format jsonl

  # Compare data in all tables and views. Caution: may be slow.
  $ sq diff @prod/sakila @staging/sakila --data --stop 0`,
	}

	addOptionFlag(cmd.Flags(), OptDiffNumLines)
	addOptionFlag(cmd.Flags(), OptDiffStopAfter)
	addOptionFlag(cmd.Flags(), OptDiffDataFormat)

	cmd.Flags().BoolP(flag.DiffOverview, flag.DiffOverviewShort, false, flag.DiffOverviewUsage)
	cmd.Flags().BoolP(flag.DiffDBProps, flag.DiffDBPropsShort, false, flag.DiffDBPropsUsage)
	cmd.Flags().BoolP(flag.DiffSchema, flag.DiffSchemaShort, false, flag.DiffSchemaUsage)
	cmd.Flags().BoolP(flag.DiffRowCount, flag.DiffRowCountShort, false, flag.DiffRowCountUsage)
	cmd.Flags().BoolP(flag.DiffData, flag.DiffDataShort, false, flag.DiffDataUsage)
	cmd.Flags().BoolP(flag.DiffAll, flag.DiffAllShort, false, flag.DiffAllUsage)

	// If flag.DiffAll is provided, no other diff elements flag can be provided.
	nonAllFlags := lo.Drop(allDiffModeFlags, 0)
	for i := range nonAllFlags {
		cmd.MarkFlagsMutuallyExclusive(flag.DiffAll, nonAllFlags[i])
	}

	setFlagSupportedValues(cmd, OptDiffDataFormat.Flag().Name, stringz.Strings(diffFormats)...)

	addOptionFlag(cmd.Flags(), driver.OptIngestCache)
	return cmd
}

// execDiff compares sources or tables.
func execDiff(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	handle1, table1, err := source.ParseTableHandle(args[0])
	if err != nil {
		return errz.Wrapf(err, "invalid input (1st arg): %s", source.RedactArg(args[0]))
	}

	handle2, table2, err := source.ParseTableHandle(args[1])
	if err != nil {
		return errz.Wrapf(err, "invalid input (2nd arg): %s", source.RedactArg(args[1]))
	}

	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}

	src1, err := ru.Config.Collection.Get(handle1)
	if err != nil {
		return err
	}
	src2, err := ru.Config.Collection.Get(handle2)
	if err != nil {
		return err
	}
	if err = applySourceOptions(cmd, src1); err != nil {
		return err
	}
	if err = applySourceOptions(cmd, src2); err != nil {
		return err
	}

	numLines := OptDiffNumLines.Get(o)
	if numLines < 0 {
		return errz.Errorf("number of lines to show must be >= 0")
	}

	pr := getDiffPrinting(ru.Writers.PrOut, o)
	diffCfg := &diff.Config{
		Run:         ru,
		Lines:       numLines,
		StopAfter:   OptDiffStopAfter.Get(o),
		HunkMaxSize: OptDiffHunkMaxSize.Get(o),
		Printing:    pr,
		Colors:      ru.Writers.PrOut.Diff.Clone(),
		Concurrency: tuning.OptErrgroupLimit.Get(options.FromContext(ctx)),
	}

	if diffCfg.RecordHunkWriter, err = getDiffRecordWriter(
		OptDiffDataFormat.Get(o),
		pr,
		numLines,
		o,
	); err != nil {
		return err
	}

	var foundDiffs bool
	switch {
	case table1 == "" && table2 == "":
		if diffCfg.Modes, err = getDiffSourceModes(cmd); err != nil {
			return err
		}
		foundDiffs, err = diff.ExecSourceDiff(ctx, diffCfg, src1, src2)
	case table1 == "" || table2 == "":
		return errz.Errorf("invalid args: both must be either @HANDLE or @HANDLE.TABLE")
	default:
		if diffCfg.Modes, err = getDiffTableModes(cmd); err != nil {
			return err
		}
		foundDiffs, err = diff.ExecTableDiff(ctx, diffCfg, src1, table1, src2, table2)
	}

	if err == nil && foundDiffs {
		return errz.WithExitCode(errz.ErrNoMsg, 1)
	}
	return err
}

// getDiffPrinting returns a clone of pr for rendering diff data. Unless the
// user has set format.datetime or format.time, the clone renders those
// values with fractional seconds, so that a change of less than a second
// shows in the diff. Values without a fractional second render as they do by
// default, such as "2005-05-25T11:30:37Z" or "11:30:37".
func getDiffPrinting(pr *output.Printing, o options.Options) *output.Printing {
	pr = pr.Clone()
	if !o.IsSet(OptDatetimeFormat) {
		pr.FormatDatetime = func(t time.Time) string {
			return t.Format(time.RFC3339Nano)
		}
	}
	if !o.IsSet(OptTimeFormat) {
		pr.FormatTime = func(t time.Time) string {
			return t.Format("15:04:05.999999999")
		}
	}
	return pr
}

// errNoDiffModes is returned if diff mode flags are given, but none is true, as
// with "--counts=false". Without it, the diff would compare nothing, and pass
// as finding no differences.
func errNoDiffModes() error {
	return errz.New("nothing to compare: no comparison flag is enabled")
}

// getDiffSourceModes returns the modes for a source diff, per cmd's flags. It
// returns an error if the flags select nothing to compare.
func getDiffSourceModes(cmd *cobra.Command) (*diff.Modes, error) {
	if !isAnyDiffModeFlagChanged(cmd) {
		// Default
		return &diff.Modes{
			Overview:     true,
			DBProperties: false,
			Schema:       true,
			RowCount:     true,
			Data:         false,
		}, nil
	}

	if cmdFlagIsSetTrue(cmd, flag.DiffAll) {
		return &diff.Modes{
			Overview:     true,
			DBProperties: true,
			Schema:       true,
			RowCount:     true,
			Data:         true,
		}, nil
	}

	modes := &diff.Modes{
		Overview:     cmdFlagIsSetTrue(cmd, flag.DiffOverview),
		DBProperties: cmdFlagIsSetTrue(cmd, flag.DiffDBProps),
		Schema:       cmdFlagIsSetTrue(cmd, flag.DiffSchema),
		RowCount:     cmdFlagIsSetTrue(cmd, flag.DiffRowCount),
		Data:         cmdFlagIsSetTrue(cmd, flag.DiffData),
	}
	if *modes == (diff.Modes{}) {
		return nil, errNoDiffModes()
	}
	return modes, nil
}

// getDiffTableModes returns the modes for a table diff, per cmd's flags. It
// returns an error if the flags include one that applies only to sources, or
// select nothing to compare.
func getDiffTableModes(cmd *cobra.Command) (*diff.Modes, error) {
	for _, name := range []string{flag.DiffOverview, flag.DiffDBProps} {
		if cmdFlagIsSetTrue(cmd, name) {
			return nil, errz.Errorf("flag --%s is not valid when comparing tables", name)
		}
	}

	if !isAnyDiffModeFlagChanged(cmd) {
		// Default
		return &diff.Modes{
			Schema:   true,
			RowCount: true,
		}, nil
	}

	if cmdFlagIsSetTrue(cmd, flag.DiffAll) {
		return &diff.Modes{
			Schema:   true,
			RowCount: true,
			Data:     true,
		}, nil
	}

	modes := &diff.Modes{
		Schema:   cmdFlagIsSetTrue(cmd, flag.DiffSchema),
		RowCount: cmdFlagIsSetTrue(cmd, flag.DiffRowCount),
		Data:     cmdFlagIsSetTrue(cmd, flag.DiffData),
	}
	if *modes == (diff.Modes{}) {
		return nil, errNoDiffModes()
	}
	return modes, nil
}

func isAnyDiffModeFlagChanged(cmd *cobra.Command) bool {
	for _, name := range allDiffModeFlags {
		if cmdFlagChanged(cmd, name) {
			return true
		}
	}
	return false
}

func getDiffRecordWriter(
	f format.Format,
	pr *output.Printing,
	lines int,
	o options.Options,
) (diff.RecordHunkWriter, error) {
	// diffFormats is the set of text-based formats diff can render; other
	// formats (xlsx, raw, mermaid-erd, …) have no meaningful line-based diff.
	if !slices.Contains(diffFormats, f) {
		return nil, errz.Errorf("diff does not support output format {%s}", f)
	}

	switch f { //nolint:exhaustive
	// We've only implemented an "optimized" (and I say that loosely) diff writer
	// for a handful of formats. There's no technical reason the others can't be
	// implemented; just haven't gotten around to it yet.
	case format.CSV:
		return csvw.NewCommaDiffWriter(pr), nil
	case format.TSV:
		return csvw.NewTabDiffWriter(pr), nil
	case format.Text:
		return tablew.NewDiffWriter(pr), nil
	}

	// All the rest of the formats have to use the adapter.
	recWriterFn := getRecordWriterFunc(f, o)
	if recWriterFn == nil {
		// Shouldn't happen
		return nil, errz.Errorf("no diff record writer impl for format: %s", f)
	}

	if f == format.Vertical {
		// The adapter turns off the header, which for this format is the column
		// names. Without them, there'd be no way to tell which value changed.
		recWriterFn = func(out io.Writer, pr *output.Printing) output.RecordWriter {
			pr = pr.Clone()
			pr.ShowHeader = true
			return tablew.NewVerticalRecordWriter(out, pr)
		}
	}

	// JSONL and JSONA print one line per row and nothing else, so the line
	// numbers in their hunk headers are already row numbers.
	showRows := f != format.JSONL && f != format.JSONA
	return diff.NewRecordHunkWriterAdapter(pr, recWriterFn, lines, showRows), nil
}
