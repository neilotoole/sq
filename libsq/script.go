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
	// error ends the script. It's called once the database has returned the
	// columns, because some statements have none.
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

	// Affected is the sum of the numbers of rows inserted, updated and deleted that
	// the database reported for the statements. That includes any rows that the script
	// then rolled back, but not those of a statement without a count, such as a CALL on
	// most databases. If there's such a statement, and the sum is zero, Affected is
	// dialect.RowsAffectedUnsupported. It's also that if the database doesn't report any
	// counts.
	Affected int64
}

// ScriptError is the error of a script that failed at one of its statements, or
// that was canceled between them. The statements before it completed.
type ScriptError struct {
	// Cause is the error that ended the script.
	Cause error

	// Name is ScriptOpts.Name.
	Name string

	// Line is the line that the statement starts on, from 1, or a later one if
	// it's known that it failed there. See driver.ScriptSupport.ErrLine. If the script
	// couldn't be split, it's the line where the problem starts. It's zero if
	// there's no such statement, because the script was canceled before the next
	// one was read, or because the error came after the last.
	Line int

	// Stmt is the statement's position in the script, from 1.
	Stmt int
}

// Error implements error. It's the Report, followed by the Cause.
func (e *ScriptError) Error() string {
	return e.Report() + ": " + e.Cause.Error()
}

// Report returns where the script failed, without the cause. If it was canceled, it
// doesn't say that the statement failed, because the database may have completed it
// and kept its changes.
func (e *ScriptError) Report() string {
	if e.Line == 0 {
		n := e.Completed()
		return fmt.Sprintf("%s: %s completed", e.Name, stringz.Plu(fmt.Sprintf("%d statement(s)", n), n))
	}
	outcome := "failed"
	if errors.Is(e.Cause, context.Canceled) {
		outcome = "interrupted"
	}
	return fmt.Sprintf("%s:%d: statement %d %s (%d completed)", e.Name, e.Line, e.Stmt, outcome, e.Completed())
}

// Completed returns the number of statements that completed.
func (e *ScriptError) Completed() int { return e.Stmt - 1 }

// Unwrap returns Cause.
func (e *ScriptError) Unwrap() error { return e.Cause }

// ExecScript runs the statements of the SQL script in r, in order, against
// grip, and stops at the first error. The driver of grip must implement
// driver.Scripter.
//
// All statements run on one connection, so a transaction, temporary table or
// setting in the script applies to its later statements. The connection isn't
// used again.
//
// ExecScript sends the statements as written, and none of its own until the last
// one has completed. In particular, it never begins or commits a transaction. If
// the script fails, what it already committed stays. So can the changes of a
// statement with a RETURNING clause whose rows can't be written. A script that
// needs more than that has a transaction of its own. It's an error if the script
// leaves one open, because its changes are lost.
//
// The returned ScriptResult is valid even if there's an error. If a statement
// failed, or couldn't be read, the error contains a *ScriptError. The caller is
// responsible for closing grip.
//
// See also: ExecSQL, QuerySQL.
func ExecScript(ctx context.Context, grip driver.Grip, r io.Reader, opts ScriptOpts) (res ScriptResult, err error) {
	log := lg.FromContext(ctx)
	dlct := grip.SQLDriver().Dialect()
	scripter, ok := grip.SQLDriver().(driver.Scripter)
	if !ok {
		return res, errz.Errorf("SQL scripts are not supported for %s", dlct.Type)
	}
	support := scripter.ScriptSupport()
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
		grip:    grip,
		conn:    conn,
		opts:    opts,
		res:     &res,
		bar:     bar,
		support: support,
	}
	if support.Start != nil {
		var end func(ctx context.Context)
		if end, err = support.Start(conn); err != nil {
			return res, err
		}
		defer end(context.WithoutCancel(ctx))
	}
	if support.QueryArgs != nil {
		if x.queryArgs, err = support.QueryArgs(conn); err != nil {
			return res, err
		}
	}
	// The script has one progress bar, not one for each statement.
	stmtCtx := progress.NewContext(ctx, nil)
	// betweenErr returns the error for when no statement is running or next.
	betweenErr := func(cause error) error {
		return errz.Err(&ScriptError{Cause: cause, Name: opts.Name, Stmt: res.Stmts + 1})
	}
	splitter := sqlsplit.New(r, support.Rules)
	for {
		stmt, stmtErr := splitter.Next()
		if ctx.Err() != nil {
			if stmtErr != nil {
				// The end of the input may only be due to the cancellation.
				return res, betweenErr(ctx.Err())
			}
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
			line := stmt.Line
			if support.ErrLine != nil {
				if n := support.ErrLine(stmt, stmtErr); n > 0 {
					line = n
				}
			}
			return res, errz.Err(&ScriptError{Cause: stmtErr, Name: opts.Name, Line: line, Stmt: stmt.Ordinal})
		}
		res.Stmts++
		bar.stmtDone(splitter.Offset())
	}

	if res.Stmts == 0 {
		return res, errz.Errorf("%s: no SQL statements", opts.Name)
	}
	txOpen, err := support.TxOpen(ctx, conn)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return res, betweenErr(err)
	}
	if txOpen {
		return res, errz.Errorf("%s: transaction not committed", opts.Name)
	}
	if support.Check != nil {
		if err = support.Check(ctx, conn); err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return res, betweenErr(err)
		}
	}
	return res, nil
}

// StmtResult says what the statement of ExecStmt did.
type StmtResult struct {
	// Results is the number of results. See ScriptResult.Results.
	Results int

	// Affected is the number of rows that the database reports as affected. It's
	// dialect.RowsAffectedUnsupported if that's not known, although some may be.
	Affected int64
}

// ErrStmtClass is the error of ExecStmt for a statement that
// driver.ScriptSupport.Classify refuses, because it can't run in a script, or because it
// can't be classified. The statement hasn't run, and could still be valid by itself. If
// it isn't, the error is from sqlsplit.NewClientDataError, and isn't ErrStmtClass.
var ErrStmtClass = errors.New("statement can't be classified")

// ExecStmt runs stmt, which was split from its SQL with the Rules of the driver of grip,
// a driver.Scripter. Whether it's a query or not, ExecStmt writes all its results, each
// to a writer from newRecordWriter. See ScriptOpts.NewRecordWriter.
//
// Compare to ExecScript: stmt isn't in a script, so its changes are committed if that's
// what the database does for a statement by itself, and a transaction that it begins is
// lost. The connection isn't used again. The error is like that of ExecSQL or QuerySQL.
//
// The returned StmtResult is valid even if there's an error. The caller is responsible
// for closing grip.
func ExecStmt(ctx context.Context, grip driver.Grip, stmt sqlsplit.Stmt,
	newRecordWriter func(n int) (RecordWriter, error),
) (res StmtResult, err error) {
	dlct := grip.SQLDriver().Dialect()
	scripter, ok := grip.SQLDriver().(driver.Scripter)
	if !ok {
		return res, errz.Errorf("SQL scripts are not supported for %s", dlct.Type)
	}
	support := scripter.ScriptSupport()
	class, err := support.Classify(stmt)
	if err != nil {
		if sqlsplit.IsClientDataError(err) {
			return res, err
		}
		return res, errz.Err(errors.Join(ErrStmtClass, err))
	}
	class.Query = class.Query || class.QueryAlone
	mode, modeErr := dlct.ExecModeFor(stmt.Text)

	db, err := grip.DB(ctx)
	if err != nil {
		return res, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return res, errz.Err(err)
	}
	defer func() { closeQueryConn(lg.FromContext(ctx), conn, err) }()

	var scriptRes ScriptResult
	x := &scriptExec{
		grip:     grip,
		conn:     conn,
		opts:     ScriptOpts{NewRecordWriter: newRecordWriter},
		res:      &scriptRes,
		support:  support,
		noScript: true,
		isStmt:   modeErr == nil && mode != dialect.ExecModeQuery,
	}
	if class.QueryArgs && support.QueryArgs != nil {
		if x.queryArgs, err = support.QueryArgs(conn); err != nil {
			return res, err
		}
	}

	stmt.Text = stmt.Lead + stmt.Text
	switch {
	case stmt.CopyData != nil:
		x.bar = newScriptBar(ctx, 0)
		defer x.bar.Stop()
		res.Affected, err = x.copyIn(ctx, stmt)
	case class.Query:
		res.Affected, err = x.queryAffected(ctx, stmt.Text, class)
		if !class.ChangesRows {
			res.Affected = 0
		}
	default:
		res.Affected, err = ExecSQL(ctx, grip, conn, stmt.Text)
	}
	res.Results = scriptRes.Results
	if err == nil && res.Affected == 0 && (dlct.IsRowsAffectedUnsupported ||
		(res.Results == 0 && support.Affected == nil && mayChangeUncounted(stmt, class, support.Rules))) {
		res.Affected = dialect.RowsAffectedUnsupported
	}
	return res, err
}

// mayChangeUncounted returns true if stmt can change rows without a count of them. It
// can do that by running other code, for example.
func mayChangeUncounted(stmt sqlsplit.Stmt, class driver.StmtClass, rules *sqlsplit.Rules) bool {
	if class.ChangesRows {
		return false
	}
	if class.Uncounted {
		return true
	}
	switch stmt.Verb {
	case "", "WITH", "CALL", "EXECUTE":
		return true
	case "ALTER":
		return class.Query // For example, it's about a partition in MySQL.
	case "BEGIN", "DECLARE":
		// Without a semicolon in it, it begins a transaction or declares a cursor.
		toks, _ := sqlsplit.Tokens(stmt.Text, rules) // The splitter has already read it.
		i := slices.Index(toks, ";")
		return i >= 0 && i < len(toks)-1
	default:
		return false
	}
}

// QueryResults runs query, which is SQL that couldn't be split into statements, and
// writes all the results that the database's driver returns, each to a writer from
// newRecordWriter. See ScriptOpts.NewRecordWriter. It returns the number of results, which
// is valid even if there's an error. The caller is responsible for closing grip.
//
// Compare to QuerySQL, which writes only the first result, and to ExecStmt, which is for
// one statement.
func QueryResults(ctx context.Context, grip driver.Grip, query string,
	newRecordWriter func(n int) (RecordWriter, error),
) (n int, err error) {
	var res ScriptResult
	results := &scriptResults{
		res:       &res,
		newWriter: func() (RecordWriter, error) { return newRecordWriter(res.Results + 1) },
	}
	recw, err := results.next()
	if err != nil {
		return 0, err
	}
	err = querySQL(ctx, grip, nil, recw, nil, sqlQuery{text: query, more: results})
	waitErr := results.wait()
	if err != nil {
		return res.Results, PreferWriterErr(err, waitErr)
	}
	return res.Results, waitErr
}

// checkStmt is for stmt, which has completed on db without a script. If its result is
// bad all the same, checkStmt returns an error. See driver.ScriptSupport.Check.
func checkStmt(ctx context.Context, grip driver.Grip, db sqlz.DB, stmt string) error {
	scripter, ok := grip.SQLDriver().(driver.Scripter)
	if !ok {
		return nil
	}
	support := scripter.ScriptSupport()
	if support.Check == nil {
		return nil
	}
	// The database has accepted stmt, so an error from here says nothing about it.
	split, err := sqlsplit.New(strings.NewReader(stmt), support.Rules).Next()
	if err != nil {
		return nil //nolint:nilerr // See above.
	}
	if _, err = support.Classify(split); err != nil {
		return nil //nolint:nilerr // See above.
	}
	return support.Check(ctx, db)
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
	grip    driver.Grip
	conn    *sql.Conn
	res     *ScriptResult
	bar     *scriptBar
	support driver.ScriptSupport
	opts    ScriptOpts

	// queryArgs is from driver.ScriptSupport.QueryArgs.
	queryArgs []any

	// affected is the sum of the numbers of changed rows that the database reported.
	affected int64

	// noScript is true if there's one statement, which isn't in a script.
	noScript bool

	// isStmt is that of sqlQuery.
	isStmt bool

	// uncounted is true if a statement may have changed rows without a count of them.
	uncounted bool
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

	class, err := x.support.Classify(stmt)
	if err != nil {
		return err
	}
	var affected int64
	results := x.res.Results
	switch {
	case stmt.CopyData != nil:
		affected, err = x.copyIn(ctx, stmt)
	case class.Query:
		affected, err = x.queryAffected(ctx, stmt.Text, class)
	default:
		affected, err = x.execStmt(ctx, stmt.Text)
	}
	if err != nil {
		return err
	}
	x.addAffected(stmt, class, affected, x.res.Results > results)
	return nil
}

// addAffected adds affected, the number of rows that the database reported for stmt, to
// that of the script. Arg hasResult is true if stmt returned a result. See
// ScriptResult.Affected.
func (x *scriptExec) addAffected(stmt sqlsplit.Stmt, class driver.StmtClass, affected int64, hasResult bool) {
	if x.grip.SQLDriver().Dialect().IsRowsAffectedUnsupported {
		return
	}
	switch {
	case class.ChangesRows && affected == dialect.RowsAffectedUnsupported:
		x.uncounted = true
	case class.ChangesRows:
		x.affected += affected
	case x.support.Affected == nil && mayChangeUncounted(stmt, class, x.support.Rules) &&
		(!hasResult || stmt.Verb == "CALL"):
		// Other statements with a result are almost always only queries.
		x.uncounted = true
	}
	x.res.Affected = x.affected
	if x.affected == 0 && x.uncounted {
		x.res.Affected = dialect.RowsAffectedUnsupported
	}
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
	affected, err = x.support.CopyIn(ctx, x.conn, stmt.Text, x.bar.copyReader(stmt.CopyData))
	if err != nil && ctx.Err() != nil {
		return 0, ctxDoneErr(ctx, err)
	}
	if dataErr := stmt.CopyData.Err(); dataErr != nil {
		// The database's error only repeats it.
		return 0, dataErr
	}
	return affected, err
}

// queryAffected calls query, and returns the number of rows that stmt changed, if it's
// of a class that changes any.
func (x *scriptExec) queryAffected(ctx context.Context, stmt string, class driver.StmtClass) (int64, error) {
	written, err := x.query(ctx, stmt, class)
	if x.support.Affected != nil {
		return x.support.Affected(), err
	}
	return written, err
}

// query runs stmt, which is of the given class, waits until all of its records are
// written, and returns how many there are.
func (x *scriptExec) query(ctx context.Context, stmt string, class driver.StmtClass) (written int64, err error) {
	results := &scriptResults{
		res:             x.res,
		noResultColumns: class.NoResultColumns,
		newWriter:       func() (RecordWriter, error) { return x.opts.NewRecordWriter(x.res.Results + 1) },
	}
	recw, err := results.next()
	if err != nil {
		return 0, err
	}
	err = querySQL(ctx, x.grip, x.conn, recw, nil,
		sqlQuery{text: stmt, args: x.queryArgs, more: results, inScript: !x.noScript, isStmt: x.isStmt})
	waitErr := results.wait()
	if err != nil {
		return results.written, PreferWriterErr(err, waitErr)
	}
	return results.written, canceledQueryErr(ctx, x.grip, stmt, true, waitErr)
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

var _ RecordWriter = (*scriptRecordWriter)(nil)

// scriptRecordWriter is the RecordWriter for one statement of a script. It gets
// the writer that it writes to only when the statement returns columns. If there
// are none, as for some PRAGMA statements, the statement has no result.
type scriptRecordWriter struct {
	newWriter func() (RecordWriter, error)

	// w is nil if the statement has no result.
	w RecordWriter

	cancelFn context.CancelFunc

	// noResultColumns is driver.StmtClass.NoResultColumns.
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
