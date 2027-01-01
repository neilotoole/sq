package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func newSQLCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sql [QUERY|STMT]",
		Short: "Execute DB-native SQL query or statement",
		Long: `Execute a SQL query or statement against the active source using the
source's SQL dialect. Use flag --src=@HANDLE to specify an alternative
source.

The SQL can have several statements, except with --insert. They execute in
order, and all their results are printed. Use --script to execute a SQL script
from a file or stdin.

If a statement fails, the ones after it don't execute. Changes that are already
committed are kept.`,
		RunE: execSQL,
		Example: `  # Select from active source
  $ sq sql 'SELECT * FROM actor'

  # Select from a specified source
  $ sq sql --src=@sakila_pg 'SELECT * FROM actor'

  # Drop table @sakila_pg.actor
  $ sq sql --src=@sakila_pg 'DROP TABLE actor'

  # Execute several statements
  $ sq sql 'DELETE FROM payment; SELECT count(*) FROM payment'

  # Execute a SQL script
  $ sq sql --script schema.sql

  # Execute a SQL script from stdin
  $ sq sql --src=@sakila --script - < schema.sql

  # Select from active source and write results to @sakila_ms.actor
  $ sq sql 'SELECT * FROM actor' --insert=@sakila_ms.actor`,
	}

	addQueryCmdFlags(cmd)

	cmd.Flags().String(flag.SQLScript, "", flag.SQLScriptUsage)
	cmd.Flags().Bool(flag.SQLReadOnly, false, flag.SQLReadOnlyUsage)
	cmd.Flags().Bool(flag.SQLReadOnlyAlias, false, flag.SQLReadOnlyAliasUsage)

	// TODO: These flags aren't actually implemented yet.
	// And... this entire --exec/--query mechanism needs to be revisited.
	// It's probably the case that sq can figure out whether to use
	// Query or Exec based on the SQL statement. Probably using
	// an antlr parser for each driver's SQL language.
	// Anyway, because the flags were already present in previous
	// releases, I'm reverting the (very recent) deletion of these
	// flags and instead making them hidden, so that their use
	// doesn't result in an error. The flags still don't actually do anything.

	// User explicitly wants to execute the SQL using sql.DB.Query
	cmd.Flags().Bool(flag.SQLQuery, false, flag.SQLQueryUsage)
	panicOn(cmd.Flags().MarkHidden(flag.SQLQuery))
	// User explicitly wants to execute the SQL using sql.DB.Exec
	cmd.Flags().Bool(flag.SQLExec, false, flag.SQLExecUsage)
	panicOn(cmd.Flags().MarkHidden(flag.SQLExec))
	return cmd
}

func execSQL(cmd *cobra.Command, args []string) error {
	if cmdFlagChanged(cmd, flag.SQLScript) {
		return execSQLScript(cmd, args)
	}

	ctx := cmd.Context()
	ru := run.FromContext(ctx)
	switch len(args) {
	default:
		return errz.New("a single query string is required")
	case 0:
		return errz.New("no SQL query string")
	case 1:
		if strings.TrimSpace(args[0]) == "" {
			return errz.New("empty SQL query string")
		}
	}

	activeSrc, readOnlySrc, err := resolveSQLSource(cmd)
	if err != nil {
		return err
	}
	coll := ru.Config.Collection

	if !cmdFlagChanged(cmd, flag.Insert) {
		// The user didn't specify the --insert=@src.tbl flag, so we just
		// want to print the records. Pass the source access mode
		// explicitly: read-only-explicit when --readonly was given.
		srcMode := driver.ModeReadWrite
		if readOnlySrc {
			srcMode = driver.ModeReadOnlyExplicit
		}
		return execSQLPrint(ctx, ru, activeSrc, srcMode)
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

	destSrc, err := coll.Get(destHandle)
	if err != nil {
		return err
	}
	applySourceConfigOptions(ru, destSrc)

	return execSQLInsert(ctx, ru, activeSrc, destSrc, destTbl, readOnlySrc)
}

// resolveSQLSource returns the source that "sq sql" runs against, with the
// options from cmd's flags applied, and whether to open it read-only.
func resolveSQLSource(cmd *cobra.Command) (activeSrc *source.Source, readOnlySrc bool, err error) {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	// --readonly / --ro: opt the raw-SQL command into read-only mode for
	// the source. When set, peek at the would-be active source and surface
	// the URL-conflict error preemptively, before determineSources does any
	// validation pre-open or secret resolution. The driver also refuses an
	// explicit read-only open against access_mode=READ_WRITE (see duckdb
	// doOpen), so the conflict can't slip through; surfacing it here just
	// fails fast, before that work. The check is generic: any driver
	// implementing driver.ReadOnlyConflictDetector (currently only DuckDB)
	// gets consulted, rather than hardcoding a driver type here.
	readOnlySrc = cmdFlagIsSetTrue(cmd, flag.SQLReadOnly) ||
		cmdFlagIsSetTrue(cmd, flag.SQLReadOnlyAlias)
	if readOnlySrc {
		if err = checkReadOnlyConflict(ru, peekActiveSrc(ru)); err != nil {
			return nil, false, err
		}
	}

	// The --src.schema validation pre-open inside determineSources is
	// read-only; pass it ModeReadOnlyExplicit when --readonly was given so
	// the driver may override an AUTOMATIC access_mode.
	validationMode := driver.ModeReadOnly
	if readOnlySrc {
		validationMode = driver.ModeReadOnlyExplicit
	}

	// Refuse a read-only --insert destination before anything opens a
	// source, including the --src.schema check in determineSources.
	if err = checkInsertDestWritable(ru); err != nil {
		return nil, false, err
	}

	err = determineSources(ctx, ru, true, validationMode, nil)
	if err != nil {
		return nil, false, err
	}

	// activeSrc is guaranteed to be non-nil after
	// determineSources successfully returns.
	activeSrc = ru.Config.Collection.Active()

	if readOnlySrc {
		// The preflight skips the configured source when stdin has input,
		// as determineSources then makes @stdin the active source. Check
		// the source it did resolve, in case that wasn't @stdin after all.
		if err = checkReadOnlyConflict(ru, activeSrc); err != nil {
			return nil, false, err
		}
	}

	if err = applySourceOptions(cmd, activeSrc); err != nil {
		return nil, false, err
	}

	return activeSrc, readOnlySrc, nil
}

// checkReadOnlyConflict returns an error if src's location conflicts with
// --readonly, such as a DuckDB location with access_mode=READ_WRITE. It
// returns nil if src is nil. The check is generic: any driver implementing
// driver.ReadOnlyConflictDetector (currently only DuckDB) gets consulted. It
// opens nothing.
func checkReadOnlyConflict(ru *run.Run, src *source.Source) error {
	if src == nil {
		return nil
	}
	// A DriverFor error is deliberately not surfaced here: the check is
	// best-effort, and an unknown driver type gets a proper error elsewhere.
	drvr, err := ru.DriverRegistry.DriverFor(src.Type())
	if err != nil {
		return nil //nolint:nilerr
	}
	detector, ok := drvr.(driver.ReadOnlyConflictDetector)
	if !ok {
		return nil
	}
	if conflict, has := detector.DetectReadOnlyConflict(src.Location); has {
		return errz.Errorf("sql: --%s conflicts with %s in %s",
			flag.SQLReadOnly, conflict, src.Handle)
	}
	return nil
}

// execSQLPrint executes the SQL input, and prints its results. If there are several
// statements, they run as a script does. If there's one, and it has no results, the
// count of affected rows is printed instead.
func execSQLPrint(ctx context.Context, ru *run.Run, fromSrc *source.Source, srcMode driver.AccessMode) error {
	input := ru.Args[0]
	if err := checkDocumentSourceStmt(ru.Grips, fromSrc, input); err != nil {
		return errz.Wrap(err, "sql")
	}
	if !ru.Grips.IsSQLSource(fromSrc) {
		srcMode = driver.ModeReadOnlyExplicit
	}
	grip, err := ru.Grips.Open(ctx, fromSrc, srcMode)
	if err != nil {
		return err
	}

	if srcMode == driver.ModeReadOnlyExplicit {
		if err = checkReadOnlyEscape(grip, input); err != nil {
			return errz.Wrap(err, "sql")
		}
	}

	arg, err := splitSQLArg(grip.SQLDriver(), input)
	if err != nil {
		return errz.Wrap(err, "sql")
	}
	if arg.unsplit {
		return execSQLUnsplit(ctx, ru, fromSrc, grip, input)
	}
	if arg.several {
		return runScript(ctx, ru, fromSrc, grip, srcMode, strings.NewReader(input), libsq.ScriptOpts{Name: sqlArgName})
	}

	start := time.Now()
	res, err := libsq.ExecStmt(ctx, grip, arg.stmt, scriptRecordWriterFunc(ctx, ru))
	err = scriptDone(ctx, ru, err)
	switch {
	case errors.Is(err, libsq.ErrStmtClass):
		lg.FromContext(ctx).Debug("SQL input can't be run like a statement of a script", lga.Err, err)
		return execSQLUnsplit(ctx, ru, fromSrc, grip, input)
	case sqlsplit.IsClientDataError(err):
		return errz.Wrap(err, "sql")
	case err != nil:
		return err
	case res.Results > 0:
		if res.Affected > 0 {
			ru.DataWritten = true
			return nil
		}
		setDataWritten(ru, grip, arg.stmt.Text)
		return nil
	default:
		ru.DataWritten = true
		return ru.Writers.StmtExec.StmtExecuted(ctx, fromSrc, res.Affected, time.Since(start))
	}
}

// sqlArgName is the name of the SQL argument in errors, if it has several statements.
const sqlArgName = "<sql>"

// sqlArg is the SQL argument of "sq sql", as split by splitSQLArg.
type sqlArg struct {
	// stmt is the only statement, if there's one.
	stmt sqlsplit.Stmt

	// several is true if there's more than one statement.
	several bool

	// unsplit is true if it's not known what statements there are. There can be several
	// even so, if it's only the later ones that aren't known.
	unsplit bool
}

// splitSQLArg splits input into statements, by the rules of the database of drvr. If it
// can't, that's not an error: input may still be valid, for example because of a setting
// of the database. If it's not, the database's own error is better. The only error is for
// a statement that must not be sent to the database: see sqlsplit.NewClientDataError.
func splitSQLArg(drvr driver.SQLDriver, input string) (arg sqlArg, err error) {
	scripter, ok := drvr.(driver.Scripter)
	if !ok {
		return sqlArg{unsplit: true}, nil
	}
	support := scripter.ScriptSupport()
	splitter := sqlsplit.New(strings.NewReader(input), support.Rules)
	arg.stmt, err = splitter.Next()
	// Check all of it before any of it runs.
	for stmt := arg.stmt; err == nil; {
		if support.IsPartial != nil && support.IsPartial(stmt) {
			if arg.several {
				return sqlArg{several: true, unsplit: true}, nil
			}
			// Run it as one statement, with semicolons in its body. Don't trim it: in MySQL,
			// a nonbreaking space can be part of a name.
			arg.stmt.Lead, arg.stmt.Text = "", input
			return arg, nil
		}
		if stmt, err = splitter.Next(); err == nil {
			arg.several = true
		}
	}
	switch {
	case sqlsplit.IsClientDataError(err):
		return sqlArg{}, err
	case arg.stmt.Text == "" || !errors.Is(err, io.EOF):
		return sqlArg{unsplit: true}, nil
	}
	if arg.stmt.CopyData != nil && !arg.several {
		// Next has read the data.
		arg.stmt, err = sqlsplit.New(strings.NewReader(input), support.Rules).Next()
		return arg, err
	}
	return arg, nil
}

// execSQLUnsplit executes input as if it were one statement, whatever is in it. Arg grip
// is that of fromSrc.
func execSQLUnsplit(ctx context.Context, ru *run.Run, fromSrc *source.Source, grip driver.Grip, stmt string) error {
	// Detect if this is a query (SELECT) or statement (CREATE, INSERT, etc.)
	execMode, err := grip.SQLDriver().Dialect().ExecModeFor(stmt)
	if err != nil {
		return err
	}
	lg.FromContext(ctx).Debug("Determined SQL exec mode for SQL input", lga.Mode, execMode)

	if execMode != dialect.ExecModeQuery {
		if !ru.Grips.IsSQLSource(fromSrc) {
			return errz.Wrap(errDocumentSourceReadOnly(fromSrc), "sql")
		}

		// ExecModeExec: use DB.Exec (returns affected count, not rows)
		start := time.Now()
		affected, execErr := libsq.ExecSQL(ctx, grip, nil, stmt)
		elapsed := time.Since(start)
		if execErr != nil {
			return execErr
		}

		// Some databases (e.g. ClickHouse) don't reliably report rows
		// affected for DML. The raw protocol returns 0, which is misleading
		// because it implies "no rows were affected" when the truth is
		// "we don't know." Convert 0 to -1 so the output layer can display
		// an appropriate message.
		if grip.SQLDriver().Dialect().IsRowsAffectedUnsupported && affected == 0 {
			affected = dialect.RowsAffectedUnsupported
		}

		ru.DataWritten = true
		return ru.Writers.StmtExec.StmtExecuted(ctx, fromSrc, affected, elapsed)
	}

	// It can have several results, for example if it has several statements.
	start := time.Now()
	results, err := libsq.QueryResults(ctx, grip, stmt, scriptRecordWriterFunc(ctx, ru))
	if err = scriptDone(ctx, ru, err); err != nil {
		return err
	}
	if results > 0 {
		setDataWritten(ru, grip, stmt)
		return nil
	}
	ru.DataWritten = true
	return ru.Writers.StmtExec.StmtExecuted(ctx, fromSrc, dialect.RowsAffectedUnsupported, time.Since(start))
}

// setDataWritten sets ru.DataWritten for stmt, which has returned results, and can have
// changed something too. The number of affected rows doesn't always say so: for a CALL,
// it's not known.
func setDataWritten(ru *run.Run, grip driver.Grip, stmt string) {
	// Without an output file, nothing needs it, and stmt can be long.
	ru.DataWritten = ru.OutputFile != nil && stmtMayWrite(grip, stmt)
}

// stmtMayWrite returns true if stmt, which has returned results, isn't known to only read.
func stmtMayWrite(grip driver.Grip, stmt string) bool {
	d, ok := grip.SQLDriver().(driver.QueryWriteDetector)
	return !ok || d.QueryMayWrite(stmt, true)
}

// checkReadOnlyEscape returns an error if stmt could write to a database, although
// grip was opened with driver.ModeReadOnlyExplicit. See
// driver.ReadOnlyEscapeDetector.
func checkReadOnlyEscape(grip driver.Grip, stmt string) error {
	detector, ok := grip.SQLDriver().(driver.ReadOnlyEscapeDetector)
	if !ok {
		return nil
	}

	// The data of a document source is in another database.
	dbSrc, _ := grip.BackingSource()
	escape, err := detector.DetectReadOnlyEscape(dbSrc.Location, stmt)
	if err != nil {
		return err
	}
	if escape != "" {
		return errz.Errorf("%s is opened read-only, but the SQL %s", grip.Source().Handle, escape)
	}
	return nil
}

// checkDocumentSourceStmt returns an error if src is a document source (CSV,
// JSON, XLSX, etc.) and stmt isn't a query. A document source is ingested
// into a SQL cache, but it's read-only as a source: see
// errDocumentSourceReadOnly. The check gives a clear error before src is
// opened, but it isn't what protects the cache. Some statements that write
// are classified as queries, such as "WITH ... DELETE ... RETURNING". They
// fail because the ingest DB is reopened read-only after the ingest, if its
// driver can do that: see driver.ReadOnlyReopener.
//
// A Parquet file isn't ingested: DuckDB reads it in place, through an in-memory
// database that can't be read-only. For that, this check is the protection, so
// it uses DuckDB's rules, and checks all the statements in stmt.
func checkDocumentSourceStmt(grips *driver.Grips, src *source.Source, stmt string) error {
	if grips.IsSQLSource(src) {
		return nil
	}
	if src.Type() == drivertype.Parquet {
		if !duckdb.OnlyQueries(stmt) {
			return errDocumentSourceReadOnly(src)
		}
		return nil
	}
	// An error is for a query such as "(SELECT 1)", or for text that isn't SQL.
	if execMode, err := dialect.DefaultExecModeFor(stmt); err == nil && execMode != dialect.ExecModeQuery {
		return errDocumentSourceReadOnly(src)
	}
	return nil
}

// errDocumentSourceReadOnly returns the error for a non-query statement
// attempted against a document source such as CSV or JSON. Most document
// sources are ingested into a backing SQL cache for querying, but writes
// to that cache are rejected: they would not modify the source document,
// and would make later query results differ from the document's contents.
func errDocumentSourceReadOnly(src *source.Source) error {
	return errz.Errorf("document source %s (%s) is read-only: only queries are supported",
		src.Handle, src.Type())
}

// checkInsertOneStmt returns an error if input, the SQL for --insert, has several
// statements, or has one that must not be sent to the database. Arg drvr is that of the
// database that they would run against.
func checkInsertOneStmt(drvr driver.SQLDriver, input string) error {
	arg, err := splitSQLArg(drvr, input)
	switch {
	case err != nil:
		return errz.Wrap(err, "sql")
	case arg.several:
		return errz.Errorf("sql: --%s can't be used with several statements", flag.Insert)
	case arg.unsplit:
		return nil
	}
	if scripter, ok := drvr.(driver.Scripter); ok {
		// Another error is for a statement that can still be valid.
		if _, err = scripter.ScriptSupport().Classify(arg.stmt); sqlsplit.IsClientDataError(err) {
			return errz.Wrap(err, "sql")
		}
	}
	return nil
}

// execSQLInsert executes the SQL and inserts resulting records
// into destTbl in destSrc. readOnlySrc controls whether the source
// (fromSrc) is opened READ_ONLY; the destination is always opened
// READ_WRITE so the INSERT can succeed.
func execSQLInsert(ctx context.Context, ru *run.Run,
	fromSrc, destSrc *source.Source, destTbl string, readOnlySrc bool,
) error {
	args := ru.Args
	grips := ru.Grips
	ctx, cancelFn := context.WithCancel(ctx)
	defer cancelFn()

	if err := checkDocumentSourceStmt(grips, fromSrc, args[0]); err != nil {
		return errz.Wrap(err, "sql")
	}

	if grips.IsSQLSource(fromSrc) {
		// Check this before opening anything.
		fromDrvr, err := ru.DriverRegistry.SQLDriverFor(fromSrc.Type())
		if err != nil {
			return err
		}
		if err = checkInsertOneStmt(fromDrvr, args[0]); err != nil {
			return err
		}
	}

	// DuckDB can't open one file read-only for the source and read-write for
	// the destination. Its own error for that is hard to understand.
	if readOnlySrc && fromSrc.Handle == destSrc.Handle && fromSrc.Type() == drivertype.DuckDB {
		return errz.Errorf("sql: --%s can't be used with --%s into the same DuckDB source: %s",
			flag.SQLReadOnly, flag.Insert, fromSrc.Handle)
	}

	// A destination that isn't embedded SQL (SQLite, DuckDB) is opened here,
	// before the source, and an embedded SQL one only once the query has
	// scanned its first row.
	// See newInsertDestOpener.
	//
	// Note: We don't need to worry about closing the grips because they are
	// closed by grips.Close, which is invoked by ru.Close, and ru is closed
	// further up the stack.
	destDrvr, openDest, err := newInsertDestOpener(ctx, grips, destSrc)
	if err != nil {
		return err
	}

	// The source is read: open it read-only so inserting from a read-only
	// source works. Three exceptions: --readonly forces an explicit read-only
	// open, even for a self-insert (fromSrc shares destSrc's handle), because
	// SQL that returns rows can also write; any other self-insert opens
	// read-write so that it and the destination share one cached grip (DuckDB
	// can't open one file read-only and read-write at once); and a document
	// source, whose ingested data must not change, gets an explicit read-only
	// open. A self-insert from a SQLite file that doesn't exist creates the
	// file here, unless --readonly is set, even if the query then fails: see
	// execSLQInsert.
	srcMode := driver.ModeReadOnly
	switch {
	case readOnlySrc:
		srcMode = driver.ModeReadOnlyExplicit
	case fromSrc.Handle == destSrc.Handle:
		srcMode = driver.ModeReadWrite
	case !grips.IsSQLSource(fromSrc):
		srcMode = driver.ModeReadOnlyExplicit
	}

	fromGrip, err := grips.Open(ctx, fromSrc, srcMode)
	if err != nil {
		return err
	}
	if srcMode == driver.ModeReadOnlyExplicit {
		if err = checkReadOnlyEscape(fromGrip, args[0]); err != nil {
			return errz.Wrap(err, "sql")
		}
	}

	if err = checkInsertOneStmt(fromGrip.SQLDriver(), args[0]); err != nil {
		return err
	}

	// Refuse statements such as DELETE before they run, since they could change
	// the source but return nothing to insert. ExecModeFor alone isn't enough,
	// because it classes some input that returns rows as a statement, such as
	// "DECLARE ...; SELECT ..." or "DELETE ... RETURNING". Other input still
	// runs, and QuerySQL returns an error if it returns no columns.
	if fromGrip.SQLDriver().Dialect().NeverReturnsRows(args[0]) {
		return errz.Errorf("sql: --%s requires a query, but the input is a statement", flag.Insert)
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
	queryErr := libsq.QuerySQL(ctx, fromGrip, nil, inserter, nil, args[0])
	affected, waitErr := inserter.Wait() // Stop for the writer to finish processing
	elapsed := time.Since(start)
	if err := joinWriterErr(queryErr, waitErr); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			err = canceledInsertErr(fromGrip, args[0], queryErr, err)
		}
		return errz.Wrapf(err, "insert %s.%s failed", destSrc.Handle, destTbl)
	}

	lg.FromContext(ctx).Debug("Rows inserted", lga.Target, source.Target(destSrc, destTbl),
		lga.Count, affected, lga.Elapsed, elapsed)

	ru.DataWritten = true
	return ru.Writers.RecordInsert.RecordsInserted(ctx, destSrc, destTbl, affected, elapsed)
}

// canceledInsertErr returns the error to report for an --insert that ended with err after
// the user interrupted sq. That's err, unless query may have changed its source. For
// example, if it's a DELETE ... RETURNING, its rows can be gone from the source, although
// they weren't inserted. Arg queryErr is the error of query itself, and grip is that of
// its source.
func canceledInsertErr(grip driver.Grip, query string, queryErr, err error) error {
	if !errors.Is(err, context.Canceled) || !stmtMayWrite(grip, query) {
		return err
	}
	if queryErr != nil && !errz.Has[*driver.CanceledWriteError](queryErr) {
		return err // The query didn't save anything.
	}
	if pwe, ok := errors.AsType[*libsq.PartialWriteError](err); ok {
		pwe.SourceMayHaveChanged = true
	}
	return driver.NewCanceledWriteError(err)
}
