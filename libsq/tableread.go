package libsq

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file plans queries on a source whose driver is a
// driver.TableReadPlanner: its engine can't execute the SQL that sq renders
// for SLQ. Such a query is either one read of a table, which the source
// executes (see pipeline.prepareTableRead), or it's staged: each table's rows
// are copied to the scratch database, which executes the query (see
// pipeline.stageTables).

// readTable is a table that a query reads or joins, and whose source's driver
// is a driver.TableReadPlanner.
type readTable struct {
	planner driver.TableReadPlanner
	grip    driver.Grip

	// used holds the names of the columns that a staged query needs, other
	// than for the filters that the read can apply. If usesAll is true, it needs
	// every column.
	used map[string]bool

	table   tablefq.T
	cols    []driver.TableReadCol
	usesAll bool
}

// col returns the column of that name, or nil.
func (rt *readTable) col(name string) *driver.TableReadCol {
	for i := range rt.cols {
		if rt.cols[i].Name == name {
			return &rt.cols[i]
		}
	}
	return nil
}

// hasFold returns true if a column has that name in any case.
func (rt *readTable) hasFold(name string) bool {
	return slices.ContainsFunc(rt.cols, func(col driver.TableReadCol) bool { return strings.EqualFold(col.Name, name) })
}

// isStaged returns true if a query on the source named by handle executes on
// the scratch database, unless one read of a table is the whole query.
func (p *pipeline) isStaged(handle string) bool {
	if handle == "" || p.qc.Grips == nil {
		return false
	}
	src, err := p.qc.Collection.Get(handle)
	if err != nil {
		return false
	}
	drvr, err := p.qc.Grips.DriverOf(src, p.qc.openModeFor(src))
	if err != nil {
		return false
	}
	_, ok := drvr.(driver.TableReadPlanner)
	return ok
}

// loadReads sets p.reads, and checks the query's column names against the
// tables' columns. It does nothing if no table of the query is on a source
// whose driver is a driver.TableReadPlanner.
func (p *pipeline) loadReads(ctx context.Context) error {
	var tbls []*ast.TblSelectorNode
	for m := p.root; m != nil; m = m.Inner {
		tbls = append(tbls, m.levelTables()...)
	}
	if !slices.ContainsFunc(tbls, func(tbl *ast.TblSelectorNode) bool { return p.isStaged(tbl.Handle()) }) {
		return nil
	}
	// The query can use a name that sq gives to a table.
	if err := p.root.disambiguateLevels(ctx); err != nil {
		return err
	}

	p.reads = map[*ast.TblSelectorNode]*readTable{}
	otherCols := map[*ast.TblSelectorNode][]string{}
	for _, tbl := range tbls {
		grip, err := p.openHandle(ctx, tbl.Handle())
		if err != nil {
			return err
		}
		name := grip.QualifyTable(tbl.Table())
		planner, ok := grip.SQLDriver().(driver.TableReadPlanner)
		if !ok {
			if otherCols[tbl], err = colNames(ctx, grip, name); err != nil {
				return err
			}
			continue
		}
		rt := &readTable{planner: planner, grip: grip, table: name, used: map[string]bool{}}
		if rt.cols, err = planner.TableReadCols(ctx, grip, rt.table); err != nil {
			return err
		}
		p.reads[tbl] = rt
	}
	p.otherCols = otherCols
	return p.resolveReads()
}

// disambiguateLevels calls disambiguateTables for qm and each of its subqueries
// that the scratch database joins the tables of.
func (qm *queryModel) disambiguateLevels(ctx context.Context) error {
	for m := qm; m != nil; m = m.Inner {
		if m.isCrossSource() {
			if err := disambiguateTables(ctx, m.levelTables()); err != nil {
				return err
			}
		}
	}
	return nil
}

// sourceColNames returns the names of the columns that tbl has in its source.
func (p *pipeline) sourceColNames(ctx context.Context, tbl *ast.TblSelectorNode) ([]string, error) {
	grip, err := p.openHandle(ctx, tbl.Handle())
	if err != nil {
		return nil, err
	}
	name := grip.QualifyTable(tbl.Table())
	planner, ok := grip.SQLDriver().(driver.TableReadPlanner)
	if !ok {
		return colNames(ctx, grip, name)
	}
	cols, err := planner.TableReadCols(ctx, grip, name)
	if err != nil {
		return nil, err
	}
	return lo.Map(cols, func(col driver.TableReadCol, _ int) string { return col.Name }), nil
}

// openHandle returns the grip of the source named by handle.
func (p *pipeline) openHandle(ctx context.Context, handle string) (driver.Grip, error) {
	src, err := p.qc.Collection.Get(handle)
	if err != nil {
		return nil, err
	}
	return p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src))
}

// colNames returns the names of the columns of tbl, a table of grip's source.
func colNames(ctx context.Context, grip driver.Grip, tbl tablefq.T) ([]string, error) {
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, err
	}
	drvr := grip.SQLDriver()
	query := "SELECT * FROM " + tbl.Render(drvr.Dialect().Enquote) + " WHERE 1 = 0" //nolint:gosec // G202: tbl is quoted
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, drvr.ErrWrapFunc()(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)
	names, err := rows.Columns()
	return names, errz.Err(err)
}

// prepareTableRead prepares p to execute qm, the whole query, as a single read
// of a table, if the driver.TableReadPlanner of its source can do all of it.
// Otherwise it returns false.
func (p *pipeline) prepareTableRead(ctx context.Context, qm *queryModel) (bool, error) {
	rt := p.reads[qm.Table]
	if rt == nil {
		return false, nil
	}
	read, ok := p.wholeTableRead(qm, rt)
	if !ok {
		return false, nil
	}
	plan, err := rt.planner.PlanTableRead(ctx, rt.grip, read)
	if err != nil || !plan.Complete {
		return false, err
	}
	p.target, p.targetSQL, p.tableRead = queryTarget{grip: rt.grip}, plan.SQL, plan
	return true, nil
}

// wholeTableRead returns the read of rt that is all of qm, or false if qm does
// something that a read can't express.
func (p *pipeline) wholeTableRead(qm *queryModel, rt *readTable) (*driver.TableRead, bool) {
	if qm.Inner != nil || len(qm.Joins) > 0 || qm.GroupBy != nil || qm.Having != nil {
		return nil, false
	}
	filters, _, ok := p.tableFilters(qm, qm.Table)
	if !ok {
		return nil, false
	}
	read := &driver.TableRead{
		Table:    rt.table,
		Filters:  filters,
		Limit:    -1,
		Distinct: qm.Distinct != nil,
		Whole:    true,
		EveryRow: qm.returnsEveryRow(),
	}

	if name, isCount := countOnly(qm.Cols); isCount {
		// A row range, order or unique after a count applies to its one row.
		read.CountAs = name
		return read, qm.Range == nil && qm.OrderBy == nil && qm.Distinct == nil
	}

	for _, col := range qm.Cols {
		if selectorColName(col) == "" {
			return nil, false
		}
		match := p.inputMatch(qm, col)
		rc, isCol := match.only()
		if !isCol {
			return nil, false
		}
		read.Cols = append(read.Cols, driver.TableReadOutput{Col: rc.col.Name, Alias: col.Alias()})
	}

	if qm.OrderBy != nil {
		for _, term := range qm.OrderBy.Terms() {
			match := p.orderMatch(qm, term.Selector())
			rc, isCol := match.only()
			if !isCol {
				return nil, false
			}
			if slices.ContainsFunc(read.OrderBy, func(o driver.TableReadOrder) bool { return o.Col == rc.col.Name }) {
				// An earlier term sorts on the column.
				continue
			}
			read.OrderBy = append(read.OrderBy, driver.TableReadOrder{
				Col: rc.col.Name, Desc: term.Direction() == ast.OrderByDirectionDesc,
			})
		}
	}

	if rr := qm.Range; rr != nil {
		if rr.Limit < -1 {
			// The range ends before it starts.
			return nil, false
		}
		read.Offset, read.Limit = max(rr.Offset, 0), rr.Limit
	}
	return read, true
}

// countOnly returns the column name of cols, if it's only count().
func countOnly(cols []ast.ResultColumn) (string, bool) {
	if len(cols) != 1 {
		return "", false
	}
	fn, ok := cols[0].(*ast.FuncNode)
	if !ok || fn.IsProprietary() || !strings.EqualFold(fn.FuncName(), ast.FuncNameCount) || len(fn.Children()) > 0 {
		return "", false
	}
	return fn.Alias(), fn.Alias() != ""
}

// returnsEveryRow returns true if qm returns a row for each row of the table
// that it reads.
func (qm *queryModel) returnsEveryRow() bool {
	for m := qm; m != nil; m = m.Inner {
		if m.Where != nil || m.Distinct != nil || m.Having != nil || len(m.Joins) > 0 || m.aggregates() {
			return false
		}
		if m.Range != nil && (m.Range.Offset > 0 || m.Range.Limit != -1) {
			return false
		}
	}
	return true
}

// tableFilters returns the terms of qm's where clause that are filters on tbl,
// a table that qm reads or joins. The returned filters and terms correspond by
// index. The last result is true if those are all the terms of the clause.
func (p *pipeline) tableFilters(qm *queryModel, tbl *ast.TblSelectorNode) (
	filters []driver.TableReadFilter, terms []ast.Node, all bool,
) {
	if qm.Where == nil {
		return nil, nil, true
	}
	all = true
	for _, term := range splitOperator(qm.Where.Expr(), "&&") {
		if filter, ok := p.tableFilter(qm, tbl, term); ok {
			filters, terms = append(filters, filter), append(terms, term)
		} else {
			all = false
		}
	}
	return filters, terms, all
}

// tableFilter returns term, a term of the top-level AND of qm's where clause,
// as a filter on tbl, or false if it isn't one. A comparison with NULL isn't a
// filter: SLQ gives it the meaning of IS NULL.
//
// Every row that the query returns meets the term. That's so for a table that
// an outer join pads with NULLs too, but reading only the rows that meet the
// filter would pad more of the other table's rows, so such a table has no
// filters.
func (p *pipeline) tableFilter(qm *queryModel, tbl *ast.TblSelectorNode, term ast.Node,
) (filter driver.TableReadFilter, ok bool) {
	rt := p.reads[tbl]
	if rt == nil || qm.isPadded(tbl) {
		return filter, false
	}
	for i, node := range splitOperator(term, "||") {
		cmp, isComparison := comparisonOf(node)
		if !isComparison || cmp.isAggregate || cmp.op == "!=" {
			return filter, false
		}
		val, isVal := p.literalValue(cmp.operand)
		if !isVal {
			return filter, false
		}
		match := p.inputOrResultMatch(qm, cmp.sel)
		rc, isCol := match.only()
		if !isCol || rc.table != rt {
			return filter, false
		}

		op := driver.TableReadOp(cmp.op)
		if cmp.op == "==" {
			op = driver.TableReadOpEQ
		}
		switch {
		case i == 0:
			filter.Col, filter.Op = rc.col.Name, op
		case filter.Op != driver.TableReadOpEQ && filter.Op != driver.TableReadOpIn,
			op != driver.TableReadOpEQ, rc.col.Name != filter.Col:
			return filter, false
		default:
			filter.Op = driver.TableReadOpIn
		}
		filter.Vals = append(filter.Vals, val)
	}
	return filter, true
}

// isPadded returns true if the rows that qm's joins return can have NULLs in
// place of a row of tbl.
func (qm *queryModel) isPadded(tbl *ast.TblSelectorNode) bool {
	joined := slices.IndexFunc(qm.Joins, func(join *ast.JoinNode) bool { return join.Table() == tbl })
	for i, join := range qm.Joins {
		switch join.JoinType() {
		case jointype.Left, jointype.LeftOuter:
			if i == joined {
				return true
			}
		case jointype.Right, jointype.RightOuter:
			if i > joined {
				return true
			}
		case jointype.FullOuter:
			if i >= joined {
				return true
			}
		case jointype.Inner, jointype.Cross:
		}
	}
	return false
}

// levelTables returns the tables that qm itself reads and joins, and not those
// of a subquery.
func (qm *queryModel) levelTables() []*ast.TblSelectorNode {
	var tbls []*ast.TblSelectorNode
	if qm.Table != nil {
		tbls = append(tbls, qm.Table)
	}
	for _, join := range qm.Joins {
		tbls = append(tbls, join.Table())
	}
	return tbls
}

// stagedTableRead returns the read of tbl, a table that qm reads or joins, for
// a query that's executed on the scratch database, and the terms of qm's where
// clause that the read's filters are.
func (p *pipeline) stagedTableRead(qm *queryModel, tbl *ast.TblSelectorNode) (*driver.TableRead, []ast.Node) {
	rt := p.reads[tbl]
	filters, terms, all := p.tableFilters(qm, tbl)
	read := &driver.TableRead{
		Table:    rt.table,
		Filters:  filters,
		Limit:    -1,
		EveryRow: p.root.returnsEveryRow(),
	}
	if !rt.usesAll {
		read.Cols = []driver.TableReadOutput{}
		for _, col := range rt.cols {
			if rt.used[col.Name] {
				read.Cols = append(read.Cols, driver.TableReadOutput{Col: col.Name})
			}
		}
	}
	switch rr := qm.Range; {
	case rr == nil:
	case rr.Limit == 0:
		// Whatever qm does with the rows, it returns none.
		read.Limit = 0
	case rr.Limit > 0 && all && qm.Table == tbl && len(qm.Joins) == 0 &&
		qm.OrderBy == nil && qm.Distinct == nil && !qm.aggregates():
		read.Limit = max(rr.Offset, 0) + rr.Limit
	}
	return read, terms
}

// planStagedRead plans the read of tbl, a table of the source named by handle,
// for a query that's executed on the scratch database. The caller sets the
// result's toTbl.
func (p *pipeline) planStagedRead(ctx context.Context, qm *queryModel, tbl *ast.TblSelectorNode, handle string,
) (*plannedRead, error) {
	rt := p.reads[tbl]
	if rt == nil {
		grip, err := p.openHandle(ctx, handle)
		if err != nil {
			return nil, err
		}
		fromTbl := grip.QualifyTable(tbl.Table())
		plan, err := driver.PlanTableRead(ctx, grip, &driver.TableRead{Table: fromTbl, Limit: -1})
		if err != nil {
			return nil, err
		}
		return &plannedRead{fromGrip: grip, fromTbl: fromTbl, plan: plan}, nil
	}

	read, terms := p.stagedTableRead(qm, tbl)
	plan, err := driver.PlanTableRead(ctx, rt.grip, read)
	if err != nil {
		return nil, err
	}
	if p.appliedTerms == nil {
		p.appliedTerms = map[ast.Node]bool{}
	}
	for i, term := range terms {
		// If qm returns no rows, no filter makes a difference. The plan may have
		// ignored them, and the scratch database can't evaluate every filter: see
		// checkScratch.
		if read.Limit == 0 || slices.Contains(plan.Applied, i) {
			p.appliedTerms[term] = true
		}
	}
	return &plannedRead{fromGrip: rt.grip, fromTbl: rt.table, plan: plan, isNative: true}, nil
}

// renderWhere renders qm's where clause, without the terms that the reads of
// its tables apply.
func (p *pipeline) renderWhere(qm *queryModel) (string, error) {
	if len(p.appliedTerms) == 0 {
		return p.rc.Renderer.Where(p.rc, qm.Where)
	}
	terms := lo.Reject(splitOperator(qm.Where.Expr(), "&&"), func(term ast.Node, _ int) bool {
		return p.appliedTerms[term]
	})
	if len(terms) == 0 {
		return "", nil
	}
	exprs := make([]string, len(terms))
	for i, term := range terms {
		var err error
		if expr, ok := term.(*ast.ExprNode); ok {
			exprs[i], err = p.rc.Renderer.Expr(p.rc, expr)
		} else {
			exprs[i], err = render.RenderFuncArg(p.rc, term)
		}
		if err != nil {
			return "", err
		}
	}
	return "WHERE " + strings.Join(exprs, " AND "), nil
}

// checkScratch returns an error if the scratch database would have to order
// values that it doesn't order as their source does (see
// driver.TableReadCol.Unordered), or to compare a column with a value that it
// can't store exactly.
func (p *pipeline) checkScratch() error {
	if len(p.reads) == 0 {
		return nil
	}
	dia := p.target.sqlDriver().Dialect()
	for m := p.root; m != nil; m = m.Inner {
		for _, c := range p.clauses(m) {
			if p.appliedTerms[c.node] {
				continue
			}
			for _, sel := range orderedSelectors(c) {
				match := c.resolve(sel)
				for _, rc := range match.cols {
					if rc.col.Unordered {
						return errz.Errorf("%s: column {%s}: the scratch database (%s) doesn't order its values as the source does",
							rc.table.grip.Source().Handle, rc.col.Name, dia.Type)
					}
				}
			}
			for _, cmp := range comparisonsIn(c.node) {
				if val, ok := p.operands[cmp.operand]; ok && !scratchHolds(dia, val) {
					// The value may be from --arg, so it isn't in the error.
					return errz.Errorf("column {%s}: the scratch database (%s) can't exactly hold the value to compare it with",
						selectorColName(cmp.sel), dia.Type)
				}
			}
		}
	}
	return nil
}

// scratchHolds returns true if the scratch database, whose dialect is dia,
// stores val, a value of a record, without changing it.
func scratchHolds(dia dialect.Dialect, val any) bool {
	switch val := val.(type) {
	case decimal.Decimal:
		return dia.IngestDecimal.Holds(val.String())
	case float64:
		// SQLite stores NaN as NULL.
		return !math.IsNaN(val) || dia.Type != drivertype.SQLite
	case time.Time:
		// SQLite stores the text, and compares that.
		return (val.Year() >= 0 && val.Year() <= 9999) || dia.Type != drivertype.SQLite
	default:
		return true
	}
}

// scratchCheck returns a sqlQuery.check that fails a record of from with a
// value that to's database can't store exactly. The query would otherwise
// return, or compare, another value.
func scratchCheck(from, to driver.Grip) func(record.Meta, record.Record) error {
	dia := to.SQLDriver().Dialect()
	return func(recMeta record.Meta, rec record.Record) error {
		for i, val := range rec {
			if !scratchHolds(dia, val) {
				return errz.Errorf("%s: column {%s}: the scratch database (%s) can't hold %v exactly",
					from.Source().Handle, recMeta[i].Name(), dia.Type, val)
			}
		}
		return nil
	}
}

// stageFrom plans the reads of the tables that qm reads and joins, all of one
// source, which are loaded into a join DB, and returns the FROM clause that
// reads them there.
//
// On return, pipeline.rc and pipeline.target will be set.
func (p *pipeline) stageFrom(ctx context.Context, qm *queryModel) (fromClause string, err error) {
	if err = p.setJoinTarget(ctx); err != nil {
		return "", err
	}
	p.setTargetContext(ctx)
	p.useSourceNames(ctx, qm.Table.Handle())
	if err = p.stageTables(ctx, qm); err != nil {
		return "", err
	}
	if len(qm.Joins) > 0 {
		return p.rc.Renderer.Join(p.rc, qm.Table, qm.Joins)
	}
	return p.rc.Renderer.FromTable(p.rc, qm.Table)
}

// stageTables plans the reads of the tables that qm itself reads and joins, all
// of one source. It renames each table to its copy, whose name no other copy
// has: a query that joins a table to a subquery of the same table has two
// copies, which can hold different rows. The table keeps its name in qm, as its
// alias.
func (p *pipeline) stageTables(ctx context.Context, qm *queryModel) error {
	for _, tbl := range qm.levelTables() {
		read, err := p.planStagedRead(ctx, qm, tbl, tbl.Handle())
		if err != nil {
			return err
		}
		name := tbl.TblAliasOrName()
		read.toTbl = tablefq.New(p.uniqueStagedName(name))
		p.staged = append(p.staged, read)
		tbl.SetTable(read.toTbl.Table)
		tbl.SetAlias("")
		if name != read.toTbl.Table {
			tbl.SetAlias(name)
		}
		if err = p.nameTable(tbl, read.toTbl); err != nil {
			return err
		}
	}
	return nil
}

// uniqueStagedName returns name, with a suffix if a table of the scratch
// database already has it, and claims it. SQLite, the default scratch
// database, compares names case-insensitively.
func (p *pipeline) uniqueStagedName(name string) string {
	if p.stagedNames == nil {
		p.stagedNames = map[string]bool{}
	}
	candidate := name
	for n := 2; p.stagedNames[strings.ToLower(candidate)]; n++ {
		candidate = fmt.Sprintf("%s_%d", name, n)
	}
	p.stagedNames[strings.ToLower(candidate)] = true
	return candidate
}

// setTargetContext sets p.rc to render for p.target. A scratch database's version
// is left empty, as the database doesn't exist yet. The renderers of the engines
// that sq uses for scratch databases don't need it.
func (p *pipeline) setTargetContext(ctx context.Context) {
	drvr := p.target.sqlDriver()
	p.rc = &render.Context{
		Renderer:   drvr.Renderer(),
		Args:       p.qc.Args,
		TableNames: p.tableNames,
		Schema:     p.target.source().Schema,
		Dialect:    drvr.Dialect(),
	}
	if p.target.grip != nil {
		p.rc.DBSemver = dbSemverOf(ctx, p.target.grip)
	}
	for node, val := range p.operands {
		if p.rc.Operands == nil {
			p.rc.Operands = map[ast.Node]string{}
		}
		switch val := val.(type) {
		case string:
			p.rc.Operands[node] = p.rc.Renderer.QuoteString(val)
		case bool:
			p.rc.Operands[node] = strconv.FormatBool(val)
		case time.Time:
			// As the SQLite driver stores it.
			p.rc.Operands[node] = p.rc.Renderer.QuoteString(val.Format("2006-01-02 15:04:05.999999999-07:00"))
		case int64:
			p.rc.Operands[node] = strconv.FormatInt(val, 10)
		case float64:
			switch {
			case math.IsInf(val, 1):
				// SQLite has no literal for infinity, but reads this as one.
				p.rc.Operands[node] = "9e999"
			case math.IsInf(val, -1):
				p.rc.Operands[node] = "-9e999"
			default:
				p.rc.Operands[node] = strconv.FormatFloat(val, 'g', -1, 64)
			}
		case decimal.Decimal:
			// Without a trailing .0, which would make SQLite round a large number.
			p.rc.Operands[node] = val.String()
		case []byte:
			p.rc.Operands[node] = "x'" + hex.EncodeToString(val) + "'"
		}
	}
}

// setAggregateKinds sets the kind of each of qm's result columns that's the min
// or max of a column of a readTable to that column's kind. SQLite reports no
// type for the result of a function, so a time would be text, and a bool an
// int.
func (p *pipeline) setAggregateKinds(qm *queryModel) {
	if len(p.reads) == 0 {
		return
	}
	for i := range qm.Cols {
		match := p.resultMatch(qm, i)
		if !match.isAggregate || match.other || len(match.cols) != 1 || match.cols[0].col.Kind == kind.Unknown {
			continue
		}
		if p.rc.ResultColumnKinds == nil {
			p.rc.ResultColumnKinds = map[int]kind.Kind{}
		}
		p.rc.ResultColumnKinds[i] = match.cols[0].col.Kind
	}
}

// useSourceNames makes catalog() and schema() render as those of the source
// named by handle, in a query on that source that the scratch database
// executes.
func (p *pipeline) useSourceNames(ctx context.Context, handle string) {
	rndr := p.rc.Renderer
	use := func(fn string, name func(driver.SQLDriver, context.Context, sqlz.DB) (string, error)) {
		rndr.FunctionOverrides[fn] = func(*render.Context, *ast.FuncNode) (string, error) {
			grip, err := p.openHandle(ctx, handle)
			if err != nil {
				return "", err
			}
			db, err := grip.DB(ctx)
			if err != nil {
				return "", err
			}
			s, err := name(grip.SQLDriver(), ctx, db)
			return rndr.QuoteString(s), errz.Wrapf(err, "%s(): %s", fn, handle)
		}
	}
	use(ast.FuncNameCatalog, driver.SQLDriver.CurrentCatalog)
	use(ast.FuncNameSchema, driver.SQLDriver.CurrentSchema)
}
