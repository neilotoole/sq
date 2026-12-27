package libsq

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// ScriptOpts are the options for ExecScript.
type ScriptOpts struct {
	// CheckStmt, if non-nil, is called with each statement before it runs. An
	// error ends the script.
	CheckStmt func(stmt string) error

	// NewRecordWriter returns the writer for the script's nth result, from 1. An
	// error ends the script. For a statement that changes data and returns rows,
	// it's called before the statement runs. For others, it's called once the
	// database has returned the columns, because some have none.
	NewRecordWriter func(n int) (RecordWriter, error)

	// Name identifies the script in errors, such as "schema.sql".
	Name string

	// Size is the size of the script in bytes, or zero if it's not known. With
	// it, the progress bar shows how much of the script has run.
	Size int64
}

// ScriptResult says what a script did.
type ScriptResult struct {
	// Stmts is the number of statements that completed.
	Stmts int

	// Results is the number of results, including any without records. A
	// statement that returns no columns has no result.
	Results int

	// Affected is the total number of rows inserted, updated and deleted, other
	// than those that the script then rolled back. It's
	// dialect.RowsAffectedUnsupported if the database doesn't report that.
	Affected int64
}

// ScriptError is the error of a script that failed at one of its statements.
// The statements before it completed.
type ScriptError struct {
	// Cause is the error that ended the script.
	Cause error

	// Name is ScriptOpts.Name.
	Name string

	// Line is the line that the statement starts on, from 1. If the script
	// couldn't be split, it's the line where the problem starts.
	Line int

	// Stmt is the statement's position in the script, from 1.
	Stmt int
}

// Error implements error. It's the Report, followed by the Cause.
func (e *ScriptError) Error() string {
	return e.Report() + ": " + e.Cause.Error()
}

// Report returns where the script failed, without the cause.
func (e *ScriptError) Report() string {
	return fmt.Sprintf("%s:%d: statement %d failed (%d completed)", e.Name, e.Line, e.Stmt, e.Completed())
}

// Completed returns the number of statements that completed.
func (e *ScriptError) Completed() int { return e.Stmt - 1 }

// Unwrap returns Cause.
func (e *ScriptError) Unwrap() error { return e.Cause }

// ExecScript runs the statements of the SQL script in r, in order, against
// grip, and stops at the first error. The dialect of grip must have
// dialect.Dialect.Script.
//
// All statements run on one connection, so a transaction, temporary table or
// setting in the script applies to its later statements. The connection isn't
// used again. ExecScript doesn't run the script in a transaction: if the script
// fails, what it already committed stays. But no change is kept from the
// statement that failed, including if its rows couldn't be written. The exception
// is what the statement itself committed, as a procedure can. It's an error if
// the script leaves a transaction open, because its changes are lost.
//
// The returned ScriptResult is valid even if there's an error. If a statement
// failed, or couldn't be read, the error contains a *ScriptError. The caller is
// responsible for closing grip.
//
// See also: ExecSQL, QuerySQL.
func ExecScript(ctx context.Context, grip driver.Grip, r io.Reader, opts ScriptOpts) (res ScriptResult, err error) {
	log := lg.FromContext(ctx)
	dlct := grip.SQLDriver().Dialect()
	if dlct.Script == nil {
		return res, errz.Errorf("SQL scripts are not supported for %s", dlct.Type)
	}
	if dlct.IsRowsAffectedUnsupported {
		res.Affected = dialect.RowsAffectedUnsupported
	}

	db, err := grip.DB(ctx)
	if err != nil {
		return res, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return res, errz.Err(err)
	}
	defer func() { closeQueryConn(log, conn, err) }()

	bar := newScriptBar(ctx, opts.Size)
	defer bar.Stop()

	x := &scriptExec{
		grip: grip,
		dlct: dlct,
		conn: conn,
		opts: opts,
		res:  &res,
		bar:  bar,
	}
	if arger, ok := grip.SQLDriver().(driver.ScriptQueryArger); ok {
		if x.queryArgs, err = arger.ScriptQueryArgs(conn); err != nil {
			return res, err
		}
	}
	// The script has one progress bar, not one for each statement.
	stmtCtx := progress.NewContext(ctx, nil)
	splitter := sqlsplit.New(r, dlct.Script)
	for {
		stmt, stmtErr := splitter.Next()
		if ctx.Err() != nil {
			// The end of the input may only be due to the cancellation.
			stmtErr = ctx.Err()
		}
		if errors.Is(stmtErr, io.EOF) {
			break
		}
		if stmtErr == nil {
			stmtErr = x.exec(stmtCtx, stmt)
		}
		if stmtErr != nil {
			logScriptStmt(log, stmt, stmtErr)
			return res, errz.Err(&ScriptError{Cause: stmtErr, Name: opts.Name, Line: stmt.Line, Stmt: stmt.Ordinal})
		}
		res.Stmts++
		bar.stmtDone(splitter.Offset())
	}

	if res.Stmts == 0 {
		return res, errz.Errorf("%s: no SQL statements", opts.Name)
	}
	if detector, ok := grip.SQLDriver().(driver.OpenTxDetector); ok {
		open, txErr := detector.HasOpenTx(ctx, conn)
		if txErr != nil {
			return res, txErr
		}
		if open {
			return res, errz.Errorf("%s: transaction not committed: its changes were rolled back", opts.Name)
		}
	}
	return res, nil
}

// logScriptStmt logs a statement that failed. The error that the user sees
// doesn't have its text, which can be very long.
func logScriptStmt(log *slog.Logger, stmt sqlsplit.Stmt, err error) {
	const maxLen = 1000
	text := stmt.Text[:min(len(stmt.Text), maxLen*4)] // Up to four bytes per character.
	log.Debug("Script statement failed", lga.SQL, stringz.Ellipsify(text, maxLen), lga.Err, err)
}

// scriptExec runs the statements of a script for ExecScript.
type scriptExec struct {
	grip driver.Grip
	conn *sql.Conn
	res  *ScriptResult
	bar  *scriptBar
	tx   scriptTx
	opts ScriptOpts

	// queryArgs is from driver.ScriptQueryArger.
	queryArgs []any

	dlct dialect.Dialect
}

func (x *scriptExec) exec(ctx context.Context, stmt sqlsplit.Stmt) error {
	if x.opts.CheckStmt != nil {
		if err := x.opts.CheckStmt(stmt.Text); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}

	// Databases report a count for other statements too, but it can mean
	// something else. SQLite's is that of the last statement that changed rows.
	var changesRows bool
	var err error
	switch stmt.Verb {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE", "TRUNCATE", "LOAD":
		changesRows = true
	case "COPY":
		var toStdout bool
		if changesRows, toStdout, err = copyTarget(stmt, x.dlct.Script); err != nil {
			return err
		}
		if toStdout && x.dlct.Script.CopyData {
			return errz.New("COPY ... TO STDOUT is not supported")
		}
	default:
	}

	var affected int64
	switch {
	case stmt.CopyData != nil:
		affected, err = x.copyIn(ctx, stmt)
	case x.isQuery(stmt, changesRows):
		affected, err = x.query(ctx, stmt, changesRows)
	default:
		affected, err = x.execStmt(ctx, stmt.Text)
	}
	if err != nil {
		return err
	}
	if x.dlct.IsRowsAffectedUnsupported {
		affected = 0
	}
	if changesRows {
		x.res.Affected += max(affected, 0)
	}
	x.res.Affected, err = x.tx.executed(stmt, x.dlct, x.res.Affected)
	return err
}

// copyTarget says where stmt, which is a COPY, copies to. If it's like "COPY t
// FROM 'x.csv'", intoTable is true. The other kind, "COPY t TO 'x.csv'", changes
// no rows in the database. If it's like "COPY t TO STDOUT", toStdout is true.
func copyTarget(stmt sqlsplit.Stmt, rules *sqlsplit.Rules) (intoTable, toStdout bool, err error) {
	toks, err := sqlsplit.Tokens(stmt.Text, rules)
	if err != nil {
		return false, false, err
	}
	var depth int
	for i, tok := range toks {
		switch {
		case tok == "(":
			depth++
		case tok == ")":
			depth--
		case depth > 0:
		case strings.EqualFold(tok, "FROM"):
			return true, false, nil
		case strings.EqualFold(tok, "TO"):
			return false, i+1 < len(toks) && sqlsplit.IsStdio(toks[i+1]), nil
		}
	}
	return false, false, nil
}

// changesRowsInWith returns true if a query in the WITH clause of stmt can change
// rows, as in "WITH x AS (DELETE FROM t RETURNING a) SELECT a FROM x". It can
// return true for other statements, such as one with a column that's named
// "delete".
func changesRowsInWith(stmt sqlsplit.Stmt, rules *sqlsplit.Rules) (bool, error) {
	if len(stmt.Text) < 4 || !strings.EqualFold(stmt.Text[:4], "WITH") {
		return false, nil
	}
	toks, err := sqlsplit.Tokens(stmt.Text, rules)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(toks, func(tok string) bool {
		switch strings.ToUpper(tok) {
		case "INSERT", "UPDATE", "DELETE", "MERGE":
			return true
		default:
			return false
		}
	}), nil
}

// mayHaveNoResult returns true if whether stmt returns rows depends on more than
// its verb. For example, "PRAGMA journal_mode=WAL" does in SQLite, but "PRAGMA
// foreign_keys=ON" doesn't.
func mayHaveNoResult(stmt sqlsplit.Stmt) bool {
	return stmt.Verb == "PRAGMA" || stmt.Verb == "CALL" || stmt.Verb == "EXECUTE"
}

// isQuery returns true if stmt can return rows.
func (x *scriptExec) isQuery(stmt sqlsplit.Stmt, changesRows bool) bool {
	if changesRows {
		return stmt.Returning
	}
	if mayHaveNoResult(stmt) || stmt.Verb == "" {
		// Without a verb, it's a query such as "(SELECT 1)", or not a statement.
		return true
	}
	text := stmt.Text
	if strings.HasPrefix(text, "/*") {
		// It's a statement in a comment, such as "/*!80000 SELECT 1 */".
		text = stmt.Verb
	}
	// The error is for text that isn't a statement. The database's own error for
	// that is better.
	mode, err := x.dlct.ExecModeFor(text)
	return err == nil && mode == dialect.ExecModeQuery
}

func (x *scriptExec) execStmt(ctx context.Context, stmt string) (affected int64, err error) {
	errw := x.grip.SQLDriver().ErrWrapFunc()
	result, err := x.conn.ExecContext(ctx, stmt)
	if err != nil {
		if ctx.Err() != nil {
			// The database's error may not say that it was canceled.
			return 0, ctx.Err()
		}
		return 0, errw(err)
	}
	affected, err = result.RowsAffected()
	return affected, errw(err)
}

// copyIn runs stmt with its CopyData.
func (x *scriptExec) copyIn(ctx context.Context, stmt sqlsplit.Stmt) (affected int64, err error) {
	copier, ok := x.grip.SQLDriver().(driver.CopyInExecer)
	if !ok {
		return 0, errz.Errorf("%s: COPY ... FROM STDIN is not supported", x.dlct.Type)
	}
	affected, err = copier.ExecCopyIn(ctx, x.conn, stmt.Text, x.bar.copyReader(stmt.CopyData))
	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if dataErr := stmt.CopyData.Err(); dataErr != nil {
		// The database's error only repeats it.
		return 0, dataErr
	}
	return affected, err
}

// query runs stmt, and returns the number of records written. Arg changesRows is
// true if stmt also changes data.
func (x *scriptExec) query(ctx context.Context, stmt sqlsplit.Stmt, changesRows bool) (written int64, err error) {
	if !changesRows {
		if changesRows, err = changesRowsInWith(stmt, x.dlct.Script); err != nil {
			return 0, err
		}
	}
	newWriter := func() (RecordWriter, error) {
		return x.opts.NewRecordWriter(x.res.Results + 1)
	}
	if changesRows {
		// The database can make all of the changes before it returns a row, so
		// it would be too late to find out that there's no writer.
		w, wErr := newWriter()
		if wErr != nil {
			return 0, wErr
		}
		newWriter = func() (RecordWriter, error) { return w, nil }
	}
	results := &scriptResults{res: x.res, newWriter: newWriter}
	if mayHaveNoResult(stmt) {
		results.noResultColumns = x.dlct.NoResultColumns
	}
	if changesRows && !x.tx.open() {
		return x.queryInTx(ctx, stmt.Text, results)
	}
	// If the script has a transaction open, an error ends the script, and the
	// transaction with it.
	return x.queryDB(ctx, x.conn, stmt.Text, results)
}

// queryInTx is like queryDB, but if there's an error, it undoes the changes that
// stmt made. The database may otherwise keep them if stmt succeeds, but writing
// its rows fails.
func (x *scriptExec) queryInTx(ctx context.Context, stmt string, results *scriptResults) (
	written int64, err error,
) {
	errw := x.grip.SQLDriver().ErrWrapFunc()
	tx, err := x.conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, errw(err)
	}
	defer func() { rollbackQueryTx(lg.FromContext(ctx), tx, err) }()

	if written, err = x.queryDB(ctx, tx, stmt, results); err != nil {
		return written, err
	}
	if err = tx.Commit(); err != nil {
		if ctx.Err() != nil {
			return written, ctx.Err()
		}
		return written, errw(err)
	}
	return written, nil
}

// queryDB runs stmt against db, and waits until all of its records are written.
func (x *scriptExec) queryDB(ctx context.Context, db sqlz.DB, stmt string, results *scriptResults) (
	written int64, err error,
) {
	recw, err := results.next()
	if err != nil {
		return 0, err
	}
	err = querySQL(ctx, x.grip, db, recw, nil,
		sqlQuery{text: stmt, args: x.queryArgs, more: results, inScript: true})
	waitErr := results.wait()
	if err != nil {
		return results.written, PreferWriterErr(err, waitErr)
	}
	return results.written, waitErr
}

var _ moreResults = (*scriptResults)(nil)

// scriptResults has the results of one statement of a script. There can be
// several: a MySQL procedure returns one for each of its queries.
type scriptResults struct {
	// res is that of the script.
	res *ScriptResult

	// recw is for the current result. It's nil if wait has been called.
	recw *scriptRecordWriter

	// newWriter and noResultColumns are for each scriptRecordWriter.
	newWriter       func() (RecordWriter, error)
	noResultColumns []string

	// written is the number of records written.
	written int64
}

// next implements moreResults. It's also called for the first result.
func (r *scriptResults) next() (RecordWriter, error) {
	r.recw = &scriptRecordWriter{newWriter: r.newWriter, noResultColumns: r.noResultColumns}
	return r.recw, nil
}

// wait implements moreResults. If it's called again before next, it does
// nothing.
func (r *scriptResults) wait() error {
	recw := r.recw
	if recw == nil {
		return nil
	}
	r.recw = nil
	written, err := recw.Wait()
	r.written += written
	if err == nil && recw.w != nil {
		r.res.Results++
	}
	return err
}

// scriptTx follows the transactions and savepoints of a script, to know how many
// affected rows remain after a rollback.
type scriptTx struct {
	// marks are the points that the script can roll back to. The first is the
	// start of the transaction, whether that's a BEGIN or a SAVEPOINT. It's empty
	// if there's no transaction.
	marks []scriptTxMark

	// noAutocommit is true after "SET autocommit = 0", in a database that has
	// that. See dialect.Dialect.ImplicitCommit.
	noAutocommit bool
}

type scriptTxMark struct {
	// name is that of the savepoint. It's empty for a BEGIN.
	name string

	// affected is ScriptResult.Affected at this point.
	affected int64
}

// open returns true if the script has a transaction open.
func (t *scriptTx) open() bool { return len(t.marks) > 0 }

// begin records that a transaction begins. Arg affected is the number of
// affected rows so far.
func (t *scriptTx) begin(affected int64) {
	t.marks = append(t.marks, scriptTxMark{affected: affected})
}

// end records that the transaction, if any, has ended. If chain is true, another
// begins. Arg affected is the number of affected rows that remain.
func (t *scriptTx) end(affected int64, chain bool) {
	t.marks = nil
	if chain || t.noAutocommit {
		t.begin(affected)
	}
}

// executed is called after stmt succeeds. Arg affected is the number of affected
// rows so far, and the result is how many of those remain after stmt.
func (t *scriptTx) executed(stmt sqlsplit.Stmt, dlct dialect.Dialect, affected int64) (int64, error) {
	implicit := len(dlct.ImplicitCommit) > 0
	switch stmt.Verb {
	case "BEGIN", "START":
		if implicit {
			t.marks = nil
		}
		t.begin(affected)
		return affected, nil
	case "COMMIT", "END", "ABORT", "SAVEPOINT", "RELEASE", "ROLLBACK", "PREPARE":
	case "SET":
		if !implicit {
			return affected, nil
		}
	default:
		if !slices.Contains(dlct.ImplicitCommit, stmt.Verb) {
			return affected, nil
		}
	}

	toks, err := sqlsplit.Tokens(strings.TrimSuffix(stmt.Text, ";"), dlct.Script)
	if err != nil {
		return affected, err
	}
	last := toks[len(toks)-1]
	// "COMMIT AND CHAIN" begins another transaction, but "COMMIT AND NO CHAIN"
	// doesn't.
	and := slices.IndexFunc(toks, func(tok string) bool { return strings.EqualFold(tok, "AND") })
	chain := and > 0 && and+1 < len(toks) && strings.EqualFold(toks[and+1], "CHAIN")
	name := savepointName(last)
	switch stmt.Verb {
	case "SET":
		if off, ok := setsAutocommit(toks); ok {
			t.setAutocommit(!off, affected)
		}
		return affected, nil
	case "PREPARE":
		// "PREPARE TRANSACTION 'x'" ends the transaction, but "PREPARE x AS SELECT
		// 1" is for a prepared statement.
		if len(toks) == 3 && strings.EqualFold(toks[1], "TRANSACTION") {
			t.end(affected, false)
		}
		return affected, nil
	case "COMMIT", "END":
		t.end(affected, chain)
		return affected, nil
	case "ABORT":
		if t.open() {
			affected = t.marks[0].affected
		}
		t.end(affected, chain)
		return affected, nil
	case "SAVEPOINT":
		if t.open() || !implicit {
			t.marks = append(t.marks, scriptTxMark{name: name, affected: affected})
		}
		return affected, nil
	case "RELEASE", "ROLLBACK":
	default:
		// It's in ImplicitCommit. "CREATE TEMPORARY TABLE" doesn't commit.
		isTemp := func(tok string) bool { return strings.EqualFold(tok, "TEMPORARY") }
		if !slices.ContainsFunc(toks[:min(len(toks), 4)], isTemp) {
			t.end(affected, false)
		}
		return affected, nil
	}

	// A name can be used again, and then means the latest savepoint.
	i := len(t.marks) - 1
	for i > 0 && t.marks[i].name != name {
		i--
	}
	isTo := func(tok string) bool { return strings.EqualFold(tok, "TO") }
	switch {
	case i < 0:
		// The database would have returned an error.
	case stmt.Verb == "RELEASE":
		t.marks = t.marks[:i]
	case slices.ContainsFunc(toks, isTo):
		// The savepoint itself remains.
		affected = t.marks[i].affected
		t.marks = t.marks[:i+1]
	default:
		affected = t.marks[0].affected
		t.end(affected, chain)
	}
	return affected, nil
}

// setAutocommit records that the script has turned autocommit on or off. If it
// was off, turning it on commits the open transaction. Otherwise, a transaction
// that's open remains so.
func (t *scriptTx) setAutocommit(on bool, affected int64) {
	wasOff := t.noAutocommit
	t.noAutocommit = !on
	if (on && wasOff) || !t.open() {
		t.end(affected, false)
	}
}

// setsAutocommit returns ok as true if toks, the tokens of a SET statement, are
// like "SET autocommit = 0", which turns autocommit off. It can also be one of
// several variables. A global or user variable doesn't count.
func setsAutocommit(toks []string) (off, ok bool) {
	for i, tok := range toks {
		if !strings.EqualFold(tok, "autocommit") {
			continue
		}
		before, rest := strings.ToUpper(strings.Join(toks[:i], " ")), toks[i+1:]
		if strings.HasSuffix(before, "GLOBAL") || strings.HasSuffix(before, "GLOBAL .") ||
			(strings.HasSuffix(before, "@") && !strings.HasSuffix(before, "@ @")) {
			continue
		}
		if len(rest) > 0 && rest[0] == ":" {
			rest = rest[1:]
		}
		if len(rest) < 2 || rest[0] != "=" {
			continue
		}
		val := strings.ToUpper(sqlsplit.Unquote(rest[1]))
		off, ok = val == "0" || val == "OFF" || val == "FALSE", true
	}
	return off, ok
}

// savepointName returns the name in tok, in a form that can be compared. The
// case of ASCII letters doesn't matter, but that of others does.
func savepointName(tok string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, sqlsplit.Unquote(tok))
}

var _ RecordWriter = (*scriptRecordWriter)(nil)

// scriptRecordWriter is the RecordWriter for one statement of a script. It gets
// the writer that it writes to only when the statement returns columns. If there
// are none, as for some PRAGMA statements, the statement has no result.
type scriptRecordWriter struct {
	newWriter func() (RecordWriter, error)

	// w is nil if the statement has no result.
	w RecordWriter

	cancelFn context.CancelFunc

	// noResultColumns is Dialect.NoResultColumns if the statement may have no
	// result.
	noResultColumns []string
}

// Open implements RecordWriter.
func (r *scriptRecordWriter) Open(ctx context.Context, cancelFn context.CancelFunc, recMeta record.Meta) (
	recCh chan<- record.Record, errCh <-chan error, err error,
) {
	if len(recMeta) == 0 || (len(recMeta) == 1 && slices.Contains(r.noResultColumns, recMeta[0].Name())) {
		r.cancelFn = cancelFn
		discard := make(chan record.Record)
		go func() {
			for range discard {
			}
		}()
		return discard, make(chan error), nil
	}

	w, err := r.newWriter()
	if err != nil {
		return nil, nil, err
	}
	if recCh, errCh, err = w.Open(ctx, cancelFn, recMeta); err != nil {
		return nil, nil, err
	}
	r.w = w
	return recCh, errCh, nil
}

// Wait implements RecordWriter.
func (r *scriptRecordWriter) Wait() (written int64, err error) {
	if r.w != nil {
		return r.w.Wait()
	}
	if r.cancelFn != nil {
		r.cancelFn()
	}
	return 0, nil
}
