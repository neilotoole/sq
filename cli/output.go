package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	colorable "github.com/mattn/go-colorable"
	wordwrap "github.com/mitchellh/go-wordwrap"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/csvw"
	"github.com/neilotoole/sq/cli/output/erdimgw"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/htmlw"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/markdownw"
	"github.com/neilotoole/sq/cli/output/mermaidw"
	"github.com/neilotoole/sq/cli/output/raww"
	"github.com/neilotoole/sq/cli/output/sqlw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/output/xlsxw"
	"github.com/neilotoole/sq/cli/output/xmlw"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/files"
)

var (
	OptPrintHeader = options.NewBool(
		"header",
		nil,
		true,
		"Print header row",
		`Controls whether a header row is printed. This applies only to certain formats,
such as "text" or "csv".`,
		options.TagOutput,
	)

	OptFormat = format.NewOpt(
		"format",
		&options.Flag{Short: 'f'},
		format.Text,
		nil,
		"Specify output format",
		`Specify the output format. Some formats are only implemented for a subset of
sq's commands. If the specified format is not available for a particular
command, sq falls back to "text". Available formats:

  text, vertical,
  csv, tsv, xlsx,
  json, jsona, jsonl,
  markdown, html, xml, yaml, raw`,
	)

	// OptFormatDecimal controls how decimal values render in output formats that
	// distinguish a number from a string (JSON, YAML). "string" (the default)
	// emits a quoted string, precision-safe beyond float64 range; "number" emits
	// a bare number, convenient for jq-style consumers. See issue #846.
	OptFormatDecimal = options.NewString(
		"format.decimal",
		&options.Flag{Name: "format.decimal"},
		"string",
		func(s string) error {
			switch s {
			case "string", "number":
				return nil
			default:
				return errz.Errorf("option {format.decimal} allows only %q or %q", "string", "number")
			}
		},
		"Render decimal as string or number (JSON, YAML)",
		`Controls how decimal values render in output formats that distinguish a number
from a string (JSON and YAML). "string" (the default) emits a quoted string,
which is precision-safe for values beyond float64 range. "number" emits a bare
number, which is convenient for jq-style consumers but lossy on read for very
large values. XLSX always stores decimals adaptively and is unaffected; all-text
formats such as CSV are no-ops.

  format.decimal=string
  [{"total":"20100"}]
  format.decimal=number
  [{"total":20100}]
`,
		options.TagOutput,
	)

	OptErrorFormat = format.NewOpt(
		"error.format",
		nil,
		format.Text,
		func(f format.Format) error {
			if f == format.Text || f == format.JSON {
				return nil
			}

			return errz.Errorf("option {error.format} allows only %q or %q", format.Text, format.JSON)
		},
		"Error output format",
		fmt.Sprintf(`The format to output errors in. Allowed formats are %q or %q.`, format.Text, format.JSON),
	)

	OptErrorStack = options.NewBool(
		"error.stack",
		&options.Flag{Short: 'E'},
		false,
		"Print error stack trace to stderr",
		`Include a stack trace in text errors on stderr. For JSON errors, use
--verbose to include available stack traces.`,
		options.TagOutput,
	)

	// OptErrorFormatTextVerbose controls how much of an SLQ parse error is
	// shown in text error output. It is config-only (no CLI flag).
	OptErrorFormatTextVerbose = options.NewBool(
		"error.format.text.verbose",
		nil,
		true,
		"Show full multi-line text error reporting",
		`When true (default), syntax errors shown in "text" error format include the
full report: the offending span highlighted in the line of the query it starts
on, plus any "did you mean" suggestion. When false, only the first summary line
is shown (e.g. "sq: syntax error at line 1, col 10: unexpected 'mx'").

Either way, only the query's first syntax error is shown, though with
error.stack, the error message above each stack trace lists every one.

This only applies when error.format is "text"; "json" error output always
includes the full structured parse_error, with every syntax error.`,
		options.TagOutput,
	)

	OptVerbose = options.NewBool(
		"verbose",
		&options.Flag{Short: 'v'},
		false,
		"Print verbose output",
		`Print verbose output.`,
		options.TagOutput,
	)

	OptMonochrome = options.NewBool(
		"monochrome",
		&options.Flag{Short: 'M'},
		false,
		"Don't print color output",
		`Don't print color output.`,
		options.TagOutput,
	)

	OptDebugTrackMemory = options.NewDuration(
		"debug.stats.frequency",
		nil,
		0,
		"Memory usage sampling interval.",
		`Memory usage sampling interval. If non-zero, peak memory usage is periodically
sampled, and reported on exit. If zero, memory usage sampling is disabled.`,
	)

	OptCompact = options.NewBool(
		"compact",
		&options.Flag{Short: 'c'},
		false,
		"Compact instead of pretty-printed output",
		`Compact instead of pretty-printed output.`,
		options.TagOutput,
	)

	// OptHTMLEmbedAssets controls whether sq inspect's HTML output inlines assets.
	OptHTMLEmbedAssets = options.NewBool(
		"format.html.embed-assets",
		nil,
		false,
		"Embed assets (Mermaid.js) in HTML output for offline use",
		`When true, sq inspect's HTML output inlines all assets, notably the
Mermaid.js library, so the document is fully self-contained and renders
offline. When false (default), Mermaid.js is loaded from a CDN, producing a
much smaller file that requires internet access to render the diagram.`,
		options.TagOutput,
	)

	// OptMarkdownNull is the text that --markdown prints for a NULL cell.
	OptMarkdownNull = options.NewString(
		"format.markdown.null",
		nil,
		"",
		nil,
		"Text to print for a NULL cell in Markdown output",
		`Text to print for a NULL cell in Markdown output. The text is escaped like any
other cell text. The default is the empty string, which prints a NULL cell
the same as an empty-string cell.`,
		options.TagOutput,
	)

	// OptHTMLNull is the text that --html prints for a NULL cell.
	OptHTMLNull = options.NewString(
		"format.html.null",
		nil,
		"",
		nil,
		"Text to print for a NULL cell in HTML output",
		`Text to print for a NULL cell in HTML output. The text is escaped like any
other cell text. The default is the empty string, which prints a NULL cell
the same as an empty-string cell.`,
		options.TagOutput,
	)

	timeLayoutsList = "Predefined values:\n" + scannerz.IndentLines(
		context.Background(),
		wordwrap.WrapString(strings.Join(timez.NamedLayouts(), ", "), 64),
		"  ",
	)

	OptDatetimeFormat = options.NewString(
		"format.datetime",
		nil,
		"RFC3339",
		nil,
		"Timestamp format: constant such as RFC3339 or a strftime format",
		`Timestamp format. This can be one of several predefined constants such as
"RFC3339" or "Unix", or a strftime format such as "%Y-%m-%d %H:%M:%S".

`+timeLayoutsList,
		options.TagOutput,
	)

	OptDatetimeFormatAsNumber = options.NewBool(
		"format.datetime.number",
		nil,
		true,
		"Render numeric datetime value as number instead of string",
		`Render numeric datetime value as number instead of string, if possible. If
format.datetime renders a numeric value (e.g. a Unix timestamp such as
"1591843854"), that value is typically rendered as a string. For some output
formats, such as JSON, it can be useful to instead render the value as a naked
number instead of a string. Note that this option is no-op if the rendered value
is not an integer.

  format.datetime.number=false
  [{"first_name":"PENELOPE","last_update":"1591843854"}]
  format.datetime.number=true
  [{"first_name":"PENELOPE","last_update":1591843854}]
`,
		options.TagOutput,
	)

	OptDateFormat = options.NewString(
		"format.date",
		nil,
		"DateOnly",
		nil,
		"Date format: constant such as DateOnly or a strftime format",
		`Date format. This can be one of several predefined constants such as "DateOnly"
or "Unix", or a strftime format such as "%Y-%m-%d". Note that date values are
sometimes programmatically indistinguishable from datetime values. In that
situation, use format.datetime instead.

`+timeLayoutsList,
		options.TagOutput,
	)

	OptDateFormatAsNumber = options.NewBool(
		"format.date.number",
		nil,
		true,
		"Render numeric date value as number instead of string",
		`Render numeric date value as number instead of string, if possible. If
format.date renders a numeric value (e.g. a year such as "1979"), that value is
typically rendered as a string. For some output formats, such as JSON, it can be
useful to instead render the value as a naked number instead of a string. Note
that this option is no-op if the rendered value is not an integer.

  format.date.number=false
  [{"first_name":"PENELOPE","birth_year":"1979"}]
  format.date.number=true
  [{"first_name":"PENELOPE","birth_year":1979}]
`,
		options.TagOutput,
	)

	OptTimeFormat = options.NewString(
		"format.time",
		nil,
		"TimeOnly",
		nil,
		"Time format: constant such as TimeOnly or a strftime format",
		`Time format. This can be one of several predefined constants such as "TimeOnly"
or "Unix", or a strftime format such as "%Y-%m-%d". Note that time values are
sometimes programmatically indistinguishable from datetime values. In that
situation, use format.datetime instead.

Some databases, such as SQLite and Postgres, return a time as text. If this
option isn't set, that text is printed as it is, including any fractional
seconds.

`+timeLayoutsList,
		options.TagOutput,
	)

	OptTimeFormatAsNumber = options.NewBool(
		"format.time.number",
		nil,
		true,
		"Render numeric time value as number instead of string",
		`Render numeric time value as number instead of string, if possible. If format.time
renders a numeric value (e.g. "59"), that value is typically rendered as a string.
For some output formats, such as JSON, it can be useful to instead render the
value as a naked number instead of a string. Note that this option is no-op if
the rendered value is not an integer.

  format.time.number=false
  [{"first_name":"PENELOPE","favorite_minute":"59"}]
  format.time.number=true
  [{"first_name":"PENELOPE","favorite_minute":59}]
`,
		options.TagOutput,
	)
)

var OptProgress = options.NewBool(
	"progress",
	&options.Flag{
		Name:   "no-progress",
		Invert: true,
		Usage:  "Don't show progress bar",
	},
	true,
	"Show progress bar",
	`Show progress bar for long-running operations.`,
	options.TagOutput,
)

var OptProgressDelay = options.NewDuration(
	"progress.delay",
	nil,
	time.Second*2,
	"Progress bar render delay",
	`Delay before showing a progress bar.`,
	options.TagOutput,
)

var OptProgressMaxBars = options.NewInt(
	"progress.max-bars",
	nil,
	progress.DefaultMaxBars,
	nil,
	"Max concurrent progress bars shown in terminal",
	`Limit the number of progress bars shown concurrently in the terminal. When the
threshold is reached, further progress bars are grouped into a single group bar.
If zero, no progress bar is rendered.`,

	options.TagOutput,
)

// progressEnabled applies the same options to the TUI and stderr progress
// bars. Like progress.New, it treats a zero bar limit as disabling all bars.
func progressEnabled(o options.Options) bool {
	return OptProgressMaxBars.Get(o) > 0 && (OptProgress.Get(o) || debugz.OptProgressDebugForce.Get(o))
}

// newWriters returns an output.Writers instance configured per defaults and/or
// flags from ru.Cmd. The returned writers in [outputConfig] may differ from
// ru.Stdout / ru.Stderr (e.g. decorated to support colorization).
func newWriters(ru *run.Run, o options.Options) (w *output.Writers, outCfg *outputConfig) {
	cmd, fs, clnup := ru.Cmd, ru.Files, ru.Cleanup
	stdout, stderr := ru.Stdout, ru.Stderr

	// Invoke getFormat to see if the format was specified
	// via config or flag.
	fm := getFormat(cmd, o)
	outCfg = getOutputConfig(cmd, fs, clnup, fm, o, ru.Theme, stdout, stderr,
		ru.SecretRegistry.Scrubber())
	log := lg.From(cmd)

	// Package tablew has writer impls for each of the writer interfaces,
	// so we use its Writers as the baseline. Later we check the format
	// flags and set the various writer fields depending upon which
	// writers the format implements.
	w = &output.Writers{
		PrOut:        outCfg.outPr,
		PrErr:        outCfg.errOutPr,
		Record:       tablew.NewRecordWriter(outCfg.out, outCfg.outPr),
		RecordInsert: tablew.NewRecordInsertWriter(outCfg.out, outCfg.outPr),
		StmtExec:     tablew.NewStmtExecWriter(outCfg.out, outCfg.outPr),
		StmtExecErr:  tablew.NewStmtExecWriter(outCfg.errOut, outCfg.errOutPr),
		Metadata:     tablew.NewMetadataWriter(outCfg.out, outCfg.outPr),
		Source:       newSourceWriter(ru, fm, outCfg.out, outCfg.outPr),
		Ping:         tablew.NewPingWriter(outCfg.out, outCfg.outPr),
		Error: tablew.NewErrorWriter(outCfg.errOut, outCfg.errOutPr,
			OptErrorStack.Get(o), OptErrorFormatTextVerbose.Get(o)),
		Version: tablew.NewVersionWriter(outCfg.out, outCfg.outPr),
		Config:  tablew.NewConfigWriter(outCfg.out, outCfg.outPr),
		Keyring: tablew.NewKeyringWriter(outCfg.out, outCfg.outPr),
		Theme:   tablew.NewThemeWriter(outCfg.out, outCfg.outPr),
		SQL:     sqlw.NewTextWriter(outCfg.out, outCfg.outPr),
		Tbl:     tablew.NewTblWriter(outCfg.out),
	}

	if OptErrorFormat.Get(o) == format.JSON {
		// This logic works because the only supported values are text and json.
		w.Error = jsonw.NewErrorWriter(log, outCfg.errOut, outCfg.errOutPr)
	}

	//nolint:exhaustive
	switch fm {
	case format.JSON:
		w.RecordInsert = jsonw.NewRecordInsertWriter(outCfg.out, outCfg.outPr)
		w.StmtExec = jsonw.NewStmtExecWriter(outCfg.out, outCfg.outPr)
		w.StmtExecErr = jsonw.NewStmtExecWriter(outCfg.errOut, outCfg.errOutPr)
		w.Metadata = jsonw.NewMetadataWriter(outCfg.out, outCfg.outPr)
		w.Version = jsonw.NewVersionWriter(outCfg.out, outCfg.outPr)
		w.Ping = jsonw.NewPingWriter(outCfg.out, outCfg.outPr)
		w.Config = jsonw.NewConfigWriter(outCfg.out, outCfg.outPr)
		w.Keyring = jsonw.NewKeyringWriter(outCfg.out, outCfg.outPr)
		w.Theme = jsonw.NewThemeWriter(outCfg.out, outCfg.outPr)
		w.SQL = sqlw.NewJSONWriter(outCfg.out, outCfg.outPr)
		w.Tbl = jsonw.NewTblWriter(outCfg.out, outCfg.outPr)

	case format.JSONL:
		w.SQL = sqlw.NewJSONLWriter(outCfg.out, outCfg.outPr)

	case format.Text:
		// Don't delete this case, it's actually needed due to
		// the slightly odd logic that determines format.

	case format.TSV:
		w.Ping = csvw.NewPingWriter(outCfg.out, outCfg.outPr, csvw.Tab)

	case format.CSV:
		w.Ping = csvw.NewPingWriter(outCfg.out, outCfg.outPr, csvw.Comma)

	case format.YAML:
		w.Config = yamlw.NewConfigWriter(outCfg.out, outCfg.outPr)
		w.Metadata = yamlw.NewMetadataWriter(outCfg.out, outCfg.outPr)
		w.Version = yamlw.NewVersionWriter(outCfg.out, outCfg.outPr)
		w.Theme = yamlw.NewThemeWriter(outCfg.out, outCfg.outPr)
		w.SQL = sqlw.NewYAMLWriter(outCfg.out, outCfg.outPr)

	case format.Markdown:
		w.Metadata = markdownw.NewMetadataWriter(outCfg.out, outCfg.outPr)

	case format.HTML:
		w.Metadata = htmlw.NewMetadataWriter(outCfg.out, outCfg.outPr, OptHTMLEmbedAssets.Get(o))

	case format.MermaidERD:
		w.Metadata = mermaidw.NewMetadataWriter(outCfg.out, outCfg.outPr)

	case format.PNGERD, format.SVGERD:
		// These write warnings to errOut while there's a progress bar. The bar has to
		// make way, or its next frame could erase the warning.
		errOut := outCfg.errOut
		if cmd != nil {
			errOut = progress.FromContext(cmd.Context()).HideOnWriter(errOut)
		}
		newWriter := erdimgw.NewPNGMetadataWriter
		if fm == format.SVGERD {
			newWriter = erdimgw.NewSVGMetadataWriter
		}
		w.Metadata = newWriter(outCfg.out, errOut, outCfg.outPr)
	default:
	}

	recwFn := getRecordWriterFunc(fm, o)
	if recwFn == nil {
		// We can still continue, because w.Record was already set above.
		log.Warn("No record writer impl for format", "format", fm)
		recwFn = tablew.NewRecordWriter
	} else {
		w.Record = recwFn(outCfg.out, outCfg.outPr)
	}
	scriptRecwFn := func() output.RecordWriter { return recwFn(outCfg.out, outCfg.outPr) }
	w.ScriptDone = func() error { return nil }
	switch fm { //nolint:exhaustive
	case format.XLSX:
		book := xlsxw.NewWorkbook(outCfg.out, outCfg.outPr)
		scriptRecwFn, w.ScriptDone = book.NewRecordWriter, book.Write
	case format.Vertical:
		// These separate the results themselves, because a result with no rows
		// prints nothing, and doesn't need a separator.
		scriptRecwFn = tablew.NewVerticalScriptWriters(outCfg.out, outCfg.outPr)
	default:
	}
	w.ScriptRecord = func(n int) (output.RecordWriter, error) {
		if n > 1 {
			if err := writeResultSeparator(outCfg.out, fm); err != nil {
				return nil, err
			}
		}
		recw := scriptRecwFn()
		if rec, ok := outCfg.out.(*errRecorder); ok {
			recw = &errCheckRecordWriter{RecordWriter: recw, rec: rec}
		}
		return recw, nil
	}

	if cmd != nil {
		// Decorate the writers that print source locations so that the
		// --expand flag is honored centrally, in the writer layer, much
		// as Printing.Redact enforces redaction once for every writer.
		// (Redaction is a Printing field the format writers consult;
		// expansion is a cli-side decorator instead, because it performs
		// fallible resolver I/O that shouldn't be duplicated into every
		// writer impl. See expand_writer.go for that rationale.) Any
		// command that prints a location gets --expand for free; the
		// decorators no-op when the flag is unset. newSourceWriter
		// decorates w.Source.
		w.Ping = &expandPingWriter{w: w.Ping, cmd: cmd, ru: ru}
		w.Metadata = &expandMetadataWriter{w: w.Metadata, cmd: cmd, ru: ru}
	}

	return w, outCfg
}

// writeResultSeparator writes what goes between two results of a script in
// format fm, if anything. In most formats, a reader can tell where the next
// result starts, or there's no way to show it. For format.Vertical, see
// tablew.NewVerticalScriptWriters.
func writeResultSeparator(out io.Writer, fm format.Format) error {
	var sep string
	switch fm { //nolint:exhaustive
	case format.YAML:
		// Without this, the two lists would be one.
		sep = "---\n"
	case format.Markdown:
		// Without this, the second table would be more rows of the first.
		sep = "\n"
	default:
		return nil
	}
	_, err := io.WriteString(out, sep)
	return errz.Err(err)
}

// newSourceWriter returns the source writer for format fm, decorated to honor
// --expand (see newWriters).
func newSourceWriter(ru *run.Run, fm format.Format, out io.Writer, pr *output.Printing) output.SourceWriter {
	var w output.SourceWriter
	switch fm { //nolint:exhaustive
	case format.JSON:
		w = jsonw.NewSourceWriter(out, pr)
	case format.YAML:
		w = yamlw.NewSourceWriter(out, pr)
	default:
		w = tablew.NewSourceWriter(out, pr)
	}

	if ru.Cmd == nil {
		return w
	}
	return &expandSourceWriter{w: w, cmd: ru.Cmd, ru: ru}
}

// refreshSourceRedaction replaces ru.Writers.Source with a writer that redacts
// if secrets.reveal was on when ru.Writers was built, but is off in ru.Config,
// which has since been reloaded. Otherwise the command could reveal a source
// that was added after secrets.reveal was turned off.
func refreshSourceRedaction(cmd *cobra.Command) error {
	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}

	ru := run.FromContext(cmd.Context())
	if ru.Writers.PrOut.Redact || secret.OptSecretsReveal.Get(o) {
		return nil
	}

	pr := ru.Writers.PrOut.Clone()
	pr.Redact = true
	ru.Writers.Source = newSourceWriter(ru, getFormat(cmd, o), ru.Out, pr)
	return nil
}

// getRecordWriterFunc returns a func that creates a new output.RecordWriter
// for format f, configured from o. If no matching format, nil is returned.
func getRecordWriterFunc(f format.Format, o options.Options) output.NewRecordWriterFunc {
	switch f {
	case format.Text:
		return tablew.NewRecordWriter
	case format.Vertical:
		return tablew.NewVerticalRecordWriter
	case format.CSV:
		return csvw.NewCommaRecordWriter
	case format.TSV:
		return csvw.NewTabRecordWriter
	case format.JSON:
		return jsonw.NewStdRecordWriter
	case format.JSONA:
		return jsonw.NewArrayRecordWriter
	case format.JSONL:
		return jsonw.NewObjectRecordWriter
	case format.HTML:
		return htmlw.NewRecordWriterFunc(OptHTMLNull.Get(o))
	case format.Markdown:
		return markdownw.NewRecordWriterFunc(OptMarkdownNull.Get(o))
	case format.XML:
		return xmlw.NewRecordWriter
	case format.XLSX:
		return xlsxw.NewRecordWriter
	case format.YAML:
		return yamlw.NewRecordWriter
	case format.Raw:
		return raww.NewRecordWriter
	case format.MermaidERD, format.PNGERD, format.SVGERD:
		// mermaid-erd, png-erd, and svg-erd are metadata-only (sq inspect)
		// ERD formats; they have no record writer, so callers fall back to
		// text for record output.
		return nil
	default:
		return nil
	}
}

// outputConfig is a container for the various output writers.
type outputConfig struct {
	// outPr is the printing config for out.
	outPr *output.Printing

	// out is the output writer that should be used for stdout output.
	out io.Writer

	// stdout is the original stdout, which probably was os.Stdin.
	// It's referenced here for special cases.
	stdout io.Writer

	// errOutPr is the printing config for errOut.
	errOutPr *output.Printing

	// errOut is the output writer that should be used for stderr output.
	errOut io.Writer

	// stderr is the original errOut, which probably was os.Stderr.
	// It's referenced here for special cases.
	stderr io.Writer
}

// colorableWriter adapts console files for Windows. FORCE_COLOR can also
// enable color on buffers and other writers that accept ANSI directly.
func colorableWriter(out io.Writer) io.Writer {
	if f, ok := out.(*os.File); ok {
		return colorable.NewColorable(f)
	}
	return out
}

// getOutputConfig returns the configured output writers for cmd. Generally
// speaking, the caller should use the outputConfig.out and outputConfig.errOut
// writers for program output, as they are decorated appropriately for dealing
// with colorization, progress bars, etc. In very rare cases, such as calling
// out to an external program (e.g. pg_dump), the original outputConfig.stdout
// and outputConfig.stderr may be used.
//
// The supplied opts must already have flags merged into it via getOptionsFromCmd.
//
// If the progress bar is enabled and possible (stderr is TTY etc.), then cmd's
// context is decorated with via [progress.NewContext].
//
// Be VERY cautious about making changes to getOutputConfig. This function must
// be absolutely bulletproof, as it's called by all commands, as well as by the
// error handling mechanism. So, be sure to always check for nil: any of the
// args could be nil, or their fields could be nil. Check EVERYTHING for nil.
//
// The returned outputConfig and all of its fields are guaranteed to be non-nil.
//
// If palette is non-nil, it's the theme to apply; otherwise the built-in
// default theme is used.
//
// The scrub arg, which may be nil, masks secrets in error text.
//
// See also: [OptMonochrome], [OptProgress], newWriters.
func getOutputConfig(cmd *cobra.Command, fs *files.Files, clnup *cleanup.Cleanup, //nolint:revive // Args may be nil.
	fm format.Format, o options.Options, palette *theme.Palette, stdout, stderr io.Writer,
	scrub *secret.Scrubber,
) (outCfg *outputConfig) {
	if o == nil {
		o = options.Options{}
	}

	var ctx context.Context
	if cmd != nil {
		ctx = cmd.Context()
	}

	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	outCfg = &outputConfig{stdout: stdout, stderr: stderr}

	pr := output.NewPrinting()
	if fs != nil {
		pr.NewBufferFn = fs.NewBuffer
	}

	pr.FormatDatetime = timez.FormatFunc(OptDatetimeFormat.Get(o))
	pr.FormatDatetimeAsNumber = OptDatetimeFormatAsNumber.Get(o)
	pr.FormatTime = timez.FormatFunc(OptTimeFormat.Get(o))
	pr.FormatTimeAsNumber = OptTimeFormatAsNumber.Get(o)
	// If format.time isn't set, a time that the driver returns as text is printed
	// as it is, because the default format would drop its fractional seconds.
	pr.FormatTimeText = o.IsSet(OptTimeFormat)
	pr.FormatDate = timez.FormatFunc(OptDateFormat.Get(o))
	pr.FormatDateAsNumber = OptDateFormatAsNumber.Get(o)
	pr.DecimalAsNumber = OptFormatDecimal.Get(o) == "number"

	pr.ExcelDatetimeFormat = xlsxw.OptDatetimeFormat.Get(o)
	pr.ExcelDateFormat = xlsxw.OptDateFormat.Get(o)
	pr.ExcelTimeFormat = xlsxw.OptTimeFormat.Get(o)

	pr.Verbose = OptVerbose.Get(o)
	pr.FlushThreshold = int(tuning.OptFlushThreshold.Get(o).Bytes()) //nolint:gosec // ignore overflow concern
	pr.Compact = OptCompact.Get(o)
	pr.Redact = !secret.OptSecretsReveal.Get(o)

	switch {
	case cmdFlagChanged(cmd, flag.Header):
		pr.ShowHeader, _ = cmd.Flags().GetBool(flag.Header)
	case cmdFlagChanged(cmd, flag.NoHeader):
		b, _ := cmd.Flags().GetBool(flag.NoHeader)
		pr.ShowHeader = !b
	case o != nil:
		pr.ShowHeader = OptPrintHeader.Get(o)
	}

	var (
		prog       *progress.Progress
		showProg   = progressEnabled(o)
		forceProg  = debugz.OptProgressDebugForce.Get(o)
		monochrome = OptMonochrome.Get(o)
	)

	// Apply the theme resolved in preRun, if any (decision 58 of the theme
	// design); otherwise pr keeps NewPrinting's built-in default theme. Every
	// style carries its own enabled flag, so stdout, stderr and the progress
	// bars are colored independently.
	if palette != nil {
		pr.SetTheme(palette)
	}
	progColors := pr.Progress.Clone()
	pr.EnableColor(!monochrome)
	progColors.EnableColor(!monochrome)

	pr.Scrubber = scrub
	outCfg.outPr = pr.Clone()
	outCfg.errOutPr = pr.Clone()
	pr = nil //nolint:wastedassign // Make sure we don't accidentally use pr again

	switch {
	case forceProg, termz.IsColorTerminal(stderr) && !monochrome:
		// Either forceProg is true, or stderr should be colorized (TTY or
		// FORCE_COLOR), thus we enable progress if allowed and if ctx is non-nil.
		var colorize bool
		if f, ok := stderr.(*os.File); ok {
			outCfg.errOut = colorable.NewColorable(f)
			colorize = true
		} else if termz.IsColorTerminal(stderr) {
			// Color is forced via FORCE_COLOR but stderr is not *os.File (pipe,
			// buffer): write raw ANSI, matching the stdout branch below.
			outCfg.errOut = stderr
			colorize = true
		} else {
			outCfg.errOut = colorable.NewNonColorable(stderr)
		}

		outCfg.errOutPr.EnableColor(colorize)
		if ctx != nil && showProg {
			progColors.EnableColor(colorize)
			prog = progress.New(ctx, outCfg.errOut, OptProgressMaxBars.Get(o), OptProgressDelay.Get(o), progColors)
		}
	case termz.IsTerminal(stderr):
		// stderr is a terminal, and won't have color output, but we still enable
		// progress, if allowed and ctx is non-nil.
		//
		// But... slightly weirdly, we still need to wrap stderr in a colorable, or
		// else the progress bar won't render correctly. But it's not a problem,
		// because we'll just disable the colors directly.
		outCfg.errOut = colorable.NewColorable(stderr.(*os.File))
		outCfg.errOutPr.EnableColor(false)
		if ctx != nil && showProg {
			progColors.EnableColor(false)
			prog = progress.New(ctx, outCfg.errOut, OptProgressMaxBars.Get(o), OptProgressDelay.Get(o), progColors)
		}
	default:
		// stderr is a not a terminal at all. No color, no progress.
		outCfg.errOut = colorable.NewNonColorable(stderr)
		outCfg.errOutPr.EnableColor(false)
		progColors.EnableColor(false)
		prog = nil // Set to nil just to be explicit.
	}

	switch {
	case cmdFlagChanged(cmd, flag.FileOutput) || fm == format.Raw || fm == format.XLSX ||
		fm == format.PNGERD || fm == format.SVGERD:
		// For file, raw, XLSX, or ERD-image output, we don't decorate stdout
		// with any colorable decorator. XLSX and png-erd are binary and must
		// not be modified; svg-erd is plain image markup that wants no ANSI
		// color processing either.
		outCfg.out = stdout
		outCfg.outPr.EnableColor(false)
	case termz.IsColorTerminal(stdout) && !monochrome:
		outCfg.out = colorableWriter(stdout)
		outCfg.outPr.EnableColor(true)
	default:
		// stdout is either a non-color terminal or not a terminal at all, and
		// won't be colorized either way. Unlike the stderr switch above, there's
		// no progress bar riding on stdout, so the terminal-vs-not distinction
		// makes no observable difference here; a single arm covers both.
		// NewStripWriter, unlike colorable.NewNonColorable, returns write
		// errors, so that sq stops when the reader of a pipe goes away.
		outCfg.out = colorz.NewStripWriter(stdout)
		outCfg.outPr.StripANSI = true
		outCfg.outPr.EnableColor(false)
	}

	if prog != nil && cmd != nil && ctx != nil {
		// The progress bar is enabled.

		// Be sure to stop the progress bar eventually.
		clnup.Add(prog.Stop)

		// Also, hide the progress bar as soon as bytes are written
		// to out, because we don't want the progress bar to
		// corrupt the terminal output.
		outCfg.out = prog.HideOnWriter(outCfg.out)
		cmd.SetContext(progress.NewContext(ctx, prog))
	}

	// Record the first error writing to out, as some writers ignore write
	// errors. ExecuteWith checks it via outWriteErr, so that a failed write
	// doesn't pass for success.
	outCfg.out = newErrRecorder(outCfg.out)

	return outCfg
}

// outWriteErr returns the first error from writing to ru.Out, or to
// rootCmd's output, if getOutputConfig and newCommandTree wrapped them in an
// errRecorder.
func outWriteErr(ru *run.Run, rootCmd *cobra.Command) error {
	if ru != nil {
		if rec, ok := ru.Out.(*errRecorder); ok {
			if err := rec.Err(); err != nil {
				return err
			}
		}
	}
	if rootCmd != nil {
		if rec, ok := rootCmd.OutOrStdout().(*errRecorder); ok {
			return rec.Err()
		}
	}
	return nil
}

// errRecorder is an io.Writer that records the first error from writing to
// w. After that, every write returns the error without writing. Some writers
// ignore write errors, so the recorded error is checked once the command is
// done. It is safe for concurrent use: writes are serialized, and Err doesn't
// wait for a write that is blocked, as on a full pipe.
type errRecorder struct {
	w       io.Writer
	err     error
	writeMu sync.Mutex
	errMu   sync.Mutex
}

func newErrRecorder(w io.Writer) *errRecorder {
	return &errRecorder{w: w}
}

// Write implements io.Writer.
func (r *errRecorder) Write(p []byte) (int, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	if err := r.Err(); err != nil {
		return 0, err
	}

	n, err := r.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		r.errMu.Lock()
		r.err = err
		r.errMu.Unlock()
	}
	return n, err
}

// Err returns the first error from writing to w, if any.
func (r *errRecorder) Err() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	return r.err
}

// errCheckRecordWriter is a RecordWriter whose Close returns the error recorded
// by rec, if the writer itself returns none. The text writer ignores write
// errors. For a single query, it's enough to check rec when the command is done,
// but a script must stop before its next statement.
type errCheckRecordWriter struct {
	output.RecordWriter
	rec *errRecorder
}

// Close implements output.RecordWriter.
func (w *errCheckRecordWriter) Close(ctx context.Context) error {
	if err := w.RecordWriter.Close(ctx); err != nil {
		return err
	}
	return errz.Err(w.rec.Err())
}

func getFormat(cmd *cobra.Command, o options.Options) format.Format {
	var fm format.Format

	switch {
	case cmd == nil:
		fm = OptFormat.Get(o)
	case cmdFlagChanged(cmd, flag.TSV):
		fm = format.TSV
	case cmdFlagChanged(cmd, flag.CSV):
		fm = format.CSV
	case cmdFlagChanged(cmd, flag.XLSX):
		fm = format.XLSX
	case cmdFlagChanged(cmd, flag.XML):
		fm = format.XML
	case cmdFlagChanged(cmd, flag.Raw):
		fm = format.Raw
	case cmdFlagChanged(cmd, flag.HTML):
		fm = format.HTML
	case cmdFlagChanged(cmd, flag.Markdown):
		fm = format.Markdown
	case cmdFlagChanged(cmd, flag.Text):
		fm = format.Text
	case cmdFlagChanged(cmd, flag.Vertical):
		fm = format.Vertical
	case cmdFlagChanged(cmd, flag.JSONL):
		fm = format.JSONL
	case cmdFlagChanged(cmd, flag.JSONA):
		fm = format.JSONA
	case cmdFlagChanged(cmd, flag.JSON):
		fm = format.JSON
	case cmdFlagChanged(cmd, flag.YAML):
		fm = format.YAML
	default:
		// no format flag, use the config value
		fm = OptFormat.Get(o)
	}
	return fm
}
