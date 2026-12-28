package libsq

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/samber/lo"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// queryPlan is how to execute a SLQ query. It has the whole query: nothing about
// it is decided once execution starts. See newQueryPlan.
type queryPlan struct {
	// qc has the statements to execute before and after the query.
	qc *QueryContext

	// target is the database that query executes on.
	target queryTarget

	// hints holds the kinds of result columns that rendering determined. For
	// example, SQLite and rqlite pin sum() to kind.Decimal. The driver applies
	// them when it builds the record metadata. See issues #839 and #848.
	hints map[int]kind.Kind

	// sql is the final query, for display. It's the same as query.text, unless
	// the query is a single read that the source's driver planned.
	sql string

	// noTableHandle is the source of a query without a table, if target is a
	// scratch database in place of that source.
	noTableHandle string

	// reads holds the reads to load into target before query executes. It's empty
	// unless target is a scratch database.
	reads []*plannedRead

	// query is the final query.
	query sqlQuery
}

// queryTarget is the database that a query executes on: a source, or else a
// scratch database. The zero value is no database.
type queryTarget struct {
	// grip is the source's grip, or nil.
	grip driver.Grip

	// scratch is the scratch database, or nil.
	scratch *driver.Scratch
}

func (qt queryTarget) isSet() bool { return qt.grip != nil || qt.scratch != nil }

func (qt queryTarget) source() *source.Source {
	if qt.scratch != nil {
		return qt.scratch.Source()
	}
	return qt.grip.Source()
}

func (qt queryTarget) sqlDriver() driver.SQLDriver {
	if qt.scratch != nil {
		return qt.scratch.SQLDriver()
	}
	return qt.grip.SQLDriver()
}

// open returns a grip on the database. If it's a scratch database, open creates it.
func (qt queryTarget) open(ctx context.Context) (driver.Grip, error) {
	if qt.scratch != nil {
		return qt.scratch.Open(ctx)
	}
	return qt.grip, nil
}

// plannedRead is a read of a source's table, whose rows are loaded into a table
// of a scratch database.
type plannedRead struct {
	fromGrip driver.Grip

	// plan is how to read fromTbl. See driver.PlanTableRead.
	plan *driver.TableReadPlan

	fromTbl tablefq.T

	// toTbl is the name that the final query has for the table.
	toTbl tablefq.T

	// isNative is true if the source's driver planned the read: it's a
	// driver.TableReadPlanner.
	isNative bool
}

// execute executes the plan, writing the results to recw. The session arg is the
// one that the query was planned with.
func (qp *queryPlan) execute(ctx context.Context, session *querySession, recw RecordWriter) error {
	log := lg.FromContext(ctx)
	if qp.query.hideSQL {
		log.Info("Execute SQL query", lga.Src, qp.target.source())
	} else {
		log.Info("Execute SQL query", lga.Src, qp.target.source(), lga.SQL, qp.query.text)
	}

	errw := qp.target.sqlDriver().ErrWrapFunc()

	// The sources are already open. The scratch database is opened after them, so
	// that it's closed before them: see driver.Scratch.Open.
	grip, err := qp.target.open(ctx)
	if err != nil {
		return err
	}

	if err = copyReads(ctx, grip, qp.reads); err != nil {
		return errw(err)
	}

	if err = session.setup(ctx, grip, qp.qc, false); err != nil {
		return err
	}
	conn := session.conn

	if err = querySQL(ctx, grip, conn, recw, qp.hints, qp.query); err != nil {
		return err
	}

	if conn != nil && len(qp.qc.PostExecStmts) > 0 {
		for _, stmt := range qp.qc.PostExecStmts {
			if _, err = conn.ExecContext(ctx, stmt); err != nil {
				return errw(err)
			}
		}
	}

	return nil
}

// copyReads copies the rows of each of reads to a table of the scratch database
// that grip is on.
func copyReads(ctx context.Context, grip driver.Grip, reads []*plannedRead) error {
	tasks := make([]*joinCopyTask, len(reads))
	for i, read := range reads {
		tasks[i] = &joinCopyTask{plannedRead: read, toGrip: grip}
	}

	switch {
	case len(tasks) == 0:
		return nil
	case len(tasks) == 1:
		return tasks[0].executeTask(ctx)
	case grip.SQLDriver().Dialect().SingleWriter:
		// A single-writer scratch DB (SQLite) permits only one write tx at a time.
		// Fan the copies in: run the source reads concurrently but funnel them
		// through a single serialized writer, so the copies don't contend on the
		// write lock (gh975) yet still overlap their reads (#995).
		return executeCopyTasksFanIn(ctx, tasks)
	default:
		// A multi-writer scratch DB tolerates concurrent writers, so the copies
		// run concurrently up to the errgroup limit.
		return runConcurrently(ctx, lo.Map(tasks, func(jt *joinCopyTask, _ int) func(context.Context) error {
			return jt.executeTask
		}))
	}
}

// runConcurrently runs fns concurrently, up to the errgroup limit.
func runConcurrently(ctx context.Context, fns []func(context.Context) error) error {
	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(tuning.OptErrgroupLimit.Get(options.FromContext(ctx)))

	for _, fn := range fns {
		g.Go(func() error {
			select {
			case <-gCtx.Done():
				return gCtx.Err()
			default:
			}
			return fn(gCtx)
		})
	}

	return g.Wait()
}

// joinCopyTask copies the rows of a read to a table of the scratch database that
// toGrip is on.
type joinCopyTask struct {
	*plannedRead
	toGrip driver.Grip
}

// read reads the rows to copy from the source, writing them to recw.
func (jt *joinCopyTask) read(ctx context.Context, recw RecordWriter) error {
	query := sqlQuery{text: jt.plan.Stmt, args: jt.plan.Args}
	if jt.isNative {
		lg.FromContext(ctx).Debug("Read table", lga.Src, jt.fromGrip.Source(), lga.SQL, jt.plan.Stmt)
		query.check = scratchCheck(jt.fromGrip, jt.toGrip)
	}
	return querySQL(ctx, jt.fromGrip, nil, recw, nil, query)
}

// executeTask copies the rows of jt.fromTbl to jt.toTbl.
func (jt *joinCopyTask) executeTask(ctx context.Context) error {
	log := lg.FromContext(ctx)
	destGrip, destTbl := jt.toGrip, jt.toTbl

	inserter := NewDBWriter(
		"Copy records",
		destGrip,
		destTbl.Table,
		tuning.OptRecBufSize.Get(destGrip.Source().Options),
		newJoinDestTableHook(destTbl),
	)

	queryErr := jt.read(ctx, inserter)
	// Wait for the inserter even if the query failed: it may still be rolling
	// back its tx, and the join DB may be closed and its file deleted next,
	// which on Windows fails while the file is still open (gh1463).
	affected, err := inserter.Wait() // Stop for the writer to finish processing
	if queryErr != nil {
		return errz.Wrapf(queryErr, "insert %s.%s failed", destGrip.Source().Handle, destTbl)
	}
	if err != nil {
		return errz.Wrapf(err, "insert %s.%s failed", destGrip.Source().Handle, destTbl)
	}
	log.Debug("Copied rows to dest", lga.Count, affected,
		lga.From, fmt.Sprintf("%s.%s", jt.fromGrip.Source().Handle, jt.fromTbl),
		lga.To, fmt.Sprintf("%s.%s", destGrip.Source().Handle, destTbl))
	return nil
}

// querySession keeps setup, any column checks that depend on it and the
// query on one connection. ExecSLQ closes it even if planning fails.
type querySession struct {
	conn      sqlz.DB
	dedicated *sql.Conn
	prepared  int
}

// setup runs the caller's statements once. If planning already needed the
// session, execution runs only the statements added by the renderer.
func (s *querySession) setup(ctx context.Context, grip driver.Grip, qc *QueryContext, forProbe bool) error {
	errw := grip.SQLDriver().ErrWrapFunc()
	stmts := qc.PreExecStmts[s.prepared:]
	if s.conn == nil {
		if len(qc.TxStmts) == 0 && len(stmts) == 0 && len(qc.PostExecStmts) == 0 {
			return nil
		}
		if err := s.open(ctx, grip, len(qc.TxStmts) > 0, forProbe); err != nil {
			return errw(err)
		}
		stmts = slices.Concat(qc.TxStmts, stmts)
	}

	for _, stmt := range stmts {
		if _, err := s.conn.ExecContext(ctx, stmt); err != nil {
			if len(qc.TxStmts) > 0 {
				return errz.Wrapf(errw(err), "SQL stmt against %s failed: %s", grip.Source().Handle, stmt)
			}
			return errw(err)
		}
	}
	s.prepared = len(qc.PreExecStmts)
	return nil
}

// open reserves a connection for session statements. A transaction normally
// pins its own connection, but a MySQL temporary table survives rollback, so
// a transaction that supplies the input for a column check needs one too.
func (s *querySession) open(ctx context.Context, grip driver.Grip, inTx, forProbe bool) error {
	db, err := grip.DB(ctx)
	if err != nil {
		return err
	}
	begin := db.BeginTx
	if !inTx || forProbe {
		if s.dedicated, err = db.Conn(ctx); err != nil {
			return errz.Err(err)
		}
		if !inTx {
			s.conn = s.dedicated
			return nil
		}
		begin = s.dedicated.BeginTx
	}

	// Use the server's default access mode. A read-only transaction could
	// reject a view that locks rows or calls a function such as nextval.
	// Rollback undoes transactional writes, but can't undo a sequence advance.
	tx, err := begin(ctx, nil)
	if err != nil {
		return errz.Err(err)
	}
	s.conn = tx
	return nil
}

func (s *querySession) close(log *slog.Logger, queryErr error) {
	if tx, ok := s.conn.(*sql.Tx); ok {
		rollbackQueryTx(log, tx, queryErr)
	}
	if s.dedicated != nil {
		closeQueryConn(log, s.dedicated, queryErr)
	}
}

// closeQueryConn closes conn, the connection that QuerySQL ran on, unless
// queryErr contains a *RowsLeakedError. Then the query's rows were left open
// on conn, and conn.Close would block forever, so conn isn't closed.
func closeQueryConn(log *slog.Logger, conn *sql.Conn, queryErr error) {
	if errz.Has[*RowsLeakedError](queryErr) {
		log.Warn("Not closing connection: query left rows open")
		return
	}
	// Setup can leave session state such as temporary tables behind.
	// Discard just this connection. The grip owns the pool and may reuse it.
	if err := conn.Raw(func(any) error { return sqldriver.ErrBadConn }); !errors.Is(err, sqldriver.ErrBadConn) {
		lg.WarnIfCloseError(log, lgm.CloseConn, conn)
	}
}

// rollbackQueryTx rolls back tx, the transaction that QuerySQL ran in, unless
// queryErr contains a *RowsLeakedError. Then the query's rows were left open
// on tx's connection, and tx.Rollback would block forever, so tx isn't rolled
// back.
func rollbackQueryTx(log *slog.Logger, tx *sql.Tx, queryErr error) {
	if errz.Has[*RowsLeakedError](queryErr) {
		log.Warn("Not rolling back transaction: query left rows open")
		return
	}
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		log.Warn("Failed to roll back transaction", lga.Err, err)
	}
}
