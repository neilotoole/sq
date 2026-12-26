package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/bigquery"
	"github.com/neilotoole/sq/drivers/cassandra"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

func newSLQCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "slq",
		Short: "Execute SLQ query",
		// This command is hidden, because it is effectively the root cmd.
		Hidden:            true,
		RunE:              execSLQ,
		ValidArgsFunction: completeSLQ,
	}

	addQueryCmdFlags(cmd)

	// --render-sql is registered here on slq (the active command); the
	// same flag is mirrored on the root cmd so it shows up in
	// `sq --help` (see cmd_root.go). Keep the two registrations in sync.
	// The same goes for cassandra.OptAllowFullScan. sq sql doesn't take it:
	// it runs the statement as given, with no full-scan check.
	cmd.Flags().Bool(flag.RenderSQL, false, flag.RenderSQLUsage)
	addOptionFlag(cmd.Flags(), cassandra.OptAllowFullScan)

	cmd.Flags().StringArray(flag.Arg, nil, flag.ArgUsage)
	// The --arg value is a free-form variable name (and then a literal value),
	// so there's nothing to suggest; register completeNone to at least suppress
	// cobra's default filename completion.
	panicOn(cmd.RegisterFlagCompletionFunc(flag.Arg, completeNone))

	// Explicitly add flagVersion because people like to do "sq --version"
	// as much as "sq version".
	cmd.Flags().Bool(flag.Version, false, flag.VersionUsage)

	return cmd
}

// execSLQ is sq's core command.
func execSLQ(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		msg := "no query"
		if cmdFlagChanged(cmd, flag.Arg) {
			msg += fmt.Sprintf(": maybe check flag --%s usage", flag.Arg)
		}

		return errz.New(msg)
	}

	ctx := cmd.Context()
	ru := run.FromContext(ctx)
	coll := ru.Config.Collection

	// Refuse a read-only --insert destination before anything opens a
	// source, including the --src.schema check in determineSources.
	if err := checkInsertDestWritable(ru); err != nil {
		return err
	}

	// Read-only intent is passed explicitly: the SLQ pipeline opens via
	// QueryContext.AccessMode (see execSLQPrint / execSLQInsert), and the
	// --src.schema validation pre-open is read-only (a pure read). Without
	// --src, --src.schema applies to the source the query reads, so
	// determineSources gets the query's args.
	err := determineSources(ctx, ru, false, driver.ModeReadOnly, ru.Args)
	if err != nil {
		return err
	}

	activeSrc := coll.Active()
	if activeSrc == nil {
		lg.FromContext(ctx).Debug("No active source; continuing regardless...")
		// Previously, an error was returned if there was no active source.
		// However, we want to support the use case of being able to
		// execute a trivial query when there is no active source. Basically,
		// we want to be able to use sq as a calculator, even without
		// an active source. Example:
		//
		//  $ sq '1+2'
		//
		// In this scenario, the query '1+2' would typically be executed
		// against the active source. However, libsq will fall back to
		// using the scratch source (i.e. embedded SQLite) if there's no
		// active source, so we allow progress to continue.
	}

	mArgs, err := extractFlagArgsValues(cmd)
	if err != nil {
		return err
	}

	// Option flags apply to the sources the query reads, but not to an
	// --insert destination that the query doesn't read (gh1811).
	destHandle, inputHandles := insertDestAndInputHandles(ru)
	if err = applyQueryCollectionOptions(cmd, coll, destHandle, inputHandles); err != nil {
		return err
	}

	if cmdFlagIsSetTrue(cmd, flag.RenderSQL) {
		if cmdFlagChanged(cmd, flag.Insert) {
			return errz.Errorf("--%s is not compatible with --%s", flag.Insert, flag.RenderSQL)
		}
		return execSLQRenderSQL(ctx, ru, mArgs)
	}

	if !cmdFlagChanged(cmd, flag.Insert) {
		// The user didn't specify the --insert=@src.tbl flag, so we just
		// want to print the records; execSLQPrint opens the source(s)
		// read-only via QueryContext.AccessMode.
		return execSLQPrint(ctx, ru, mArgs)
	}

	// Instead of printing the records, they will be
	// written to another database
	insertTo, _ := cmd.Flags().GetString(flag.Insert)
	if insertTo == "" {
		return errz.Errorf("invalid --%s value: empty", flag.Insert)
	}

	destHandle, destTbl, err := source.ParseTableHandle(insertTo)
	if err != nil {
		return errz.Wrapf(err, "invalid --%s value", flag.Insert)
	}

	if destTbl == "" {
		return errz.Errorf("invalid value for --%s: must be @HANDLE.TABLE", flag.Insert)
	}

	destSrc, err := coll.Get(destHandle)
	if err != nil {
		return err
	}

	return execSLQInsert(ctx, ru, mArgs, destSrc, destTbl)
}

// insertDestAndInputHandles returns the handle of the --insert destination
// of ru.Cmd, and the handles of the sources that the query in ru.Args reads
// (see newQuerySources), with the @active alias resolved to the active
// source's handle. If --insert isn't set, or its value or the query doesn't
// parse, it returns an empty destHandle: the caller reports those errors
// later.
func insertDestAndInputHandles(ru *run.Run) (destHandle string, inputHandles []string) {
	if !cmdFlagChanged(ru.Cmd, flag.Insert) {
		return "", nil
	}
	insertTo, _ := ru.Cmd.Flags().GetString(flag.Insert)
	h, _, err := source.ParseTableHandle(insertTo)
	if err != nil || h == "" {
		return "", nil
	}

	query, err := buildSLQ(ru.Args)
	if err != nil {
		return "", nil
	}
	qs, err := newQuerySources(query)
	if err != nil {
		return "", nil
	}

	// Resolve each handle through the collection, so that the @active alias
	// matches the source it names. In qs.reads, "" is the active source.
	coll := ru.Config.Collection
	resolve := func(handle string) string {
		if handle == "" {
			return coll.ActiveHandle()
		}
		if src, err := coll.Get(handle); err == nil {
			return src.Handle
		}
		return handle
	}

	for _, read := range qs.reads {
		if read = resolve(read); read != "" {
			inputHandles = append(inputHandles, read)
		}
	}
	return resolve(h), inputHandles
}

// execSQLInsert executes the SLQ and inserts resulting records
// into destTbl in destSrc.
func execSLQInsert(ctx context.Context, ru *run.Run, mArgs map[string]string,
	destSrc *source.Source, destTbl string,
) error {
	qc := run.NewQueryContext(ru, mArgs)

	slq, err := buildSLQ(ru.Args)
	if err != nil {
		return err
	}

	// Check the query before running it, so that a syntax error or an
	// unknown handle fails before the query opens any source. With
	// --src.schema, determineSources has already opened the source the flag
	// applies to read-only, to check the schema.
	if err = libsq.CheckSLQ(ctx, qc, slq); err != nil {
		return err
	}

	ctx, cancelFn := context.WithCancel(ctx)
	defer cancelFn()

	// Pipeline sources are read-only, except a source that shares destSrc's
	// handle (a self-insert, e.g. `sq '@h.t1' --insert @h.t2`): that one is
	// opened read-write via WriteHandle, so that it and the destination share
	// one cached grip instead of opening a conflicting second connection
	// (DuckDB rejects concurrent read-only + read-write of one file, gh
	// #779). Sources with other handles stay read-only, so inserting from a
	// read-only source works.
	//
	// The self-insert source is opened before the query runs, so a
	// self-insert from a SQLite file that doesn't exist creates the file
	// even if the query then fails. That's deliberate: the source is the
	// destination, and a destination open creates a missing file, which
	// lets a query that names no table seed a new database.
	qc.AccessMode = driver.ModeReadOnly
	qc.WriteHandle = destSrc.Handle

	// Note: We don't need to worry about closing the grips because they are
	// closed by ru.Grips.Close, which is invoked by ru.Close, and ru is
	// closed further up the stack.
	destDrvr, openDest, err := newInsertDestOpener(ctx, ru.Grips, destSrc)
	if err != nil {
		return err
	}

	inserter := libsq.NewLazyDBWriter(
		"Insert records",
		destSrc,
		destDrvr,
		openDest,
		destTbl,
		tuning.OptRecBufSize.Get(destSrc.Options),
		libsq.DBWriterCreateTableIfNotExistsHook(destTbl),
	)

	start := time.Now()
	execErr := libsq.ExecSLQ(ctx, qc, slq, inserter)
	affected, waitErr := inserter.Wait() // Stop for the writer to finish processing
	elapsed := time.Since(start)
	if err = joinWriterErr(execErr, waitErr); err != nil {
		return errz.Wrapf(err, "insert %s.%s failed", destSrc.Handle, destTbl)
	}

	lg.FromContext(ctx).Debug("Rows inserted", lga.Target, source.Target(destSrc, destTbl),
		lga.Count, affected, lga.Elapsed, elapsed)

	return ru.Writers.RecordInsert.RecordsInserted(ctx, destSrc, destTbl, affected, elapsed)
}

// joinWriterErr returns the error of an --insert: srcErr, the error from
// reading the source, followed by waitErr, the outcome that the writer's
// Wait reports. Either arg may be nil. When srcErr is non-nil, two kinds of
// writer error are omitted: one that srcErr already holds, as the read can
// return an error that the writer reported; and a bare cancellation, which
// is only the writer stopping because the failed read canceled its ctx.
// Any other writer error, such as a rollback error, is kept.
func joinWriterErr(srcErr, waitErr error) error {
	if waitErr == nil {
		return srcErr
	}
	if srcErr == nil {
		return waitErr
	}

	errs := []error{srcErr}
	for _, err := range errz.Errors(waitErr) {
		if !errors.Is(srcErr, err) && !isBareCancel(err) {
			errs = append(errs, err)
		}
	}
	return errz.Combine(errs...)
}

// isBareCancel reports whether err is a context cancellation and nothing
// more: errors.Is matches context.Canceled, and err adds no text to it. An
// error that wraps the cancellation with more context, such as a failed
// rollback, isn't bare.
func isBareCancel(err error) bool {
	return errors.Is(err, context.Canceled) && err.Error() == context.Canceled.Error()
}

// newInsertDestOpener returns destSrc's driver, and the func that an
// --insert writer calls to open destSrc read-write (see
// libsq.NewLazyDBWriter). The grip lands in the Grips cache under the RW key
// (handle + ModeReadWrite).
//
// Opening an embedded SQL destination (SQLite, DuckDB: its driver is
// IsEmbeddedSQL) whose file doesn't exist creates the database file, unless
// its location makes the open read-only. So such a destination is opened
// lazily, only once the query's first row has been scanned (or the query
// has returned no rows) without error, so that a query that fails before
// then doesn't leave an empty database file behind (gh1599). A query that
// fails on a later row still leaves the file, empty (gh1607). It's opened
// earlier if the query is against destSrc too, and destSrc's conn.max-open is
// 1, but then the query has already opened the file.
//
// Any other destination is opened now, before the query runs, as it was
// before gh1599, so that a destination that can't be opened fails before a
// query that writes to its source, such as "UPDATE ... RETURNING", has run.
func newInsertDestOpener(ctx context.Context, grips *driver.Grips, destSrc *source.Source) (
	destDrvr driver.Driver, openDest func(ctx context.Context) (driver.Grip, error), err error,
) {
	if destDrvr, err = grips.DriverFor(destSrc.Type); err != nil {
		return nil, nil, err
	}

	openDest = func(ctx context.Context) (driver.Grip, error) {
		return grips.Open(ctx, destSrc, driver.ModeReadWrite)
	}
	if destDrvr.DriverMetadata().IsEmbeddedSQL {
		return destDrvr, openDest, nil
	}

	destGrip, err := openDest(ctx)
	if err != nil {
		return nil, nil, err
	}
	return destDrvr, func(context.Context) (driver.Grip, error) { return destGrip, nil }, nil
}

// execSLQPrint executes the SLQ query, and prints output to writer.
func execSLQPrint(ctx context.Context, ru *run.Run, mArgs map[string]string) error {
	qc := run.NewQueryContext(ru, mArgs)
	// Printing a query never writes to a source: open read-only.
	qc.AccessMode = driver.ModeReadOnly

	slq, err := buildSLQ(ru.Args)
	if err != nil {
		return err
	}

	recw := output.NewRecordWriterAdapter(ctx, ru.Writers.Record)
	execErr := libsq.ExecSLQ(ctx, qc, slq, recw)
	_, waitErr := recw.Wait()
	if execErr != nil {
		return execErr
	}

	return waitErr
}

// execSLQRenderSQL renders the SLQ query as SQL and writes the result via
// ru.Writers.SQL, without executing the SQL.
//
// Honored --format values:
//   - text (default), raw: plain SQL; on a color-enabled TTY the SQL
//     is syntax-highlighted via chroma using sq's palette.
//   - json, jsonl, yaml: structured payload (see [output.SQLPayload]).
//
// Any other format (csv, tsv, html, markdown, xml, xlsx, jsona) falls
// back to the text writer. The fallback is deliberate — those formats
// don't have a natural representation for a single rendered statement —
// but a log.Warn is emitted so the substitution is discoverable to
// anyone running with verbose / debug logging.
func execSLQRenderSQL(ctx context.Context, ru *run.Run, mArgs map[string]string) error {
	qc := run.NewQueryContext(ru, mArgs)
	// Rendering only reads source metadata; open read-only.
	qc.AccessMode = driver.ModeReadOnly

	if fm := getFormat(ru.Cmd, ru.Config.Options); !renderSQLSupportsFormat(fm) {
		lg.FromContext(ctx).Warn(
			"--render-sql has no writer for the requested format; falling back to text",
			"format", fm,
		)
	}

	slq, err := buildSLQ(ru.Args)
	if err != nil {
		return err
	}

	res, err := libsq.SLQ2SQL(ctx, qc, slq)
	if err != nil {
		return errz.Wrap(err, "render SQL")
	}

	reads := make([]output.SQLRead, len(res.Reads))
	for i, read := range res.Reads {
		reads[i] = output.SQLRead(read)
	}
	return ru.Writers.SQL.Render(output.SQLPayload{
		SLQ:     slq,
		SQL:     res.SQL,
		Dialect: res.Dialect.String(),
		Sources: output.SQLSources{
			Target: res.Target,
			Inputs: res.Inputs,
		},
		Reads: reads,
		Args:  mArgs,
	})
}

// renderSQLSupportsFormat reports whether --render-sql has a dedicated
// writer for fm. Formats not in this set fall back to the text writer
// in [newWriters]; see [execSLQRenderSQL] for the rationale and the
// accompanying log.Warn.
func renderSQLSupportsFormat(fm format.Format) bool {
	//nolint:exhaustive // explicit allow-list; other formats intentionally fall back to text.
	switch fm {
	case format.Text, format.Raw, format.JSON, format.JSONL, format.YAML:
		return true
	default:
		return false
	}
}

// buildSLQ returns the SLQ query in args, the query args of the slq
// command. It trims each arg and joins them with ast.JoinQueryArgs. It
// returns an error if the query is empty: every arg is empty or whitespace,
// or the query is only comments. Checking the query's source handles is
// left to libsq, which parses the query.
func buildSLQ(args []string) (string, error) {
	// Trim each arg, but keep the empty ones: ast.JoinQueryArgs joins the
	// args, usually with spaces, and an empty arg between the pieces of a
	// quoted literal, as in sq '"a' '' 'b"', still adds a space to the
	// literal. If every arg is empty, as in sq '' or sq '   ', the query is
	// empty.
	trimmed := make([]string, len(args))
	var nonEmpty bool
	for i, arg := range args {
		trimmed[i] = strings.TrimSpace(arg)
		nonEmpty = nonEmpty || trimmed[i] != ""
	}
	if !nonEmpty {
		return "", errz.New(msgEmptyQueryString)
	}

	query := ast.JoinQueryArgs(trimmed)
	if ast.IsBlank(query) {
		// The query is only comments, as in sq '# a note'.
		return "", errz.New(msgEmptyQueryString)
	}

	return query, nil
}

// addTextFormatFlags adds the flags for --text format.
func addTextFormatFlags(cmd *cobra.Command) {
	cmd.Flags().BoolP(flag.Text, flag.TextShort, false, flag.TextUsage)

	// Note that we don't use:
	//
	//  addOptionFlag(cmd.Flags(), OptPrintHeader)
	//
	// This is because, unlike other flags, printing the header is controllable
	// via both --header (-h) and --no-header (-H). At the time of implementation,
	// it seemed the ergonomics were better when both -h and -H were available.
	// So, it'll probably stay this way.
	cmd.Flags().BoolP(flag.Header, flag.HeaderShort, true, flag.HeaderUsage)
	cmd.Flags().BoolP(flag.NoHeader, flag.NoHeaderShort, false, flag.NoHeaderUsage)
	cmd.MarkFlagsMutuallyExclusive(flag.Header, flag.NoHeader)
}

// addQueryCmdFlags sets the common flags for the slq and sql commands.
func addQueryCmdFlags(cmd *cobra.Command) {
	addOptionFlag(cmd.Flags(), OptFormat)
	addOptionFlag(cmd.Flags(), OptFormatDecimal)
	setFlagSupportedValues(cmd, OptFormat.Flag().Name, stringz.Strings(format.All())...)
	setFlagSupportedValues(cmd, OptFormatDecimal.Flag().Name, "string", "number")
	addResultFormatFlags(cmd)
	cmd.MarkFlagsMutuallyExclusive(append(
		[]string{OptFormat.Flag().Name},
		flag.OutputFormatFlags...,
	)...)

	addTimeFormatOptsFlags(cmd)

	cmd.Flags().StringP(flag.FileOutput, flag.FileOutputShort, "", flag.FileOutputUsage)

	cmd.Flags().StringP(flag.Input, flag.InputShort, "", flag.InputUsage)
	panicOn(cmd.Flags().MarkHidden(flag.Input)) // Hide for now; this is mostly used for testing.

	cmd.Flags().String(flag.Insert, "", flag.InsertUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.Insert,
		(&handleTableCompleter{onlySQL: true, handleRequired: true}).complete))

	cmd.Flags().String(flag.ActiveSrc, "", flag.ActiveSrcUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.ActiveSrc, completeHandleFlag(false)))

	cmd.Flags().String(flag.ActiveSchema, "", flag.ActiveSchemaUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.ActiveSchema,
		activeSchemaCompleter{getSchemaTargetViaQuery}.complete))

	// The driver flag can be used if data is piped to sq over stdin
	cmd.Flags().String(flag.IngestDriver, "", flag.IngestDriverUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.IngestDriver, completeIngestDriverType))

	addOptionFlag(cmd.Flags(), driver.OptIngestHeader)
	addOptionFlag(cmd.Flags(), driver.OptIngestCache)
	addOptionFlag(cmd.Flags(), csv.OptDelim)
	panicOn(cmd.RegisterFlagCompletionFunc(csv.OptDelim.Key(), completeStrings(csv.NamedDelims()...)))
	addOptionFlag(cmd.Flags(), csv.OptEmptyAsNull)
	addOptionFlag(cmd.Flags(), csv.OptTextColumns)
	addOptionFlag(cmd.Flags(), databricks.OptAnsiMode)
	addOptionFlag(cmd.Flags(), bigquery.OptMaxBytesBilled)
}

// addResultFormatFlags adds the individual flags that control result
// output format, e.g. --text, --json, --csv, etc. It does not add
// the --format flag, because not every command treats that flag the same.
func addResultFormatFlags(cmd *cobra.Command) {
	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.JSONA, flag.JSONAShort, false, flag.JSONAUsage)
	cmd.Flags().BoolP(flag.JSONL, flag.JSONLShort, false, flag.JSONLUsage)
	cmd.Flags().BoolP(flag.CSV, flag.CSVShort, false, flag.CSVUsage)
	cmd.Flags().Bool(flag.TSV, false, flag.TSVUsage)
	cmd.Flags().Bool(flag.HTML, false, flag.HTMLUsage)
	cmd.Flags().Bool(flag.Markdown, false, flag.MarkdownUsage)
	cmd.Flags().BoolP(flag.Raw, flag.RawShort, false, flag.RawUsage)
	cmd.Flags().BoolP(flag.XLSX, flag.XLSXShort, false, flag.XLSXUsage)
	cmd.Flags().Bool(flag.XML, false, flag.XMLUsage)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	cmd.MarkFlagsMutuallyExclusive(flag.OutputFormatFlags...)

	addOptionFlag(cmd.Flags(), OptCompact)
	// --format.html.embed-assets rides along wherever --html / -f=html is
	// available. It currently only affects sq inspect's HTML output (the
	// Mermaid ERD); for query --html (a plain data table) it's a no-op.
	addOptionFlag(cmd.Flags(), OptHTMLEmbedAssets)
	// The NULL text options only apply to record output.
	addOptionFlag(cmd.Flags(), OptHTMLNull)
	addOptionFlag(cmd.Flags(), OptMarkdownNull)
}

// extractFlagArgsValues returns a map {key:value} of predefined variables
// as supplied via --arg. For example:
//
//	sq --arg name TOM '.actor | .first_name == $name'
//
// See preprocessFlagArgVars.
func extractFlagArgsValues(cmd *cobra.Command) (map[string]string, error) {
	if !cmdFlagChanged(cmd, flag.Arg) {
		return nil, nil //nolint:nilnil
	}

	arr, err := cmd.Flags().GetStringArray(flag.Arg)
	if err != nil {
		return nil, errz.Err(err)
	}

	if len(arr) == 0 {
		return nil, nil //nolint:nilnil
	}

	mArgs := map[string]string{}
	for _, kv := range arr {
		k, v, ok := strings.Cut(kv, ":")
		if !ok || k == "" {
			return nil, errz.Errorf("invalid --%s value", flag.Arg)
		}

		if _, ok := mArgs[k]; ok {
			// If the key already exists, don't overwrite. This mimics jq's
			// behavior.

			log := lg.From(cmd)
			log.With("arg", k).Warn("Double use of --arg key; using first value.")

			continue
		}

		mArgs[k] = v
	}

	return mArgs, nil
}

// preprocessFlagArgVars rewrites "--arg name value" as "--arg name:value"
// before cobra parses the query flags. cmd is the root command for an
// implicit query, or slq when the user named it explicitly. Completion
// keeps the flag with an empty value so Cobra diagnostics cannot expose
// the binding. The word being completed cannot finish a binding.
func preprocessFlagArgVars(cmd *cobra.Command, args []string, completing bool) ([]string, error) {
	const flg = "--" + flag.Arg
	const emptyBinding = flg + "="
	if !slices.ContainsFunc(args, func(arg string) bool {
		return arg == flg || completing && strings.HasPrefix(arg, emptyBinding)
	}) {
		return args, nil
	}

	var word string
	if completing {
		args, word = args[:len(args)-1], args[len(args)-1]
	}
	var firstErr error
	rez := make([]string, 0, len(args)+1)
	for i := 0; i < len(args); {
		arg := args[i]
		switch {
		case arg == "--":
			rez = append(rez, args[i:]...)
			if completing {
				rez = append(rez, word)
			}
			return rez, firstErr
		case completing && strings.HasPrefix(arg, emptyBinding):
			rez = append(rez, emptyBinding)
			i++
		case arg == flg:
			n := leadingFlagArgCount(cmd.Flags(), args[i:])
			if completing {
				rez = append(rez, emptyBinding)
				if i+n > len(args) {
					// Complete the free-form binding, even when the
					// unfinished word looks like a flag or source.
					return rez, firstErr
				}
				i += n
				continue
			}

			// A joined name:value already fits in one flag value.
			if n == 2 {
				rez = append(rez, args[i:i+2]...)
				i += 2
				continue
			}

			val, err := extractFlagArgsSingleArg(args[i:])
			if err != nil {
				// Skip the invalid binding, including its value, but keep
				// scanning for bootstrap flags such as --config.
				if firstErr == nil {
					firstErr = err
				}
			} else {
				rez = append(rez, flg, val)
			}
			i += 3
		default:
			// Another flag's value can itself be "--arg" or "--".
			n := 1
			if i+1 < len(args) && flagArgCount(cmd.Flags(), arg) == 2 {
				n++
			}
			rez = append(rez, args[i:i+n]...)
			i += n
		}
	}

	if completing {
		if strings.HasPrefix(word, emptyBinding) {
			word = emptyBinding
		}
		rez = append(rez, word)
	}
	return rez, firstErr
}

// args will look like ["--arg", "key", "value", "--other-flag"].
// The function will return "key:value".
// See preprocessFlagArgVars.
func extractFlagArgsSingleArg(args []string) (string, error) {
	if len(args) < 3 {
		return "", errz.Errorf("invalid %s flag: must be '--%s key value'", flag.Arg, flag.Arg)
	}

	if err := stringz.ValidIdent(args[1]); err != nil {
		return "", errz.Errorf("invalid --%s key: %s", flag.Arg, args[1])
	}

	return args[1] + ":" + args[2], nil
}
