package libsq

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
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

	// Affected is the total number of rows inserted, updated and deleted, as
	// reported for each statement. That includes any that the script then rolled
	// back. It's dialect.RowsAffectedUnsupported if the database doesn't report
	// that.
	Affected int64
}

// ScriptError is the error of a script that failed at one of its statements, or
// that was canceled between them. The statements before it completed.
type ScriptError struct {
	// Cause is the error that ended the script.
	Cause error

	// Name is ScriptOpts.Name.
	Name string

	// Line is the line that the statement starts on, from 1. If the script
	// couldn't be split, it's the line where the problem starts. It's zero if
	// there's no such statement, because the script was canceled before the next
	// one was read, or after the last.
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
	if e.Line == 0 {
		n := e.Completed()
		return fmt.Sprintf("%s: %s completed", e.Name, stringz.Plu(fmt.Sprintf("%d statement(s)", n), n))
	}
	return fmt.Sprintf("%s:%d: statement %d failed (%d completed)", e.Name, e.Line, e.Stmt, e.Completed())
}

// Completed returns the number of statements that completed.
func (e *ScriptError) Completed() int { return e.Stmt - 1 }

// Unwrap returns Cause.
func (e *ScriptError) Unwrap() error { return e.Cause }

// CommitCanceledError is the cause of a ScriptError if the script was canceled
// while the changes of the statement were being committed, so that it's not known
// whether they're kept.
type CommitCanceledError struct {
	// Err is the error of the context.
	Err error
}

// Error implements error.
func (e *CommitCanceledError) Error() string {
	return "canceled during commit: changes may have been kept"
}

// Unwrap returns Err.
func (e *CommitCanceledError) Unwrap() error { return e.Err }

// ExecScript runs the statements of the SQL script in r, in order, against
// grip, and stops at the first error. The driver of grip must implement
// driver.Scripter.
//
// All statements run on one connection, so a transaction, temporary table or
// setting in the script applies to its later statements. The connection isn't
// used again. ExecScript doesn't run the script in a transaction: if the script
// fails, what it already committed stays. If the rows of a statement that changes
// data can't be written, none of its changes are kept either. The exception is a
// change that the driver can't know about, such as one by a function that a
// SELECT calls, or by a procedure. See driver.StmtClass. It's an error if the
// script leaves a transaction open, because its changes are lost.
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
	if support.QueryArgs != nil {
		if x.queryArgs, err = support.QueryArgs(conn); err != nil {
			return res, err
		}
	}
	// The script has one progress bar, not one for each statement.
	stmtCtx := progress.NewContext(ctx, nil)
	// canceledErr returns the error for when ctx is done, and no statement is
	// running or next.
	canceledErr := func() error {
		return errz.Err(&ScriptError{Cause: ctx.Err(), Name: opts.Name, Stmt: res.Stmts + 1})
	}
	splitter := sqlsplit.New(r, support.Rules)
	for {
		stmt, stmtErr := splitter.Next()
		if ctx.Err() != nil {
			if stmtErr != nil {
				// The end of the input may only be due to the cancellation.
				return res, canceledErr()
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
			return res, errz.Err(&ScriptError{Cause: stmtErr, Name: opts.Name, Line: stmt.Line, Stmt: stmt.Ordinal})
		}
		res.Stmts++
		bar.stmtDone(splitter.Offset())
	}

	if res.Stmts == 0 {
		return res, errz.Errorf("%s: no SQL statements", opts.Name)
	}
	txState, err := support.TxState(ctx, conn)
	if err != nil {
		if ctx.Err() != nil {
			return res, canceledErr()
		}
		return res, err
	}
	if txState == driver.TxOpen {
		return res, errz.Errorf("%s: transaction not committed: its changes were rolled back", opts.Name)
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
	grip    driver.Grip
	conn    *sql.Conn
	res     *ScriptResult
	bar     *scriptBar
	support driver.ScriptSupport
	opts    ScriptOpts

	// queryArgs is from driver.ScriptSupport.QueryArgs.
	queryArgs []any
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
	switch {
	case stmt.CopyData != nil:
		affected, err = x.copyIn(ctx, stmt)
	case class.Query:
		affected, err = x.query(ctx, stmt.Text, class)
	default:
		affected, err = x.execStmt(ctx, stmt.Text)
	}
	if err != nil {
		return err
	}
	if class.ChangesRows && x.res.Affected != dialect.RowsAffectedUnsupported {
		x.res.Affected += max(affected, 0)
	}
	return nil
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
		return 0, ctx.Err()
	}
	if dataErr := stmt.CopyData.Err(); dataErr != nil {
		// The database's error only repeats it.
		return 0, dataErr
	}
	return affected, err
}

// query runs stmt, which is of the given class, and returns the number of records
// written. The database may keep the changes of a statement that succeeds, although
// its rows can't be written. If there's no transaction that ends with the script,
// stmt gets its own.
func (x *scriptExec) query(ctx context.Context, stmt string, class driver.StmtClass) (written int64, err error) {
	results := &scriptResults{
		res:             x.res,
		noResultColumns: class.NoResultColumns,
		newWriter:       func() (RecordWriter, error) { return x.opts.NewRecordWriter(x.res.Results + 1) },
	}
	if !class.ChangesRows && !class.MayChangeRows {
		return x.queryDB(ctx, stmt, results)
	}

	txState, err := x.support.TxState(ctx, x.conn)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, err
	}
	if txState != driver.TxNone {
		return x.queryDB(ctx, stmt, results)
	}

	// If there's an error, the connection is closed, and that rolls back. A sql.Tx
	// would begin the transaction in the same way for each database, and roll back
	// if ctx is done during the commit, which can be too late.
	if _, err = x.execStmt(ctx, cmp.Or(x.support.BeginTx, "BEGIN")); err != nil {
		return 0, err
	}
	if written, err = x.queryDB(ctx, stmt, results); err != nil {
		return written, err
	}
	if ctx.Err() != nil {
		return written, ctx.Err()
	}
	return written, x.commit(ctx)
}

// commitGrace is how long a commit can take after its context is canceled. It must
// be well below the time that sq has to shut down. See shutdownTimeout in main.go.
const commitGrace = time.Second

// commit commits the transaction that query began. Canceling a commit leaves it
// unknown whether the changes are kept, so if ctx is done, commit first waits for
// commitGrace. If it then has to cancel, it returns a *CommitCanceledError.
func (x *scriptExec) commit(ctx context.Context) error {
	commitCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-commitCtx.Done():
		case <-time.After(commitGrace):
			cancel()
		}
	})
	defer stop()

	_, err := x.execStmt(commitCtx, cmp.Or(x.support.CommitTx, "COMMIT"))
	if err != nil && commitCtx.Err() != nil {
		return errz.Err(&CommitCanceledError{Err: ctx.Err()})
	}
	return err
}

// queryDB runs stmt, and waits until all of its records are written.
func (x *scriptExec) queryDB(ctx context.Context, stmt string, results *scriptResults) (
	written int64, err error,
) {
	recw, err := results.next()
	if err != nil {
		return 0, err
	}
	err = querySQL(ctx, x.grip, x.conn, recw, nil,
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
