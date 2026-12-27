package libsq

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/samber/lo"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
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

var errNeedsMetadata = errors.New("query model requires database metadata")

const (
	msgNoQuerySource    = "query does not specify source, and no active source"
	msgJoinWithoutTable = "invalid query: join doesn't have a preceding table selector"
)

// pipeline is used to execute a SLQ query,
// and write the resulting records to a RecordWriter.
type pipeline struct {
	// targetGrip is the destination for the ultimate SQL query to
	// be executed against.
	targetGrip driver.Grip

	// qc is the context in which the query is executed.
	qc *QueryContext

	// rc is the Context for rendering SQL.
	// Preparing a table sets it for a column check or for rendering
	// the final query.
	rc *render.Context

	// session is nil when rendering without executing (SLQ2SQL).
	session *querySession

	// tableSemver caches the version of the single-source query's database.
	tableSemver *string

	// root is the model of the whole query.
	root *queryModel

	// reads holds the tables of the query whose source's driver is a
	// driver.TableReadPlanner. See tableread.go.
	reads map[*ast.TblSelectorNode]*readTable

	// otherCols holds the names of the columns of the query's other tables, if
	// reads isn't empty.
	otherCols map[*ast.TblSelectorNode][]string

	// operands maps a value in the query to the one that the scratch database
	// compares a column of reads with. See driver.TableReadCol.Operand.
	operands map[ast.Node]any

	// tableRead is set if the query is a single read of a table, which its
	// driver planned. It's executed in place of targetSQL.
	tableRead *driver.TableReadPlan

	// appliedTerms holds the terms of the query's where clauses that the plans
	// of tasks apply. The scratch database doesn't evaluate them again.
	appliedTerms map[ast.Node]bool

	// stagedNames holds the names, lowercased, of the tables that stageTables
	// creates in the scratch database.
	stagedNames map[string]bool

	// noTableHandle is the source of a query without a table, if the scratch
	// database executes the query in place of the source.
	noTableHandle string

	// targetSQL is the ultimate SQL query to be executed against targetGrip.
	targetSQL string

	// tasks contains tasks that must be completed before targetSQL
	// is executed against targetGrip. Typically tasks is used to
	// set up the joindb before it is queried.
	tasks []tasker

	// tasksSingleWriter, when true, routes executeTasks through the fan-in copy
	// path (concurrent source reads funneled through a single serialized
	// writer) instead of the concurrent fused path. It is set from the join
	// destination's dialect.SingleWriter so that a single-writer joindb (SQLite)
	// serializes its writes rather than contending on the write lock and failing
	// with "database is locked" (gh975), while its source reads still overlap
	// (#995).
	tasksSingleWriter bool

	// checkOnly stops model validation at the first live metadata lookup.
	checkOnly bool
}

// checkHandles returns an error if a source handle in a isn't in
// qc.Collection. The pipeline looks up only the handles it uses, so without
// this check an unused unknown handle, such as @nope in
// "@sakila.actor | @nope", would be ignored. The first unknown handle, in
// query order, is reported.
func checkHandles(qc *QueryContext, a *ast.AST) error {
	for _, handle := range ast.NewInspector(a).FindHandles() {
		if _, err := qc.Collection.Get(handle); err != nil {
			return err
		}
	}
	return nil
}

// newPipeline parses query, returning a pipeline prepared for
// execution via pipeline.execute.
func newPipeline(ctx context.Context, qc *QueryContext, query string, session *querySession) (*pipeline, error) {
	log := lg.FromContext(ctx)

	a, err := ast.Parse(log, query)
	if err != nil {
		return nil, err
	}

	if err = checkHandles(qc, a); err != nil {
		return nil, err
	}

	// Rendering appends driver statements. Keep them local to this pipeline
	// so a later query using the same context doesn't inherit them.
	local := *qc
	local.PreExecStmts = slices.Clip(qc.PreExecStmts)
	local.PostExecStmts = slices.Clip(qc.PostExecStmts)
	p := &pipeline{qc: &local, session: session}
	if err = p.classifyFunctions(ctx, a); err != nil {
		return nil, err
	}

	qModel, err := p.buildQueryModel(ctx, a)
	if err != nil {
		return nil, err
	}

	p.root = qModel
	if err = p.prepare(ctx, qModel); err != nil {
		return nil, err
	}

	return p, nil
}

// classifyFunctions binds proprietary calls before planQuery decides which
// segments can share a SELECT. Only functions in projections affect that
// decision. A call in a filter alone should never cause an early ingest.
func (p *pipeline) classifyFunctions(ctx context.Context, a *ast.AST) error {
	if !slices.ContainsFunc(a.Segments(), func(seg *ast.SegmentNode) bool {
		return classifySegment(seg) == segProject && ast.HasFunc(seg, (*ast.FuncNode).IsProprietary)
	}) {
		return nil
	}
	// Opening a document source can consume the entire input. Reject
	// invalid plans before doing so.
	fns := ast.FindNodes[*ast.FuncNode](a)
	if err := p.checkInitialPlan(ctx, a, fns); err != nil {
		return err
	}
	drvr, err := p.queryDriver(ctx, a)
	if err != nil {
		return err
	}
	classify := drvr.Dialect().ClassifyFunc
	for _, fn := range fns {
		fn.Classify(classify)
	}
	return nil
}

// checkInitialPlan rejects a plan before opening a source only if no
// registered dialect can make it valid. For example, a native aggregate
// can put two filters in separate SELECTs where a scalar would leave
// them in the same SELECT. Try other classifications only on failure.
func (p *pipeline) checkInitialPlan(ctx context.Context, a *ast.AST, fns []*ast.FuncNode) error {
	probe := &pipeline{qc: p.qc, checkOnly: true}
	check := func() error {
		_, err := probe.buildQueryModel(ctx, a)
		if errors.Is(err, errNeedsMetadata) {
			// Only the final plan can check the database's column names.
			return nil
		}
		return err
	}
	initial := check()
	if initial == nil || p.qc.Grips == nil {
		return initial
	}
	drivers, ok := p.qc.Grips.RegisteredSQLDrivers()
	if !ok {
		// A custom provider may only know the actual driver at open time.
		return nil
	}
	for _, drvr := range drivers {
		classify := drvr.Dialect().ClassifyFunc
		changed := false
		for _, fn := range fns {
			before := fn.Class()
			fn.Classify(classify)
			changed = changed || fn.Class() != before
		}
		if changed && check() == nil {
			// classifyFunctions will bind the actual connection's dialect.
			return nil
		}
	}
	return initial
}

// queryDriver returns the driver that will execute the query. When the
// target is a scratch database, open it once for planning and rendering.
func (p *pipeline) queryDriver(ctx context.Context, a *ast.AST) (driver.SQLDriver, error) {
	in := ast.NewInspector(a)
	tbl := in.FindFirstTableSelector()
	joins := ast.FindNodes[*ast.JoinNode](a)
	if tbl == nil {
		if len(joins) != 0 {
			return nil, errz.New(msgJoinWithoutTable)
		}
		if err := p.openNoTable(ctx, a); err != nil {
			return nil, err
		}
		return p.targetGrip.SQLDriver(), nil
	}
	if tbl.Handle() == "" {
		tbl.SetHandle(p.qc.Collection.ActiveHandle())
		if tbl.Handle() == "" {
			return nil, errz.New(msgNoQuerySource)
		}
	}
	jc := &joinClause{leftTbl: tbl, joins: joins}
	if !jc.isSingleSource() || p.isStaged(tbl.Handle()) {
		if err := p.openJoin(ctx, jc); err != nil {
			return nil, err
		}
		return p.targetGrip.SQLDriver(), nil
	}

	src, err := p.qc.Collection.Get(tbl.Handle())
	if err != nil {
		return nil, err
	}
	// Preparation uses the same cached grip. Its driver can outlive a
	// change to the source behind a handle or to a document's scratch DB.
	grip, err := p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src.Handle))
	if err != nil {
		return nil, err
	}
	return grip.SQLDriver(), nil
}

// execute executes the pipeline, writing results to recw.
func (p *pipeline) execute(ctx context.Context, recw RecordWriter) error {
	log := lg.FromContext(ctx)
	query := sqlQuery{rc: p.rc, text: p.targetSQL, hideSQL: len(p.qc.Args) > 0}
	if p.tableRead != nil {
		// The values are args of the statement, and not part of its text.
		query = sqlQuery{text: p.tableRead.Stmt, args: p.tableRead.Args}
	}
	if query.hideSQL {
		log.Info("Execute SQL query", lga.Src, p.targetGrip.Source())
	} else {
		log.Info("Execute SQL query", lga.Src, p.targetGrip.Source(), lga.SQL, query.text)
	}

	errw := p.targetGrip.SQLDriver().ErrWrapFunc()

	// TODO: The tasks might like to be executed in parallel. However,
	// what happens if a task does something that is session/connection-dependent?
	// When the query executes later (below), it could be on a different
	// connection. Maybe the tasks need a means of declaring that they
	// must be executed on the same connection as the main query?
	if err := p.executeTasks(ctx); err != nil {
		return errw(err)
	}

	if err := p.session.setup(ctx, p.targetGrip, p.qc, false); err != nil {
		return err
	}
	conn := p.session.conn

	// Pass any result-column kind hints recorded during rendering (e.g.
	// SQLite/rqlite pinning sum() to kind.Decimal) so the driver can apply them
	// when building record metadata. See issues #839 and #848.
	var hints map[int]kind.Kind
	if p.rc != nil {
		hints = p.rc.ResultColumnKinds
	}

	if err := querySQL(ctx, p.targetGrip, conn, recw, hints, query); err != nil {
		return err
	}

	if conn != nil && len(p.qc.PostExecStmts) > 0 {
		for _, stmt := range p.qc.PostExecStmts {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				return errw(err)
			}
		}
	}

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

// executeTasks executes any tasks in pipeline.tasks.
// These tasks may exist if preparatory work must be performed
// before pipeline.targetSQL can be executed.
func (p *pipeline) executeTasks(ctx context.Context) error {
	switch len(p.tasks) {
	case 0:
		return nil
	case 1:
		return p.tasks[0].executeTask(ctx)
	default:
	}

	// A single-writer joindb (SQLite) permits only one write tx at a time. Fan
	// the copies in: run the source reads concurrently but funnel them through a
	// single serialized writer, so the copies don't contend on the write lock
	// (gh975) yet still overlap their reads (#995).
	if p.tasksSingleWriter {
		if copyTasks, ok := copyTasksOf(p.tasks); ok {
			return executeCopyTasksFanIn(ctx, copyTasks)
		}
		// joinCopyTask is the only tasker, so copyTasksOf always succeeds above.
		// This branch is unreachable today; if another tasker type is ever
		// introduced, serialize it rather than running concurrent writers
		// against the single-writer joindb (which would reintroduce gh975).
		return p.executeTasksSerial(ctx)
	}

	// A multi-writer joindb tolerates concurrent writers, so the fused copies
	// run concurrently up to the errgroup limit.
	return p.executeTasksConcurrent(ctx)
}

// executeTasksSerial runs the tasks one at a time, in order, checking for
// context cancellation before each.
func (p *pipeline) executeTasksSerial(ctx context.Context) error {
	for _, task := range p.tasks {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if err := task.executeTask(ctx); err != nil {
			return err
		}
	}
	return nil
}

// copyTasksOf returns tasks as a slice of *joinCopyTask, reporting false if any
// element is not a *joinCopyTask.
func copyTasksOf(tasks []tasker) ([]*joinCopyTask, bool) {
	copyTasks := make([]*joinCopyTask, len(tasks))
	for i, t := range tasks {
		ct, ok := t.(*joinCopyTask)
		if !ok {
			return nil, false
		}
		copyTasks[i] = ct
	}
	return copyTasks, true
}

// executeTasksConcurrent runs the tasks concurrently, up to the errgroup limit.
func (p *pipeline) executeTasksConcurrent(ctx context.Context) error {
	limit := tuning.OptErrgroupLimit.Get(options.FromContext(ctx))

	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(limit)

	for _, task := range p.tasks {
		g.Go(func() error {
			select {
			case <-gCtx.Done():
				return gCtx.Err()
			default:
			}
			return task.executeTask(gCtx)
		})
	}

	return g.Wait()
}

// openNoTable selects the target for a query without a FROM clause.
func (p *pipeline) openNoTable(ctx context.Context, a *ast.AST) error {
	if p.targetGrip != nil {
		return nil
	}

	var (
		src    *source.Source
		err    error
		handle = ast.NewInspector(a).FindFirstHandle()
	)
	if handle == "" {
		src = p.qc.Collection.Active()
		if !p.qc.Grips.IsSQLSource(src) {
			lg.FromContext(ctx).Debug("No active SQL source, will use an ephemeral db.")
			p.targetGrip, err = p.qc.Grips.OpenEphemeral(ctx)
			return err
		}
	} else if src, err = p.qc.Collection.Get(handle); err != nil {
		return err
	}

	if p.isStaged(src.Handle) {
		p.noTableHandle = src.Handle
		p.targetGrip, err = p.qc.Grips.OpenEphemeral(ctx)
		return err
	}

	p.targetGrip, err = p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src.Handle))
	return err
}

// prepareNoTable sets the rendering context for a query without a FROM clause.
func (p *pipeline) prepareNoTable(ctx context.Context, qm *queryModel) error {
	if err := p.openNoTable(ctx, qm.AST); err != nil {
		return err
	}
	p.setTargetContext(ctx)
	if p.noTableHandle != "" {
		p.useSourceNames(ctx, p.noTableHandle)
	}

	return nil
}

// prepareFromTable builds the "FROM table" fragment.
//
// When this function returns, pipeline.rc will be set.
func (p *pipeline) prepareFromTable(ctx context.Context, tblSel *ast.TblSelectorNode) (fromClause string,
	fromGrip driver.Grip, err error,
) {
	handle := tblSel.Handle()
	if handle == "" {
		handle = p.qc.Collection.ActiveHandle()
		if handle == "" {
			return "", nil, errz.New(msgNoQuerySource)
		}
	}

	src, err := p.qc.Collection.Get(handle)
	if err != nil {
		return "", nil, err
	}

	fromGrip, err = p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src.Handle))
	if err != nil {
		return "", nil, err
	}

	rndr := fromGrip.SQLDriver().Renderer()
	p.rc = &render.Context{
		Renderer: rndr,
		Args:     p.qc.Args,
		Schema:   src.Schema,
		Dialect:  fromGrip.SQLDriver().Dialect(),
		DBSemver: p.tableDBSemver(ctx, fromGrip),
	}

	fromClause, err = rndr.FromTable(p.rc, tblSel)
	if err != nil {
		return "", nil, err
	}

	return fromClause, fromGrip, nil
}

// tableDBSemver keeps the version used when checking a group key, even
// when the lookup failed. Retrying through the pool while rendering the
// same table or join could wait on the query's own connection.
func (p *pipeline) tableDBSemver(ctx context.Context, grip driver.Grip) string {
	if p.tableSemver == nil {
		version := dbSemverOf(ctx, grip)
		p.tableSemver = &version
	}
	return *p.tableSemver
}

// dbSemverOf returns grip's canonical semver, or "" if it can't be determined.
// Renderers compare "" below every feature-version threshold, so an
// undeterminable version falls back to SQL valid on all server versions rather
// than failing the query. This is normally a cache hit: the version is fetched
// as part of the connectivity check when the grip is opened (see
// driver.OpeningPing), so no extra round-trip is made here.
func dbSemverOf(ctx context.Context, grip driver.Grip) string {
	v, _ := grip.DBSemver(ctx)
	return v
}

// joinClause models the SQL "JOIN" construct.
type joinClause struct {
	leftTbl *ast.TblSelectorNode
	joins   []*ast.JoinNode
}

// tables returns a new slice containing all referenced tables.
func (jc *joinClause) tables() []*ast.TblSelectorNode {
	tbls := make([]*ast.TblSelectorNode, len(jc.joins)+1)
	tbls[0] = jc.leftTbl
	for i := range jc.joins {
		tbls[i+1] = jc.joins[i].Table()
	}

	return tbls
}

// handles returns the set of (non-empty) handles from the tables,
// without any duplicates.
func (jc *joinClause) handles() []string {
	handles := make([]string, len(jc.joins)+1)
	handles[0] = jc.leftTbl.Handle()
	for i := 0; i < len(jc.joins); i++ {
		handles[i+1] = jc.joins[i].Table().Handle()
	}

	handles = lo.Uniq(handles)
	handles = lo.Without(handles, "")
	return handles
}

// isSingleSource returns true if the joins refer to the same handle.
func (jc *joinClause) isSingleSource() bool {
	leftHandle := jc.leftTbl.Handle()

	for _, join := range jc.joins {
		joinHandle := join.Table().Handle()
		if joinHandle == "" {
			continue
		}

		if joinHandle != leftHandle {
			return false
		}
	}

	return true
}

// prepareFromJoin builds the "JOIN" clause.
//
// When this function returns, pipeline.rc will be set.
func (p *pipeline) prepareFromJoin(ctx context.Context, qm *queryModel) (fromClause string,
	fromConn driver.Grip, err error,
) {
	jc := &joinClause{leftTbl: qm.Table, joins: qm.Joins}
	switch {
	case !jc.isSingleSource():
		return p.joinCrossSource(ctx, qm, jc)
	case p.reads[qm.Table] != nil:
		return p.stageFrom(ctx, qm)
	default:
		return p.joinSingleSource(ctx, jc)
	}
}

// joinSingleSource sets up a join against a single source.
//
// On return, pipeline.rc will be set.
func (p *pipeline) joinSingleSource(ctx context.Context, jc *joinClause) (fromClause string,
	fromGrip driver.Grip, err error,
) {
	src, err := p.qc.Collection.Get(jc.leftTbl.Handle())
	if err != nil {
		return "", nil, err
	}

	fromGrip, err = p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src.Handle))
	if err != nil {
		return "", nil, err
	}

	rndr := fromGrip.SQLDriver().Renderer()
	p.rc = &render.Context{
		Renderer: rndr,
		Args:     p.qc.Args,
		Schema:   src.Schema,
		Dialect:  fromGrip.SQLDriver().Dialect(),
		DBSemver: p.tableDBSemver(ctx, fromGrip),
	}

	fromClause, err = rndr.Join(p.rc, jc.leftTbl, jc.joins)
	if err != nil {
		return "", nil, err
	}

	return fromClause, fromGrip, nil
}

// openJoin selects the scratch database for a cross-source join, or for a
// staged query: see pipeline.stageFrom.
func (p *pipeline) openJoin(ctx context.Context, jc *joinClause) error {
	if p.targetGrip != nil {
		return nil
	}

	handles := jc.handles()
	srcs := make([]*source.Source, 0, len(handles))
	for _, handle := range handles {
		src, err := p.qc.Collection.Get(handle)
		if err != nil {
			return err
		}
		srcs = append(srcs, src)
	}

	var err error
	p.targetGrip, err = p.qc.Grips.OpenJoin(ctx, srcs...)
	return err
}

// joinCrossSource returns a FROM clause that forms part of
// the SQL SELECT statement against fromDB.
//
// On return, pipeline.rc will be set.
func (p *pipeline) joinCrossSource(ctx context.Context, qm *queryModel, jc *joinClause) (fromClause string,
	fromDB driver.Grip, err error,
) {
	if err = p.openJoin(ctx, jc); err != nil {
		return "", nil, err
	}
	joinGrip := p.targetGrip
	p.setTargetContext(ctx)
	rndr := p.rc.Renderer

	leftHandle := jc.leftTbl.Handle()
	// TODO: verify not empty

	tbls := jc.tables()

	if err = disambiguateTables(ctx, tbls); err != nil {
		return "", nil, err
	}

	for _, tbl := range tbls {
		handle := tbl.Handle()
		if handle == "" {
			handle = leftHandle
		}
		var src *source.Source
		if src, err = p.qc.Collection.Get(handle); err != nil {
			return "", nil, err
		}
		var db driver.Grip
		if db, err = p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src.Handle)); err != nil {
			return "", nil, err
		}

		var plan *driver.TableReadPlan
		if plan, err = p.planStagedRead(ctx, qm, tbl); err != nil {
			return "", nil, err
		}
		task := &joinCopyTask{
			fromGrip: db,
			fromTbl:  tbl.Table(),
			plan:     plan,
			toGrip:   joinGrip,
			toTbl:    tbl.TblAliasOrName(),
		}

		tbl.SyncTblNameAlias()

		// specifyTableFully populated the AST node's table value with
		// any Catalog/Schema overrides from the source. Those are
		// source-side qualifiers and would render as
		// "catalog"."schema"."table" against the scratch DB, which
		// only knows the bare table name we copied into it. Normalize
		// the AST table to scratch-local form before rndr.Join below.
		// The copy task above already captured the source-qualified
		// fromTbl, so this doesn't affect the source-side fetch.
		if t := tbl.Table(); t.Catalog != "" || t.Schema != "" {
			tbl.SetTable(tablefq.New(t.Table))
		}

		p.tasks = append(p.tasks, task)
	}

	// Route copy execution based on what the joindb tolerates. A single-writer
	// joindb (SQLite) reports SingleWriter, so its copies fan in through one
	// serialized writer (concurrent reads, no write-lock contention; gh975 /
	// #995); a multi-writer joindb runs the fused copies concurrently up to the
	// errgroup limit.
	p.tasksSingleWriter = joinGrip.SQLDriver().Dialect().SingleWriter

	fromClause, err = rndr.Join(p.rc, jc.leftTbl, jc.joins)
	if err != nil {
		return "", nil, err
	}

	return fromClause, joinGrip, nil
}

// disambiguateTables gives an alias to each of tbls, the participants of a
// cross-source join, whose name another one has.
func disambiguateTables(ctx context.Context, tbls []*ast.TblSelectorNode) error {
	// Every cross-source join participant is copied into the join scratch
	// DB under a destination name taken from its user alias (if any) or
	// its bare table name. When two participants resolve to the same
	// destination, the second CREATE TABLE collides and the rendered
	// FROM/ON would also reference the same name on both sides
	// (ambiguous regardless). Disambiguate as follows:
	//
	//   - User aliases are sacrosanct. Two colliding user aliases are a
	//     user error and rejected up front.
	//   - Each unaliased participant tries to claim its bare table name;
	//     the first unaliased occurrence encountered wins it, unless a
	//     user alias elsewhere already claimed that name.
	//   - The remaining unaliased participants get a synthesized
	//     numeric-suffixed alias (name_2, name_3, ...) picked to be
	//     unique against every other destination in use, including any
	//     pre-existing name that happens to match a generated suffix.
	//
	// SQLite, the default scratch DB, compares identifier names
	// case-insensitively even when double-quoted, so "Actor" and
	// "actor" would still collide at CREATE TABLE time. Original casing
	// is preserved in the assigned alias and copied destination name —
	// only the membership-test key is folded.
	used := map[string]bool{}
	for _, tbl := range tbls {
		if tbl.Alias() == "" {
			continue
		}
		key := strings.ToLower(tbl.Alias())
		if used[key] {
			return errz.Errorf("cross-source join: duplicate table alias %q", tbl.Alias())
		}
		used[key] = true
	}
	// keepsBare keys nodes by pointer identity.
	keepsBare := map[*ast.TblSelectorNode]bool{}
	for _, tbl := range tbls {
		if tbl.Alias() != "" {
			continue
		}
		name := tbl.Table().Table
		key := strings.ToLower(name)
		if used[key] {
			continue
		}
		used[key] = true
		keepsBare[tbl] = true
	}
	log := lg.FromContext(ctx)
	for _, tbl := range tbls {
		if tbl.Alias() != "" || keepsBare[tbl] {
			continue
		}
		name := tbl.Table().Table
		n := 2
		candidate := fmt.Sprintf("%s_%d", name, n)
		for used[strings.ToLower(candidate)] {
			n++
			candidate = fmt.Sprintf("%s_%d", name, n)
		}
		used[strings.ToLower(candidate)] = true
		tbl.SetAlias(candidate)
		log.Debug("Synthesized cross-source join alias to avoid table-name collision",
			lga.Handle, tbl.Handle(), lga.From, name, lga.To, candidate)
	}
	return nil
}

// tasker is the interface for executing a DB task.
type tasker interface {
	// executeTask executes a task against the DB.
	executeTask(ctx context.Context) error
}

// joinCopyTask is a specification of a table data copy task to be performed
// for a cross-source join or a staged query. That is, the data in fromDB.fromTblName will
// be copied to a table in toGrip.
type joinCopyTask struct {
	fromGrip driver.Grip
	toGrip   driver.Grip

	// plan is how to read fromTbl. If it's nil, all of fromTbl is read. See
	// driver.TableReadPlanner.
	plan *driver.TableReadPlan

	fromTbl tablefq.T
	toTbl   tablefq.T
}

// read reads the rows to copy from the source, writing them to recw.
func (jt *joinCopyTask) read(ctx context.Context, recw RecordWriter) error {
	if jt.plan != nil {
		lg.FromContext(ctx).Debug("Read table", lga.Src, jt.fromGrip.Source(), lga.SQL, jt.plan.Stmt)
		return querySQL(ctx, jt.fromGrip, nil, recw, nil, sqlQuery{
			text:  jt.plan.Stmt,
			args:  jt.plan.Args,
			check: scratchCheck(jt.fromGrip, jt.toGrip),
		})
	}
	query := "SELECT * FROM " + jt.fromTbl.Render(jt.fromGrip.SQLDriver().Dialect().Enquote)
	return QuerySQL(ctx, jt.fromGrip, nil, recw, nil, query)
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
