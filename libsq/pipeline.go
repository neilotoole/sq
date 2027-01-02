package libsq

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

var errNeedsMetadata = errors.New("query model requires database metadata")

const (
	msgNoQuerySource    = "query does not specify source, and no active source"
	msgJoinWithoutTable = "invalid query: join doesn't have a preceding table selector"
)

// pipeline plans a SLQ query. Its result is a queryPlan. It opens the query's
// sources, but it doesn't create a scratch database, or read any rows.
type pipeline struct {
	// target is the database that targetSQL is for.
	target queryTarget

	// qc is the context in which the query is executed.
	qc *QueryContext

	// rc is the Context for rendering SQL.
	// Preparing a table sets it for a column check or for rendering
	// the final query.
	rc *render.Context

	// tableNames holds the name that each table has in targetSQL. Set it with
	// nameTable or nameTables. A read of a table from its source, whose rows
	// are copied to a scratch database, uses driver.Grip.QualifyTable instead.
	tableNames map[*ast.TblSelectorNode]tablefq.T

	// session is nil when planning without executing (SLQ2SQL).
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
	operands map[ast.Node]scratchOperand

	// tableRead is set if the query is a single read of a table, which its
	// driver planned. It's executed in place of targetSQL.
	tableRead *driver.TableReadPlan

	// appliedTerms holds the terms of the query's where clauses that the plans
	// of staged apply. The scratch database doesn't evaluate them again.
	appliedTerms map[ast.Node]bool

	// stagedNames holds the names, lowercased, of the tables that stageTables
	// creates in the scratch database.
	stagedNames map[string]bool

	// noTableHandle is the source of a query without a table, if the scratch
	// database executes the query in place of the source.
	noTableHandle string

	// targetSQL is the final SQL query, which executes on target.
	targetSQL string

	// staged holds the reads of the tables that targetSQL needs, if target is a
	// scratch database.
	staged []*plannedRead

	// checkOnly stops model validation at the first live metadata lookup.
	checkOnly bool
}

// newPipeline returns a pipeline for one query.
func newPipeline(qc *QueryContext) *pipeline {
	return &pipeline{qc: qc, tableNames: map[*ast.TblSelectorNode]tablefq.T{}}
}

// checkSources makes the checks of a that need qc.Collection, but don't open a
// source. It also sets the handles of a's tables: see useSourceHandles.
func checkSources(qc *QueryContext, a *ast.AST) error {
	if err := checkHandles(qc, a); err != nil {
		return err
	}
	if err := useSourceHandles(qc, a); err != nil {
		return err
	}
	if err := checkStartSource(qc, a); err != nil {
		return err
	}
	return checkListedTables(qc, a)
}

// checkHandles returns an error if a source handle in a isn't in
// qc.Collection. The first unknown handle, in query order, is reported.
func checkHandles(qc *QueryContext, a *ast.AST) error {
	for _, handle := range ast.NewInspector(a).FindHandles() {
		if _, err := qc.Collection.Get(handle); err != nil {
			return err
		}
	}
	return nil
}

// useSourceHandles sets the handle of each table in a that has one to the handle
// of its source. A query can name the active source as "@active" or by its own
// handle. Planning compares the handles of tables to tell if they're from the
// same source, so each source must have only one.
func useSourceHandles(qc *QueryContext, a *ast.AST) error {
	tbls := ast.FindNodes[*ast.TblSelectorNode](a)
	for _, join := range ast.FindNodes[*ast.JoinNode](a) {
		// A join's table isn't a child node, so FindNodes doesn't return it.
		tbls = append(tbls, join.Table())
	}
	for _, tbl := range tbls {
		if tbl == nil || tbl.Handle() == "" {
			continue
		}
		src, err := qc.Collection.Get(tbl.Handle())
		if err != nil {
			return err
		}
		tbl.SetHandle(src.Handle)
	}
	return nil
}

// checkStartSource returns an error if a starts with the handle of a source, and
// then lists tables, but doesn't read that source, as in "@a | @b.tbl".
//
// The handles of a's tables must be those of its sources: see useSourceHandles.
func checkStartSource(qc *QueryContext, a *ast.AST) error {
	segs := a.Segments()
	if len(segs) < 2 {
		return nil
	}
	handles := childrenOf[*ast.HandleNode](segs[0])
	tbls := childrenOf[*ast.TblSelectorNode](segs[1])
	if len(handles) == 0 || len(tbls) == 0 {
		return nil
	}
	src, err := qc.Collection.Get(handles[0].Handle())
	if err != nil {
		return err
	}

	// A join's table without a handle has the source of the first listed table.
	for _, join := range ast.FindNodes[*ast.JoinNode](a) {
		if join.Table() != nil {
			tbls = append(tbls, join.Table())
		}
	}
	if slices.ContainsFunc(tbls, func(tbl *ast.TblSelectorNode) bool { return tbl.Handle() == src.Handle }) {
		return nil
	}
	return errz.Errorf("invalid query: {%s} isn't used", ast.ElementText(handles[0]))
}

// checkListedTables returns an error if a table segment lists a table that the
// query doesn't read. The query reads the segment's first table. Each of the
// others must be the table of a join that follows it, as in
//
//	.a, .b | join(.b, .id)
//
// The handles in a must be those of its sources: see useSourceHandles.
func checkListedTables(qc *QueryContext, a *ast.AST) error {
	// A table without a handle belongs to the source of the leftmost table.
	var leftHandle string // Empty if that table has no handle either.
	if left := ast.NewInspector(a).FindFirstTableSelector(); left != nil {
		leftHandle = left.Handle()
	}
	handleOf := func(tbl *ast.TblSelectorNode) string {
		return cmp.Or(tbl.Handle(), leftHandle, qc.Collection.ActiveHandle())
	}

	for i, seg := range a.Segments() {
		tbls := childrenOf[*ast.TblSelectorNode](seg)
		if len(tbls) < 2 {
			continue
		}

		var joined []*ast.TblSelectorNode
		for _, s := range a.Segments()[i+1:] {
			for _, join := range childrenOf[*ast.JoinNode](s) {
				if join.Table() != nil {
					joined = append(joined, join.Table())
				}
			}
		}
		listed := slices.Clone(tbls[1:])
		// A table without an alias matches any join of that table. Match those
		// with an alias first, so that each gets the join with its alias.
		slices.SortStableFunc(listed, func(a, b *ast.TblSelectorNode) int {
			switch {
			case (a.Alias() == "") == (b.Alias() == ""):
				return 0
			case a.Alias() != "":
				return -1
			default:
				return 1
			}
		})
		for _, tbl := range listed {
			match := slices.IndexFunc(joined, func(j *ast.TblSelectorNode) bool {
				return j.Table() == tbl.Table() && handleOf(j) == handleOf(tbl) &&
					(tbl.Alias() == "" || tbl.Alias() == j.Alias())
			})
			if match < 0 {
				text := ast.ElementText(tbl)
				if !strings.HasPrefix(text, "@") {
					// In "@a.t, .u" or "@a | .t, .u", the source of .u is @a.
					text = cmp.Or(tbl.Handle(), leftHandle) + text
				}
				return errz.Errorf("table %s has no matching join", text)
			}
			// A join reads only one of the listed tables.
			joined = slices.Delete(joined, match, match+1)
		}
	}
	return nil
}

// childrenOf returns the children of seg that have type T.
func childrenOf[T ast.Node](seg *ast.SegmentNode) []T {
	var nodes []T
	for _, child := range seg.Children() {
		if node, ok := child.(T); ok {
			nodes = append(nodes, node)
		}
	}
	return nodes
}

// newQueryPlan parses query, and returns the plan to execute it. The session arg
// is nil if the plan is only rendered.
func newQueryPlan(ctx context.Context, qc *QueryContext, query string, session *querySession) (*queryPlan, error) {
	a, err := parseQuery(ctx, qc, query)
	if err != nil {
		return nil, err
	}

	if err = checkSources(qc, a); err != nil {
		return nil, err
	}

	// Rendering appends driver statements. Keep them local to this pipeline
	// so a later query using the same context doesn't inherit them.
	local := *qc
	local.PreExecStmts = slices.Clip(qc.PreExecStmts)
	local.PostExecStmts = slices.Clip(qc.PostExecStmts)
	p := newPipeline(&local)
	p.session = session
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

	return p.plan(), nil
}

// plan returns the plan that p has prepared.
func (p *pipeline) plan() *queryPlan {
	plan := &queryPlan{
		qc:            p.qc,
		target:        p.target,
		reads:         p.staged,
		sql:           p.targetSQL,
		noTableHandle: p.noTableHandle,
		query:         sqlQuery{rc: p.rc, text: p.targetSQL, hideSQL: len(p.qc.Args) > 0},
	}
	if p.target.scratch != nil {
		plan.joinEngine = newJoinEngine(p.target.scratch.Engine())
	}
	if p.tableRead != nil {
		// The values are args of the statement, and not part of its text.
		plan.query = sqlQuery{text: p.tableRead.Stmt, args: p.tableRead.Args}
	}
	if p.rc != nil {
		plan.hints = p.rc.ResultColumnKinds
	}
	return plan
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
	probe := newPipeline(p.qc)
	probe.checkOnly = true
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

// queryDriver returns the driver that will execute the query. If the target is
// a scratch database, that sets p.target.
func (p *pipeline) queryDriver(ctx context.Context, a *ast.AST) (driver.SQLDriver, error) {
	in := ast.NewInspector(a)
	tbl := in.FindFirstTableSelector()
	joins := ast.FindNodes[*ast.JoinNode](a)
	if tbl == nil {
		if len(joins) != 0 {
			return nil, errz.New(msgJoinWithoutTable)
		}
		if err := p.setNoTableTarget(ctx, a); err != nil {
			return nil, err
		}
		return p.target.sqlDriver(), nil
	}
	if tbl.Handle() == "" {
		tbl.SetHandle(p.qc.Collection.ActiveHandle())
		if tbl.Handle() == "" {
			return nil, errz.New(msgNoQuerySource)
		}
	}
	jc := &joinClause{leftTbl: tbl, joins: joins}
	if !jc.isSingleSource() || p.isStaged(tbl.Handle()) {
		if err := p.setJoinTarget(ctx); err != nil {
			return nil, err
		}
		return p.target.sqlDriver(), nil
	}

	src, err := p.qc.Collection.Get(tbl.Handle())
	if err != nil {
		return nil, err
	}
	// Preparation uses the same cached grip. Its driver can outlive a
	// change to the source behind a handle or to a document's scratch DB.
	grip, err := p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src))
	if err != nil {
		return nil, err
	}
	return grip.SQLDriver(), nil
}

// setNoTableTarget sets p.target for a query without a FROM clause.
func (p *pipeline) setNoTableTarget(ctx context.Context, a *ast.AST) error {
	if p.target.isSet() {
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
			return p.setScratchTarget(ctx, driver.ScratchEphemeral)
		}
	} else if src, err = p.qc.Collection.Get(handle); err != nil {
		return err
	}

	if p.isStaged(src.Handle) {
		p.noTableHandle = src.Handle
		return p.setScratchTarget(ctx, driver.ScratchEphemeral)
	}

	grip, err := p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src))
	if err != nil {
		return err
	}
	p.target = queryTarget{grip: grip}
	return nil
}

// setJoinTarget sets p.target to a join DB, for a cross-source join, or for a
// staged query: see pipeline.stageFrom.
func (p *pipeline) setJoinTarget(ctx context.Context) error {
	if p.target.isSet() {
		return nil
	}
	return p.setScratchTarget(ctx, driver.ScratchJoin)
}

// setScratchTarget sets p.target to a new scratch database, which is created
// when the plan is executed.
func (p *pipeline) setScratchTarget(ctx context.Context, role driver.ScratchRole) error {
	scratch, err := p.qc.Grips.NewScratch(ctx, role)
	if err != nil {
		return err
	}
	p.target = queryTarget{scratch: scratch}
	return nil
}

// prepareNoTable sets the rendering context for a query without a FROM clause.
func (p *pipeline) prepareNoTable(ctx context.Context, qm *queryModel) error {
	if err := p.setNoTableTarget(ctx, qm.AST); err != nil {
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

	fromGrip, err = p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src))
	if err != nil {
		return "", nil, err
	}

	if err = p.nameTables(fromGrip, tblSel); err != nil {
		return "", nil, err
	}

	rndr := fromGrip.SQLDriver().Renderer()
	p.rc = &render.Context{
		Renderer:    rndr,
		Args:        p.qc.Args,
		TableNames:  p.tableNames,
		Schema:      src.Schema,
		SortClauses: p.qc.SortClauses,
		Dialect:     fromGrip.SQLDriver().Dialect(),
		DBSemver:    p.tableDBSemver(ctx, fromGrip),
	}

	fromClause, err = rndr.FromTable(p.rc, tblSel)
	if err != nil {
		return "", nil, err
	}

	return fromClause, fromGrip, nil
}

// nameTables sets the names of tbls, which are tables of grip's source, for SQL
// that the source executes.
func (p *pipeline) nameTables(grip driver.Grip, tbls ...*ast.TblSelectorNode) error {
	for _, tbl := range tbls {
		if err := p.nameTable(tbl, grip.QualifyTable(tbl.Table())); err != nil {
			return err
		}
	}
	return nil
}

// nameTable sets the name that tbl has in p.targetSQL. A table can be named more
// than once, but not differently: SQL that's already rendered would be wrong.
func (p *pipeline) nameTable(tbl *ast.TblSelectorNode, name tablefq.T) error {
	if prev, ok := p.tableNames[tbl]; ok && prev != name {
		return errz.Errorf("table {%s} is already named %s in SQL: can't name it %s", tbl.Text(), prev, name)
	}
	p.tableNames[tbl] = name
	return nil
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
// When this function returns, pipeline.rc and pipeline.target will be set.
func (p *pipeline) prepareFromJoin(ctx context.Context, qm *queryModel) (fromClause string, err error) {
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
// On return, pipeline.rc and pipeline.target will be set.
func (p *pipeline) joinSingleSource(ctx context.Context, jc *joinClause) (fromClause string, err error) {
	src, err := p.qc.Collection.Get(jc.leftTbl.Handle())
	if err != nil {
		return "", err
	}

	fromGrip, err := p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src))
	if err != nil {
		return "", err
	}

	if err = p.nameTables(fromGrip, jc.tables()...); err != nil {
		return "", err
	}

	rndr := fromGrip.SQLDriver().Renderer()
	p.rc = &render.Context{
		Renderer:   rndr,
		Args:       p.qc.Args,
		TableNames: p.tableNames,
		Schema:     src.Schema,
		Dialect:    fromGrip.SQLDriver().Dialect(),
		DBSemver:   p.tableDBSemver(ctx, fromGrip),
	}

	p.target = queryTarget{grip: fromGrip}
	return rndr.Join(p.rc, jc.leftTbl, jc.joins)
}

// joinCrossSource plans the reads of the tables that qm joins, which are loaded
// into a join DB, and returns the FROM clause that joins them there.
//
// On return, pipeline.rc and pipeline.target will be set.
func (p *pipeline) joinCrossSource(ctx context.Context, qm *queryModel, jc *joinClause) (fromClause string, err error) {
	if err = p.setJoinTarget(ctx); err != nil {
		return "", err
	}
	p.setTargetContext(ctx)

	leftHandle := jc.leftTbl.Handle()
	// TODO: verify not empty

	tbls := jc.tables()

	if err = disambiguateTables(ctx, tbls); err != nil {
		return "", err
	}

	for _, tbl := range tbls {
		handle := tbl.Handle()
		if handle == "" {
			handle = leftHandle
		}
		read, err := p.planStagedRead(ctx, qm, tbl, handle)
		if err != nil {
			return "", err
		}
		read.toTbl = tablefq.New(tbl.TblAliasOrName())
		p.staged = append(p.staged, read)

		tbl.SyncTblNameAlias()
		if err = p.nameTable(tbl, read.toTbl); err != nil {
			return "", err
		}
	}

	return p.rc.Renderer.Join(p.rc, jc.leftTbl, jc.joins)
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
		name := tbl.Table()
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
		name := tbl.Table()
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
