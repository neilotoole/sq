package cli

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func newSQLCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sql QUERY|STMT",
		Short: "Execute DB-native SQL query or statement",
		Long: `Execute a SQL query or statement against the active source using the
source's SQL dialect. Use flag --src=@HANDLE to specify an alternative
source.`,
		RunE: execSQL,
		Example: `  # Select from active source
  $ sq sql 'SELECT * FROM actor'

  # Select from a specified source
  $ sq sql --src=@sakila_pg 'SELECT * FROM actor'

  # Drop table @sakila_pg.actor
  $ sq sql --src=@sakila_pg 'DROP TABLE actor'

  # Select from active source and write results to @sakila_ms.actor
  $ sq sql 'SELECT * FROM actor' --insert=@sakila_ms.actor`,
	}

	addQueryCmdFlags(cmd)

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

	// --readonly / --ro: opt the raw-SQL command into read-only mode for
	// the source. When set, peek at the would-be active source and surface
	// the URL-conflict error preemptively, before determineSources does any
	// validation pre-open or secret resolution. The driver also refuses an
	// explicit read-only open against access_mode=READ_WRITE (see duckdb
	// doOpen), so the conflict can't slip through; surfacing it here just
	// fails fast, before that work. The check is generic: any driver
	// implementing driver.ReadOnlyConflictDetector (currently only DuckDB)
	// gets consulted, rather than hardcoding a driver type here.
	readOnlySrc := cmdFlagIsSetTrue(cmd, flag.SQLReadOnly) ||
		cmdFlagIsSetTrue(cmd, flag.SQLReadOnlyAlias)
	if readOnlySrc {
		if peek := peekActiveSrc(cmd, ru.Config.Collection); peek != nil {
			// A DriverFor error is deliberately not surfaced here: the peek
			// is a best-effort early check, and an unknown driver type gets
			// a proper error from determineSources below.
			if drvr, drvrErr := ru.DriverRegistry.DriverFor(peek.Type); drvrErr == nil {
				if detector, ok := drvr.(driver.ReadOnlyConflictDetector); ok {
					if conflict, has := detector.DetectReadOnlyConflict(peek.Location); has {
						return errz.Errorf("sql: --%s conflicts with %s in %s",
							flag.SQLReadOnly, conflict, peek.Handle)
					}
				}
			}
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
	if err := checkInsertDestWritable(ru); err != nil {
		return err
	}

	err := determineSources(ctx, ru, true, validationMode, nil)
	if err != nil {
		return err
	}

	coll := ru.Config.Collection
	// activeSrc is guaranteed to be non-nil after
	// determineSources successfully returns.
	activeSrc := coll.Active()

	if err = applySourceOptions(cmd, activeSrc); err != nil {
		return err
	}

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

	return execSQLInsert(ctx, ru, activeSrc, destSrc, destTbl, readOnlySrc)
}

// execSQLPrint executes the SQL input, and either prints the resulting records
// (if the SQL input is a query), or executes the SQL input statement and prints
// the count of affected rows from the statement execution.
func execSQLPrint(ctx context.Context, ru *run.Run, fromSrc *source.Source, srcMode driver.AccessMode) error {
	args := ru.Args
	stmt := args[0]

	// A document source (CSV, JSON, XLSX, etc.) is ingested into a backing
	// SQL cache, but it is read-only as a source: sq sql must not execute
	// DML/DDL against that cache, since it would change later query results
	// even though the document itself is untouched. Reject non-query
	// statements before opening the grip, so no cache is created or
	// modified. The dialect check after open below also catches any
	// source-specific classification after the backing grip is known.
	isSQLSource := ru.Grips.IsSQLSource(fromSrc)
	if !isSQLSource {
		execMode, err := dialect.DefaultExecModeFor(stmt)
		if err != nil {
			return err
		}
		if execMode != dialect.ExecModeQuery {
			return errDocumentSourceReadOnly(fromSrc, stmt)
		}
	}

	grip, err := ru.Grips.Open(ctx, fromSrc, srcMode)
	if err != nil {
		return err
	}

	// Detect if this is a query (SELECT) or statement (CREATE, INSERT, etc.)
	execMode, err := grip.SQLDriver().Dialect().ExecModeFor(stmt)
	if err != nil {
		return err
	}
	lg.FromContext(ctx).Debug("Determined SQL exec mode for SQL input", lga.Mode, execMode)

	if execMode != dialect.ExecModeQuery {
		if !isSQLSource {
			return errDocumentSourceReadOnly(fromSrc, stmt)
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

		return ru.Writers.StmtExec.StmtExecuted(ctx, fromSrc, affected, elapsed)
	}

	// This is a query, use QuerySQL
	recw := output.NewRecordWriterAdapter(ctx, ru.Writers.Record)
	var (
		queryDB sqlz.DB
		conn    *sql.Conn
	)
	if !isSQLSource && grip.SQLDriver().Dialect().Type == drivertype.SQLite {
		// Defence in depth for the document ingest cache: the dialect
		// classifier returns ExecModeQuery for any statement beginning with
		// WITH, including SQLite DML such as "WITH cte AS (...) DELETE ...".
		// Run the query on a dedicated connection with SQLite's query_only
		// pragma set, so even a misclassified write fails at the database
		// without mutating the cache.
		db, dbErr := grip.DB(ctx)
		if dbErr != nil {
			return dbErr
		}
		var connErr error
		conn, connErr = db.Conn(ctx)
		if connErr != nil {
			return connErr
		}
		if _, pragmaErr := conn.ExecContext(ctx, "PRAGMA query_only = ON"); pragmaErr != nil {
			_ = conn.Close()
			return pragmaErr
		}
		defer func() {
			// If the query left rows open (see QuerySQL), conn was set to nil
			// and must not be closed: closing would block forever.
			if conn == nil {
				return
			}
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA query_only = OFF")
			_ = conn.Close()
		}()
		queryDB = conn
	}

	err = libsq.QuerySQL(ctx, grip, queryDB, recw, nil, stmt)
	if err != nil {
		if conn != nil && errz.Has[*libsq.RowsLeakedError](err) {
			conn = nil
		}
		return err
	}
	_, err = recw.Wait() // Stop for the writer to finish processing
	return err
}

// errDocumentSourceReadOnly returns the error for a non-query statement
// attempted against a document source such as CSV or JSON. Document
// sources are ingested into a backing SQL cache for querying, but writes
// to that cache are rejected: they would not modify the source document,
// and would make later query results differ from the document's contents.
func errDocumentSourceReadOnly(src *source.Source, stmt string) error {
	return errz.Errorf(
		"sql: document source %s (%s) is read-only: only queries are supported; refusing statement %q",
		src.Handle, src.Type, stmt)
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
	// source works. Two exceptions: a self-insert (fromSrc shares destSrc's
	// handle) opens read-write so that it and the destination share one
	// cached grip (DuckDB can't open one file read-only and read-write at
	// once); and --readonly forces an explicit read-only open. A self-insert
	// from a SQLite file that doesn't exist creates the file here, even if
	// the query then fails: see execSLQInsert.
	srcMode := driver.ModeReadOnly
	switch {
	case fromSrc.Handle == destSrc.Handle:
		srcMode = driver.ModeReadWrite
	case readOnlySrc:
		srcMode = driver.ModeReadOnlyExplicit
	}

	fromGrip, err := grips.Open(ctx, fromSrc, srcMode)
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
	queryErr := libsq.QuerySQL(ctx, fromGrip, nil, inserter, nil, args[0])
	affected, waitErr := inserter.Wait() // Stop for the writer to finish processing
	elapsed := time.Since(start)
	if queryErr != nil {
		return errz.Wrapf(joinWriterErr(queryErr, waitErr), "insert to {%s} failed",
			source.Target(destSrc, destTbl))
	}
	if waitErr != nil {
		return errz.Wrapf(waitErr, "insert %s.%s failed", destSrc.Handle, destTbl)
	}

	lg.FromContext(ctx).Debug("Rows inserted", lga.Target, source.Target(destSrc, destTbl),
		lga.Count, affected, lga.Elapsed, elapsed)

	return ru.Writers.RecordInsert.RecordsInserted(ctx, destSrc, destTbl, affected, elapsed)
}
