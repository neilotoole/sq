// Package libsq implements the core sq functionality.
// The ExecSLQ function is the entrypoint for executing
// a SLQ query, which may interact with several data sources.
// The QuerySQL function executes a SQL query against a single
// source. Both functions ultimately send their result records to
// a RecordWriter. Implementations of RecordWriter write records
// to a destination, such as a JSON or CSV file. The NewDBWriter
// function returns a RecordWriter that writes records to a
// database.
package libsq

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"

	"github.com/samber/lo"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// QueryContext encapsulates the context a SLQ query is executed within.
type QueryContext struct {
	// Collection is the set of sources.
	Collection *source.Collection

	// Grips mediates access to driver.Grip instances.
	Grips *driver.Grips

	// Args defines variables that are substituted into the query. A value
	// has the same meaning in the query as the equivalent SLQ literal. It must
	// be a string, a json.Number, a bool, or nil for null; rendering a value of
	// any other type is an error. May be nil or empty.
	Args map[string]any

	// WriteHandle, when non-empty, is the handle of a source the caller has
	// already opened read-write (the --insert destination). A source in the
	// query that shares this handle (a self-insert, e.g.
	// `sq '@h.t1' --insert @h.t2`) must be opened read-write too, so the
	// pipeline reuses the existing read-write grip rather than opening a
	// second connection in a conflicting mode (DuckDB rejects concurrent
	// read-only + read-write of one file). Other sources still use
	// AccessMode. Empty for non-insert queries.
	WriteHandle string

	// PreExecStmts are statements that are executed before the query.
	// These can be used for edge-case behavior, such as setting up
	// variables in the session. These stmts are typically loaded
	// from render.Fragments.PreExecStmts.
	//
	// See also: QueryContext.PostExecStmts.
	PreExecStmts []string

	// PostExecStmts are statements that are executed after the query.
	//
	// See also: QueryContext.PreExecStmts.
	PostExecStmts []string

	// TxStmts, if non-empty, are statements that are executed in a
	// transaction before the query, which then runs in the same transaction.
	// sq doesn't make the transaction read-only, so that the query can do
	// what it could do outside a transaction, and rolls it back after the
	// query, which also undoes a write the query made, such as a row it
	// inserted, though not everything: a sequence that nextval advanced
	// stays advanced. Unlike PreExecStmts, which come from rendering the
	// query, TxStmts are set by the caller. For example, sq diff sets them
	// from dialect.StableRead.TxStmts.
	TxStmts []string

	// AccessMode controls how source grips are opened during query
	// execution. The zero value (ModeReadWrite) is the read-write default;
	// read-only commands (print, render, diff) set ModeReadOnly. It is the
	// mode used for every source the pipeline opens, except a source whose
	// handle matches WriteHandle (see openModeFor).
	//
	// Field order note: WriteHandle (string) precedes the slice fields and
	// AccessMode (one byte) is last, to satisfy govet fieldalignment.
	AccessMode driver.AccessMode
}

// openModeFor returns the access mode the pipeline should use when opening
// src: ModeReadWrite for the WriteHandle (insert destination) source so it
// reuses the already-open read-write grip, otherwise AccessMode. It takes the
// source, and not a handle from the query, because that can be "@active".
func (qc *QueryContext) openModeFor(src *source.Source) driver.AccessMode {
	if qc.WriteHandle != "" && src.Handle == qc.WriteHandle {
		return driver.ModeReadWrite
	}
	return qc.AccessMode
}

// RecordWriter is the interface for writing records to a
// destination. The Open method returns a channel to
// which the records are sent. The Wait method allows
// the sender to wait for the writer to complete.
type RecordWriter interface {
	// Open opens the RecordWriter for writing records described
	// by recMeta, returning a non-nil err if the initial open
	// operation fails.
	//
	// Records received on recCh are written to the
	// destination, possibly buffered, until recCh is closed.
	// Therefore, the caller must close recCh to indicate that
	// all records have been sent, so that the writer can
	// perform any end-of-stream actions. The caller can use the Wait
	// method to wait for the writer to complete. The returned errCh
	// will also be closed when complete.
	//
	// Any underlying write error is sent on errCh,
	// at which point the writer is defunct. Thus it is the
	// responsibility of the sender to check errCh before
	// sending again on recordCh. Note that implementations
	// may send more than one error on errCh, and that errCh
	// will be closed when the writer completes. Note also that the
	// errors sent on errCh are accumulated internally by the writer and
	// returned from the Wait method (if more than one error, they
	// may be combined into a multierr).
	//
	// The caller can stop the RecordWriter by cancelling ctx.
	// When ctx is done, the writer shuts down processing
	// of recCh and returns ctx.Err on errCh  (possibly
	// with additional errors from the shutdown).
	//
	// If cancelFn is non-nil, it is invoked by the writer's Wait method. The
	// writer may also invoke it earlier, after it sends an error on errCh, to
	// stop the query that feeds it: QuerySQL's cancelFn cancels the query. A
	// sender that watches ctx may then stop with a cancellation error: it
	// should report the error from Wait in its place, via PreferWriterErr.
	// If the Open method itself returns an error, it is the caller's
	// responsibility to invoke cancelFn to prevent resource leakage.
	//
	// It is noted that the existence of the cancelFn param is an unusual
	// construction. This mechanism exists to enable a goroutine to wait
	// on the writer outside the function that invoked Open, without
	// having to pass cancelFn around.
	Open(ctx context.Context, cancelFn context.CancelFunc, recMeta record.Meta) (
		recCh chan<- record.Record, errCh <-chan error, err error)

	// Wait waits for the writer to complete and returns the number of
	// written rows and any error (which may be a multierr).
	// The written value may be non-zero even in the presence of an error.
	// If a cancelFn was passed to Open, it will be invoked before Wait returns.
	Wait() (written int64, err error)
}

// ExecSLQ executes the SLQ query, writing the results to recw.
// The caller is responsible for closing qc.
//
// Note differences between ExecSLQ and ExecSQL: ExecSLQ executes a SLQ
// statement (which is a sort of pipeline) which could result in multiple
// backend SQL commands being executed against several different sources. By
// contrast, ExecSQL executes SQL against a single source.
func ExecSLQ(ctx context.Context, qc *QueryContext, query string, recw RecordWriter) (retErr error) {
	var session querySession
	defer func() { session.close(lg.FromContext(ctx), retErr) }()

	plan, err := newQueryPlan(ctx, qc, query, &session)
	if err != nil {
		return err
	}

	return plan.execute(ctx, &session, recw)
}

// RenderResult is the result of rendering a SLQ query to SQL via SLQ2SQL.
// It carries the rendered SQL plus enough metadata to identify which
// backend the SQL was rendered for.
//
// Invariants enforced by [newRenderResult]: SQL is non-empty, Target is
// non-empty, and Inputs is non-empty.
type RenderResult struct {
	// SQL is the rendered SQL query that would be executed against the
	// target database.
	SQL string `json:"sql" yaml:"sql"`

	// Dialect identifies the SQL dialect / driver type that SQL is
	// rendered for (e.g. drivertype.Pg, drivertype.SQLite). When the
	// SLQ involves multiple sources, this is the dialect of the join
	// database that the final SQL runs against (typically SQLite).
	Dialect drivertype.Type `json:"dialect" yaml:"dialect"`

	// Target is the handle of the source that the SQL targets. For
	// cross-source queries this is the synthetic join DB handle,
	// generated as "@join_<uniq>" (see driver.Grips.NewScratch). For
	// queries with no active source this is the scratch source's handle. A
	// query on one source whose driver is a driver.TableReadPlanner can also
	// target the join DB: Inputs then holds the source.
	Target string `json:"target" yaml:"target"`

	// Inputs is the set of input source handles referenced by the SLQ,
	// deduplicated and in a deterministic but unspecified order (callers
	// must not rely on it matching the textual order in the SLQ). For
	// single-source queries this is a one-element slice equal to Target.
	// For cross-source queries these are the inputs that would be staged
	// into the join DB; Target in that case names the join DB rather
	// than any of these inputs. SLQ2SQL itself does no staging.
	Inputs []string `json:"inputs" yaml:"inputs"`

	// Reads holds the native queries that read the tables of the sources whose
	// driver is a driver.TableReadPlanner, if SQL executes on the scratch
	// database. SQL doesn't evaluate the conditions that they apply.
	Reads []RenderedRead `json:"reads,omitempty" yaml:"reads,omitempty"`
}

// RenderedRead is a query that reads a table for a RenderResult.
type RenderedRead struct {
	// Source is the handle of the source that the query executes on.
	Source string `json:"source" yaml:"source"`

	// SQL is the query, in the source's own language.
	SQL string `json:"sql" yaml:"sql"`
}

// newRenderResult constructs a RenderResult, returning an error if any
// invariant is violated. This is the only producer in this package; the
// invariants are documented on RenderResult.
func newRenderResult(sqlText string, dialect drivertype.Type, target string, inputs []string) (*RenderResult, error) {
	if sqlText == "" {
		return nil, errz.New("render result: SQL is empty")
	}
	if target == "" {
		return nil, errz.New("render result: target handle is empty")
	}
	if len(inputs) == 0 {
		return nil, errz.New("render result: inputs is empty")
	}
	return &RenderResult{
		SQL:     sqlText,
		Dialect: dialect,
		Target:  target,
		Inputs:  inputs,
	}, nil
}

// CheckSLQ parses query, and checks that every source handle in it exists in
// qc.Collection, and that it doesn't list a table that it doesn't read. It
// doesn't open any source. It is for a caller that must check a query before it
// opens something, such as an insert destination. ExecSLQ and SLQ2SQL make the
// same checks.
func CheckSLQ(ctx context.Context, qc *QueryContext, query string) error {
	a, err := ast.Parse(lg.FromContext(ctx), query)
	if err != nil {
		return err
	}

	return checkSources(qc, a)
}

// SLQ2SQL renders a SLQ query into the SQL that would be executed
// against the target database, without executing it. The query
// is planned the same way as for ExecSLQ: sources referenced in the
// query are opened (which, for SQL sources, performs an auth
// round-trip; for document sources, may ingest the file into the
// ingest DB) so the target dialect can be determined. The rendered
// query SQL itself is not executed and no result records are read. If
// the query would execute on a scratch DB, that isn't created.
func SLQ2SQL(ctx context.Context, qc *QueryContext, query string) (*RenderResult, error) {
	plan, err := newQueryPlan(ctx, qc, query, nil)
	if err != nil {
		return nil, err
	}

	src := plan.target.source()
	res, err := newRenderResult(plan.sql, src.Type(), src.Handle, plan.inputHandles())
	if err != nil {
		return nil, err
	}
	for _, read := range plan.reads {
		if read.isNative {
			res.Reads = append(res.Reads, RenderedRead{Source: read.fromGrip.Source().Handle, SQL: read.plan.SQL})
		}
	}
	return res, nil
}

// inputHandles returns the handles of the sources that the query reads,
// without duplicates, in the order of qp.reads, which isn't always their order
// in the SLQ. If there are no reads, because the query executes on a source or
// has no table, the result is the handle of qp.target, or qp.noTableHandle if
// that's set.
func (qp *queryPlan) inputHandles() []string {
	switch {
	case len(qp.reads) > 0:
		return lo.Uniq(lo.Map(qp.reads, func(read *plannedRead, _ int) string {
			return read.fromGrip.Source().Handle
		}))
	case qp.noTableHandle != "":
		return []string{qp.noTableHandle}
	default:
		return []string{qp.target.source().Handle}
	}
}

// ExecSQL executes a SQL statement (DDL/DML) that doesn't return rows,
// such as CREATE TABLE, INSERT, UPDATE, DELETE, DROP TABLE, etc.
// It returns the number of rows affected (which may be -1 per Go's
// [sql.Result.RowsAffected] contract if the database does not support
// reporting affected row counts). If db is non-nil, the statement
// is executed against it. Otherwise, the connection is obtained from grip.
// The caller is responsible for closing grip (and db, if non-nil).
//
// The error can be for a statement that completed, if its result is bad all the
// same. For example, Oracle creates a procedure that doesn't compile.
//
// See also: QuerySQL.
func ExecSQL(ctx context.Context, grip driver.Grip, db sqlz.DB,
	stmt string, args ...any,
) (affected int64, err error) {
	log := lg.FromContext(ctx)
	errw := grip.SQLDriver().ErrWrapFunc()

	if db == nil {
		if db, err = grip.DB(ctx); err != nil {
			return 0, err
		}
	}

	bar := progress.FromContext(ctx).NewWaiter("Execute statement")
	result, err := db.ExecContext(ctx, stmt, args...)
	bar.Stop()
	if err != nil {
		err = errz.Wrapf(errw(err), `SQL stmt against %s failed: %s`, grip.Source().Handle, stmt)
		select {
		case <-ctx.Done():
			// If the context was canceled, it's probably more accurate
			// to just return the context error.
			log.Debug("Error received, but context was done", lga.Err, err)
			return 0, ctxDoneErr(ctx, err)
		default:
			return 0, err
		}
	}

	if err = checkStmt(ctx, grip, db, stmt); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return 0, err
	}

	affected, err = result.RowsAffected()
	if err != nil {
		return 0, errw(err)
	}

	return affected, nil
}

// ctxDoneErr returns the error to report for a statement that failed with err after
// ctx was done. That's the error of ctx, unless err says more: see
// driver.CanceledWriteError.
func ctxDoneErr(ctx context.Context, err error) error {
	if cwe, ok := errz.As[*driver.CanceledWriteError](err); ok {
		return errz.Err(cwe)
	}
	return ctx.Err()
}

// canceledQueryErr returns the error to report for query, which ended with err. That's
// err, unless ctx was canceled and query may have written something: see
// driver.QueryWriteDetector.
func canceledQueryErr(ctx context.Context, grip driver.Grip, query string, err error) error {
	if !errors.Is(err, context.Canceled) || !errors.Is(ctx.Err(), context.Canceled) ||
		errz.Has[*driver.CanceledWriteError](err) {
		return err
	}
	if d, ok := grip.SQLDriver().(driver.QueryWriteDetector); ok && d.QueryMayWrite(query) {
		return driver.NewCanceledWriteError(err)
	}
	return err
}

// QuerySQL executes the SQL query, writing the results to recw. If db is
// non-nil, the query is executed against it. Otherwise, the connection is
// obtained from grip.
//
// The hints arg carries forced result-column kinds (keyed by zero-based output
// position) for the driver's RecordMeta to apply; see SQLDriver.RecordMeta. The
// SLQ pipeline supplies hints recorded during rendering; callers executing raw
// SQL pass nil.
//
// Note that QuerySQL may return before recw has finished writing, thus the
// caller may wish to wait for recw to complete.
// The caller is responsible for closing grip (and db, if non-nil). The
// exception: if the returned error contains a *RowsLeakedError, the query's
// rows were left open, and closing a *sql.Conn, or committing or rolling back
// a *sql.Tx, would block forever. The caller must not close db then if it's
// a *sql.Conn or *sql.Tx. Closing a *sql.DB is fine.
//
// See also: ExecSQL.
func QuerySQL(ctx context.Context, grip driver.Grip, db sqlz.DB,
	recw RecordWriter, hints map[int]kind.Kind, query string, args ...any,
) error {
	return querySQL(ctx, grip, db, recw, hints, sqlQuery{text: query, args: args})
}

type sqlQuery struct {
	// rc is set for a rendered SLQ query, never for raw SQL.
	rc *render.Context

	// newCheck, if non-nil, is called with a result's metadata before any of its
	// records are read. It returns a function that's called with each record. If
	// that returns an error, the query fails with it.
	newCheck func(recMeta record.Meta) (check func(rec record.Record) error)

	// more, if non-nil, is for a query that can have more than one result. The
	// recw arg of querySQL gets the first.
	more moreResults

	text string
	args []any

	// hideSQL is set when text can contain inlined SLQ arguments.
	hideSQL bool

	// isStmt is set if the error should say that text is a statement, and not a query.
	isStmt bool

	// inScript is set for a statement of a script. If it fails to start, the
	// error is the database's own: ScriptError says which statement it was.
	inScript bool
}

// moreResults provides the writers for a query's results after the first.
type moreResults interface {
	// wait waits until the writer of the current result is done, and returns its
	// error.
	wait() error

	// next returns the writer of the next result.
	next() (RecordWriter, error)
}

// queryDB returns the DB that querySQL runs its query against: db, or grip's DB
// if db is nil. It returns an error if the query would hold the only connection
// that recw can use. See checkConnLimit.
func queryDB(ctx context.Context, grip driver.Grip, db sqlz.DB, recw RecordWriter) (sqlz.DB, error) {
	if err := checkConnLimit(ctx, grip, recw); err != nil {
		return nil, err
	}
	if db != nil {
		return db, nil
	}
	return grip.DB(ctx)
}

func querySQL(ctx context.Context, grip driver.Grip, db sqlz.DB,
	recw RecordWriter, hints map[int]kind.Kind, query sqlQuery,
) (err error) {
	defer func(ctx context.Context) { err = canceledQueryErr(ctx, grip, query.text, err) }(ctx)
	log := lg.FromContext(ctx)
	errw := grip.SQLDriver().ErrWrapFunc()

	db, err = queryDB(ctx, grip, db, recw)
	if err != nil {
		return err
	}

	// The query runs with ctx, whose cancelFn is passed to recw.Open: if recw
	// fails, as when the reader of sq's stdout goes away, it cancels the
	// query, which may be blocked waiting for its next row. Until recw is
	// opened, cancelFn is this function's to call. If there can be more results,
	// it always is, because a recw also calls cancelFn when it's done.
	ctx, cancelFn := context.WithCancel(ctx)
	state := resultState{cancelFn: cancelFn}
	defer func() {
		if !state.recwOpened || query.more != nil {
			cancelFn()
		}
	}()

	rows, err := startQuery(ctx, log, grip, db, errw, query)
	if err != nil {
		return err
	}

	defer func() {
		if state.rowsLocked {
			log.Warn("Not closing rows after panic in rows.Scan: connection leaked")
			return
		}
		sqlz.CloseRows(log, rows)
	}()

	for {
		if err = writeResult(ctx, grip, rows, recw, hints, query, &state); err != nil {
			return err
		}
		if query.more == nil {
			return nil
		}
		if err = query.more.wait(); err != nil {
			// The deferred rows.Close could otherwise wait for the rest of the
			// results.
			cancelFn()
			return err
		}
		if !rows.NextResultSet() {
			return errw(rows.Err())
		}
		if recw, err = query.more.next(); err != nil {
			cancelFn()
			return err
		}
	}
}

// resultState is what querySQL and writeResult share.
type resultState struct {
	// cancelFn cancels the query.
	cancelFn context.CancelFunc

	// rowsLocked is true if rows.Scan panicked. database/sql's Rows.Scan holds
	// a read lock on the rows while it scans, and releases it only when Scan
	// returns. After a panic in Scan, the lock is still held, and rows.Close
	// would block forever waiting for it. So the rows aren't closed: the query
	// fails with an error instead of hanging, but the rows and their
	// connection are never released. That only follows a driver bug, and sq
	// usually exits right after a failed query.
	rowsLocked bool

	// recwOpened is true if a RecordWriter has been opened, and so can call the
	// query's cancelFn.
	recwOpened bool
}

// writeResult writes the current result set of rows to recw. It's part of
// querySQL.
func writeResult(ctx context.Context, grip driver.Grip, rows *sql.Rows, recw RecordWriter,
	hints map[int]kind.Kind, query sqlQuery, state *resultState,
) (err error) {
	cancelFn := state.cancelFn
	log := lg.FromContext(ctx)
	errw := grip.SQLDriver().ErrWrapFunc()

	// guard runs step, a call into the database driver, and fails the query
	// instead of crashing sq if step panics. See guardQueryStep.
	guard := func(name string, step func() error) error {
		return guardQueryStep(log, grip.Source().Handle, name, step)
	}

	// nextRow calls rows.Next, under guard.
	nextRow := func() (hasNext bool, err error) {
		err = guard("read row", func() error {
			hasNext = rows.Next()
			return nil
		})
		return hasNext, err
	}

	// This next part is a bit ugly.
	//
	// For some databases (specifically sqlite), a call to rows.ColumnTypes
	// before rows.Next is first invoked will always return nil for the
	// scan type of the columns. After rows.Next is first invoked, the
	// scan type will then be reported.
	//
	// UPDATE: As of mattn/go-sqlite3@v1.14.16 (and probably earlier)
	// it seems that this behavior may have changed. That is, it seems
	// that rows.ColumnTypes is now returning values even before the first
	// rows.Next call. It may now be possible to refactor the below code
	// to remove the double call to rows.ColumnTypes.
	//
	// However, there is a snag. Assume an empty table. A call to rows.Next
	// returns false, and a following call to rows.ColumnTypes will return
	// an error (because the rows.Next call closed rows). But we still need
	// the column type info even for an empty table, because it's needed
	// to construct the record.Meta which, amongst other things, is used to
	// show column header info to the user, which we still want to do even
	// for an empty table.
	//
	// The workaround is that we call rows.ColumnTypes before the call to
	// rows.Next, and if rows.Next returns true, we call rows.ColumnTypes
	// again to get the more-complete []ColumnType. If rows.Next returns
	// false, we still make use of the earlier partially-complete []ColumnType.
	colTypes, err := rows.ColumnTypes()
	if err != nil {
		return errw(err)
	}

	hasNext, err := nextRow()
	if err != nil {
		return err
	}
	if rows.Err() != nil {
		return errw(rows.Err())
	}

	if hasNext {
		colTypes, err = rows.ColumnTypes()
		if err != nil {
			return errw(err)
		}
	}

	drvr := grip.SQLDriver()
	recMeta, recFromScanRowFn, err := drvr.RecordMeta(ctx, colTypes, hints)
	if err != nil {
		return errw(err)
	}

	var check func(record.Record) error
	if query.newCheck != nil {
		check = query.newCheck(recMeta)
	}

	// scanRow is used by rows.Scan to get the DB vals.
	// It's relatively expensive to invoke NewScanRow, as it uses
	// pkg reflect to build scanRow (and also some drivers munge
	// the scan types, e.g. switching to sql.NullString instead
	// of *string). Therefore we reuse scanRow for each call to rows.Scan.
	scanRow := recMeta.NewScanRow()

	// scanCurrent scans the current row into scanRow.
	scanCurrent := func() error {
		var scanned bool
		scanErr := guard("scan row", func() error {
			rowsErr := rows.Scan(scanRow...)
			scanned = true
			if rowsErr != nil {
				return errz.Wrapf(errw(rowsErr), "query against %s", grip.Source().Handle)
			}
			return nil
		})
		if !scanned {
			// rows.Scan panicked, and left the rows locked. See resultState.
			state.rowsLocked = true
			return errz.Err(&RowsLeakedError{err: scanErr})
		}
		return scanErr
	}

	// convertRow returns the row in scanRow as a Record.
	convertRow := func() (record.Record, error) {
		// recFromScanRowFn returns a new Record with appropriate
		// copies of scanRow's data, thus freeing up scanRow
		// for reuse on the next call to rows.Scan.
		rec, convErr := recFromScanRowFn(scanRow)
		if convErr != nil {
			return nil, convErr
		}

		// Note: ultimately we should be able to ditch this
		//  check when we have more confidence in the codebase.
		if i, validErr := record.Valid(rec); validErr != nil {
			return nil, errz.Wrapf(validErr, "column [%d] (%s): unacceptable munged type %T",
				i, recMeta[i].Name(), rec[i])
		}

		if check != nil {
			return rec, check(rec)
		}
		return rec, nil
	}

	// toRecord returns the row in scanRow as a Record. Every driver's row
	// conversion runs here, so guard fails the query if it panics (gh1684).
	toRecord := func() (rec record.Record, err error) {
		err = guard("convert row", func() error {
			var convErr error
			rec, convErr = convertRow()
			return convErr
		})
		if err != nil {
			return nil, err
		}
		return rec, nil
	}

	// The first row is scanned before recw is opened, so that a query whose
	// first row fails to scan fails before recw.Open. A RecordWriter may do
	// something in Open that shouldn't happen for a failed query: an
	// --insert writer opens its destination there, which creates a missing
	// SQLite file (gh1599).
	//
	// The row is only scanned here, not converted to a Record: converting a
	// row can set the kind of a column whose kind is unknown, from the row's
	// value (record.SetKindIfUnknown). recw.Open must get recMeta as the
	// query result describes it, before any row: an --insert writer creates
	// the destination table from its kinds. Given "SELECT 1 AS x UNION ALL
	// SELECT '001'", converting first would make column x INTEGER, and store
	// '001' as 1.
	if hasNext {
		if err = scanCurrent(); err != nil {
			return err
		}
	}

	if w, ok := recw.(*DBWriter); ok {
		dbSrc, _ := grip.BackingSource()
		if err = w.setQuery(grip.Source(), dbSrc, recMeta); err != nil {
			return err
		}
	}

	// We use cancelFn to stop recw if a problem happens in this function.
	recwCancelFn := cancelFn
	var done atomic.Bool
	if query.more != nil {
		// Once recw has all of its records, the next result still needs ctx.
		recwCancelFn = func() {
			if !done.Load() {
				cancelFn()
			}
		}
	}
	recordCh, errCh, err := recw.Open(ctx, recwCancelFn, recMeta)
	if err != nil {
		// Cancel the query before the deferred rows.Close, which could
		// otherwise wait for the driver to read the rest of the rows.
		cancelFn()
		return errw(err)
	}
	state.recwOpened = true
	defer func() {
		done.Store(err == nil)
		close(recordCh)
	}()

	for hasNext {
		// The current row has been scanned into scanRow.
		var rec record.Record
		if rec, err = toRecord(); err != nil {
			cancelFn()
			return err
		}

		// We've got our new Record, now we need to decide
		// what to do.
		select {
		// If ctx is done, then we just return, we're done.
		case <-ctx.Done():
			if !errors.Is(context.Cause(ctx), errz.ErrStop) {
				// No need to log if it's errz.ErrStop, as it's a sentinel.
				lg.WarnIfError(log, lgm.CtxDone, ctx.Err())
			}
			return stopQuery(ctx, cancelFn, errCh, errw, ctx.Err())

		// If there's an err from the record writer, we
		// return that error and we're done. Note that the error
		// will be nil when the RecordWriter closes errCh on
		// successful completion.
		case err = <-errCh:
			lg.WarnIfError(log, "write record", err)
			cancelFn()
			return errw(err)

		// Otherwise, we send the record to recordCh. When
		// that send completes, the loop begins again for the
		// next row.
		case recordCh <- rec:
		}

		if hasNext, err = nextRow(); err != nil {
			return stopQuery(ctx, cancelFn, errCh, errw, err)
		}
		if hasNext {
			if err = scanCurrent(); err != nil {
				return stopQuery(ctx, cancelFn, errCh, errw, err)
			}
		}
	}

	// For extra safety, check rows.Err.
	if rows.Err() != nil {
		lg.WarnIfError(log, lgm.ReadDBRows, err)
		return stopQuery(ctx, cancelFn, errCh, errw, errw(rows.Err()))
	}

	return nil
}

// startQuery executes query against db, showing a progress waiter until the
// query returns its rows. It's part of QuerySQL.
func startQuery(ctx context.Context, log *slog.Logger, grip driver.Grip, db sqlz.DB,
	errw func(error) error, query sqlQuery,
) (*sql.Rows, error) {
	bar := progress.FromContext(ctx).NewWaiter("Execute query")
	rows, err := db.QueryContext(ctx, query.text, query.args...)
	bar.Stop()
	if err == nil {
		return rows, nil
	}

	handle := grip.Source().Handle
	if rc := query.rc; rc != nil && rc.Renderer.QueryError != nil {
		err = rc.Renderer.QueryError(rc, handle, query.text, err)
	}
	switch {
	case query.inScript:
		err = errw(err)
	case query.hideSQL:
		err = errz.Wrapf(errw(err), "SQL query against %s failed", handle)
	case query.isStmt:
		err = errz.Wrapf(errw(err), "SQL stmt against %s failed: %s", handle, query.text)
	default:
		err = errz.Wrapf(errw(err), "SQL query against %s failed: %s", handle, query.text)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		// The driver's error may include query text or values.
		logErr := err
		if query.hideSQL {
			logErr = ctxErr
		}
		log.Debug("Error received, but context was done", lga.Handle, handle, lga.Err, logErr)
		return nil, ctxDoneErr(ctx, err)
	}
	return nil, err
}

// PreferWriterErr returns waitErr, the error from a RecordWriter's Wait, in
// place of err, if err is only a context cancellation and waitErr is a real
// error. Otherwise it returns err. A RecordWriter may cancel the context it
// was opened with when it fails (see RecordWriter.Open), so code that sends
// records to it can stop with a cancellation error, while the writer's error,
// which is the one to report, is returned by Wait.
//
// A waitErr that is a bare context error (see isBareCtxErr) is taken to come
// from the same cancellation, or from a deadline that the sender shares, and
// so doesn't replace err.
func PreferWriterErr(err, waitErr error) error {
	if waitErr == nil || !errors.Is(err, context.Canceled) || isBareCtxErr(waitErr) {
		return err
	}
	return waitErr
}

// isBareCtxErr returns true if err is context.Canceled or
// context.DeadlineExceeded and nothing more: errors.Is matches it, and err
// adds no text to it. The output adapter, and DBWriter on a destination with
// transactions, report a bare context error when they only stop because ctx
// is done. An error that wraps a context error with more isn't bare: such as
// a destination's statement timeout, or DBWriter's PartialWriteError on a
// destination without transactions, which reports the rows written even when
// the cause is a cancellation, and so is worth reporting.
func isBareCtxErr(err error) bool {
	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, ctxErr) && err.Error() == ctxErr.Error() {
			return true
		}
	}
	return false
}

// stopQuery cancels the query's ctx via cancelFn, and returns the error to
// report for the stopped query. That's err, the query's own error, unless
// the RecordWriter's failure is what stopped the query: then it's the error
// the writer sent on errCh, wrapped by errw.
//
// When the writer fails, as when the reader of sq's stdout goes away, it
// sends its error and then cancels ctx, which stops a query that may be
// blocked waiting for its next row. The query then stops with a cancellation
// error. So the writer's error is used only if ctx was canceled before this
// call, and err is a cancellation: a real query error, such as an integer
// overflow, always stands. Nor is the writer's error used if it's a bare
// context error (see isBareCtxErr), which merely reports the cancellation.
// And err is kept if it contains a *RowsLeakedError: the caller needs that to
// avoid a cleanup that would block forever.
func stopQuery(ctx context.Context, cancelFn context.CancelFunc, errCh <-chan error,
	errw func(error) error, err error,
) error {
	defer cancelFn()

	if ctx.Err() == nil || !errors.Is(err, context.Canceled) {
		return err
	}
	if _, ok := errors.AsType[*RowsLeakedError](err); ok {
		return err
	}

	select {
	case writerErr := <-errCh:
		// When ctx is canceled from elsewhere, the writer reports that too,
		// which isn't the cause.
		if writerErr != nil && !isBareCtxErr(writerErr) {
			return errw(writerErr)
		}
	default:
	}
	return err
}

// RowsLeakedError is the error QuerySQL returns when the database driver
// panicked in rows.Scan, and QuerySQL left the rows open. The rows hold their
// connection, which is never released. Closing a *sql.Conn, or committing or
// rolling back a *sql.Tx, waits for the rows to be released, and so blocks
// forever. Its message is that of the underlying error.
type RowsLeakedError struct {
	err error
}

// Error implements error.
func (e *RowsLeakedError) Error() string {
	return e.err.Error()
}

// Unwrap returns the underlying error.
func (e *RowsLeakedError) Unwrap() error {
	return e.err
}

// Format implements fmt.Formatter. For %+v, it formats the underlying error,
// so that the output includes its stack trace, with the frames that panicked.
// Other verbs format the message, as for any error.
func (e *RowsLeakedError) Format(s fmt.State, verb rune) {
	if verb == 'v' && s.Flag('+') {
		if f, ok := e.err.(fmt.Formatter); ok {
			f.Format(s, verb)
			return
		}
	}
	_, _ = fmt.Fprintf(s, fmt.FormatString(s, verb), e.Error())
}

// guardQueryStep runs step, which calls into the database driver: rows.Next,
// rows.Scan, or the driver's row conversion. If step panics, guardQueryStep
// returns an error naming the source and the step, and the query fails
// instead of crashing sq. A driver can panic on a value it can't handle
// (gh1684, gh1750). After a panic in rows.Scan, the caller must not close
// the rows: see QuerySQL.
func guardQueryStep(log *slog.Logger, handle, name string, step func() error) error {
	return guardStep(log, "query against "+handle+": "+name, step)
}

// guardStep runs step. If step panics, guardStep logs the panic, and returns
// an error whose message starts with desc, which describes step.
func guardStep(log *slog.Logger, desc string, step func() error) (err error) {
	var finished bool
	defer func() {
		if finished {
			return
		}

		// The recovered value is nil for panic(nil) under
		// GODEBUG=panicnil=1. The step didn't finish all the same, so it's
		// still an error: a nil error could read as success, such as a nil
		// record that reads as the end of the results. The value is also nil
		// for runtime.Goexit, but then the goroutine exits after this func
		// anyway, and only the log line has an effect.
		r := recover()

		// The panic value is formatted, not wrapped. A wrapped value can
		// mislead: a panic with context.Canceled would read as a canceled
		// query. The error's stack trace still includes the frames that
		// panicked, because this deferred func runs on top of them.
		if r == nil {
			err = errz.Errorf("%s: did not finish", desc)
			log.Error("Step did not finish", lga.Err, err)
			return
		}
		err = errz.Errorf("%s: panic: %v", desc, r)
		log.Error("Recovered from panic", lga.Err, err)
	}()

	err = step()
	finished = true
	return err
}
