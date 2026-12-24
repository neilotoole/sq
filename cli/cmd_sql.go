package cli

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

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
		if err := checkReadOnlyConflict(ru, peekActiveSrc(ru)); err != nil {
			return err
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

	if readOnlySrc {
		// The preflight skips the configured source when stdin has input,
		// as determineSources then makes @stdin the active source. Check
		// the source it did resolve, in case that wasn't @stdin after all.
		if err = checkReadOnlyConflict(ru, activeSrc); err != nil {
			return err
		}
	}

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
	drvr, err := ru.DriverRegistry.DriverFor(src.Type)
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

// execSQLPrint executes the SQL input, and either prints the resulting records
// (if the SQL input is a query), or executes the SQL input statement and prints
// the count of affected rows from the statement execution.
func execSQLPrint(ctx context.Context, ru *run.Run, fromSrc *source.Source, srcMode driver.AccessMode) error {
	args := ru.Args
	stmt := args[0]

	// A document source (CSV, JSON, XLSX, etc.) is ingested into a backing
	// SQL cache, but it is read-only as a source: sq sql must not execute
	// DML/DDL against that cache, since it would change later query results
	// even though the document itself is untouched. Reject multiple
	// statements and non-query statements before opening the grip, so no
	// cache is created or modified. The dialect check after open below also
	// catches any source-specific classification after the backing grip is
	// known.
	isSQLSource := ru.Grips.IsSQLSource(fromSrc)
	if !isSQLSource {
		if len(splitSQLStatements(stmt)) > 1 {
			return errDocumentSourceMultipleStatements(fromSrc)
		}
		execMode, err := dialect.DefaultExecModeFor(stmt)
		if err != nil {
			return err
		}
		if execMode != dialect.ExecModeQuery {
			return errDocumentSourceReadOnly(fromSrc)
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
			return errDocumentSourceReadOnly(fromSrc)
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
	var queryDB sqlz.DB
	if !isSQLSource && grip.SQLDriver().Dialect().Type == drivertype.SQLite {
		// Defense in depth for the document ingest cache: run the query on a
		// separate SQLite connection opened with mode=ro, rather than the
		// read-write backing grip. User SQL cannot toggle a read-only file
		// connection the way it can PRAGMA query_only, so even a query the
		// dialect classifier misclassifies (such as WITH-prefixed DML) cannot
		// write the cache.
		roDB, dbErr := openDocumentCacheReadOnly(ctx, grip)
		if dbErr != nil {
			return dbErr
		}
		defer func() { _ = roDB.Close() }()
		queryDB = roDB
	}

	err = libsq.QuerySQL(ctx, grip, queryDB, recw, nil, stmt)
	if err != nil {
		return err
	}
	_, err = recw.Wait() // Stop for the writer to finish processing
	return err
}

// openDocumentCacheReadOnly opens a new SQLite connection to grip's backing
// ingest cache DB in read-only mode. The caller must close the returned DB.
func openDocumentCacheReadOnly(ctx context.Context, grip driver.Grip) (*sql.DB, error) {
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, err
	}

	var path string
	err = db.QueryRowContext(ctx,
		"SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&path)
	if err != nil {
		return nil, errz.Wrapf(err, "get ingest cache path for %s", grip.Source().Handle)
	}
	if path == "" {
		return nil, errz.Errorf("get ingest cache path for %s: empty database path", grip.Source().Handle)
	}

	roDB, err := sql.Open("sqlite3", readOnlyFileURI(path))
	if err != nil {
		return nil, errz.Wrapf(err, "open read-only ingest cache for %s", grip.Source().Handle)
	}
	roDB.SetMaxOpenConns(1)
	return roDB, nil
}

// readOnlyFileURI returns a SQLite "file:" URI that opens the database file
// at path read-only. The path must be absolute, as pragma_database_list
// reports it. A Windows path such as C:\sq\cache.db gets a leading slash, as
// in file:///C:/sq/cache.db?mode=ro. Without it, the URI is
// file://C:/sq/cache.db, and SQLite rejects "C:" as the URI authority.
func readOnlyFileURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro"}
	return u.String()
}

// errDocumentSourceReadOnly returns the error for a non-query statement
// attempted against a document source such as CSV or JSON. Document
// sources are ingested into a backing SQL cache for querying, but writes
// to that cache are rejected: they would not modify the source document,
// and would make later query results differ from the document's contents.
func errDocumentSourceReadOnly(src *source.Source) error {
	return errz.Errorf("sql: document source %s (%s) is read-only: only queries are supported",
		src.Handle, src.Type)
}

// errDocumentSourceMultipleStatements returns the error for multi-statement
// SQL input against a document source.
func errDocumentSourceMultipleStatements(src *source.Source) error {
	return errz.Errorf("sql: document source %s (%s) is read-only: multiple statements are not supported",
		src.Handle, src.Type)
}

// splitSQLStatements splits text into statements at top-level semicolons,
// ignoring semicolons inside string literals (including dollar-quoted
// strings such as $$a;b$$), quoted identifiers, and comments. Empty or
// comment-only segments are omitted. It is used to refuse multi-statement
// input for document sources; the returned statements are only counted, not
// executed.
func splitSQLStatements(text string) []string {
	var (
		stmts   []string
		start   int
		hasCode bool
	)
	flush := func(end int) {
		if hasCode {
			stmts = append(stmts, strings.TrimSpace(text[start:end]))
		}
		hasCode = false
	}
	for i := 0; i < len(text); {
		switch text[i] {
		case '\'', '"', '`':
			hasCode = true
			i = skipSQLQuoted(text, i, text[i])
		case '[':
			hasCode = true
			i = skipSQLBracket(text, i)
		case '$':
			hasCode = true
			if i > 0 && isSQLIdentByte(text[i-1]) {
				// A $ inside an identifier, such as a$b, doesn't open a
				// dollar-quoted string.
				i++
				continue
			}
			i = skipSQLDollarQuoted(text, i)
		case '-':
			if i+1 < len(text) && text[i+1] == '-' {
				i = skipSQLLineComment(text, i+2)
				continue
			}
			hasCode = true
			i++
		case '/':
			if i+1 < len(text) && text[i+1] == '*' {
				i = skipSQLBlockComment(text, i+2)
				continue
			}
			hasCode = true
			i++
		case ';':
			flush(i)
			i++
			start = i
		default:
			if !isSQLSpace(text[i]) {
				hasCode = true
			}
			i++
		}
	}
	flush(len(text))
	return stmts
}

// skipSQLQuoted returns the index just past the quoted token starting at i,
// where quote is the opening quote byte. Doubled quote bytes are escapes.
func skipSQLQuoted(s string, i int, quote byte) int {
	for i++; i < len(s); {
		if s[i] != quote {
			i++
			continue
		}
		i++
		if i < len(s) && s[i] == quote {
			i++
			continue
		}
		return i
	}
	return i
}

// skipSQLBracket returns the index just past the bracketed identifier
// starting at i.
func skipSQLBracket(s string, i int) int {
	for i++; i < len(s); i++ {
		if s[i] == ']' {
			return i + 1
		}
	}
	return i
}

// skipSQLDollarQuoted returns the index just past the dollar-quoted string
// ($$...$$ or $tag$...$tag$) starting at i. DuckDB has dollar-quoted
// strings, and the ingest cache can be DuckDB, if it's the scratch source.
// SQLite, the default cache, doesn't: it reads $a as a parameter, so a
// query that this treats as one statement then fails for its missing
// argument, before it runs. If the $ at i doesn't open a dollar-quoted
// string, such as the $1 of a positional parameter, it returns i+1.
func skipSQLDollarQuoted(s string, i int) int {
	j := i + 1
	for j < len(s) && isSQLDollarTagByte(s[j], j == i+1) {
		j++
	}
	if j >= len(s) || s[j] != '$' {
		return i + 1
	}
	delim := s[i : j+1]
	end := strings.Index(s[j+1:], delim)
	if end < 0 {
		return len(s)
	}
	return j + 1 + end + len(delim)
}

// isSQLDollarTagByte reports whether b can appear in the tag of a
// dollar-quoted string. A tag follows the rules of an unquoted identifier,
// except that it can't contain a $. Like an identifier, it can't start with
// a digit. A byte of a non-ASCII UTF-8 character counts as a letter.
func isSQLDollarTagByte(b byte, first bool) bool {
	switch {
	case b == '_', b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= utf8.RuneSelf:
		return true
	case b >= '0' && b <= '9':
		return !first
	}
	return false
}

// isSQLIdentByte reports whether b can appear in an unquoted identifier,
// $ included, as in a$b.
func isSQLIdentByte(b byte) bool {
	return b == '$' || isSQLDollarTagByte(b, false)
}

// skipSQLLineComment returns the index of the newline ending the -- comment
// that starts before i, or len(s) if there is none.
func skipSQLLineComment(s string, i int) int {
	for i < len(s) && s[i] != '\n' {
		i++
	}
	return i
}

// skipSQLBlockComment returns the index just past the */ ending the /*
// comment that starts before i, or len(s) if it is unterminated.
func skipSQLBlockComment(s string, i int) int {
	for i+1 < len(s) {
		if s[i] == '*' && s[i+1] == '/' {
			return i + 2
		}
		i++
	}
	return len(s)
}

func isSQLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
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

	// Refuse a statement such as DELETE before it runs, since it could change
	// the source but return nothing to insert. ExecModeFor returns an error for
	// input that it can't classify, which includes a parenthesized SELECT, so
	// that input still runs. If it returns no columns, QuerySQL returns an error.
	execMode, modeErr := fromGrip.SQLDriver().Dialect().ExecModeFor(args[0])
	if modeErr == nil && execMode != dialect.ExecModeQuery {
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
