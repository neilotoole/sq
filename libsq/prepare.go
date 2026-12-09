package libsq

import (
	"context"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
)

// subqueryAlias is the alias of a subquery that has no table, such as one
// that selects only literals. A subquery that has a table is aliased with
// that table's alias or name. See queryModel.Inner.
const subqueryAlias = "sq_subquery"

// prepare prepares the pipeline to execute queryModel.
// When this method returns, targetGrip and targetSQL will be set,
// as will any tasks (which may be empty). The tasks must be executed
// against targetGrip before targetSQL is executed (the pipeline.execute
// method does this work).
func (p *pipeline) prepare(ctx context.Context, qm *queryModel) error {
	var err error
	p.targetSQL, err = p.renderModel(ctx, qm, false)
	return err
}

// renderModel renders qm into a SQL query. If qm reads from a subquery
// (qm.Inner), that subquery is rendered first, as the FROM clause. If isInner
// is true, qm is itself rendered as a subquery.
func (p *pipeline) renderModel(ctx context.Context, qm *queryModel, isInner bool) (string, error) {
	var (
		err   error
		inner *subqueryInfo
	)

	frags := &render.Fragments{}

	// After this switch, p.rc will be set.
	switch {
	case qm.Inner != nil:
		if frags.From, inner, err = p.renderFromSubquery(ctx, qm); err != nil {
			return "", err
		}
	case qm.Table == nil:
		if err = p.prepareNoTable(ctx, qm); err != nil {
			return "", err
		}
	case len(qm.Joins) > 0:
		jc := &joinClause{leftTbl: qm.Table, joins: qm.Joins}
		if frags.From, p.targetGrip, err = p.prepareFromJoin(ctx, jc); err != nil {
			return "", err
		}
	default:
		if frags.From, p.targetGrip, err = p.prepareFromTable(ctx, qm.Table); err != nil {
			return "", err
		}
	}

	p.rc.Fragments = frags
	rndr := p.rc.Renderer

	// sc is non-nil if qm reads from a subquery.
	sc := p.rc.SubqueryCols
	if sc != nil {
		sc.RowNumOrder = p.rowNumOrder(qm)
	}

	if isInner {
		// The query that reads from this subquery refers to its columns by
		// name, so the names must be distinct.
		p.rc.ColAliases = qm.renamedResultCols()
	}
	if sc == nil && qm.OrderBy != nil && qm.orderBeforeProj() {
		// The window of rownum() sorts on the same columns as the ORDER BY:
		// see renderOrderBy.
		p.rc.RowNumQualifiers = qm.shadowedOrderCols()
	}
	frags.Columns, err = rndr.SelectCols(p.rc, qm.Cols)
	p.rc.ColAliases, p.rc.RowNumQualifiers = nil, nil
	if err != nil {
		return "", err
	}

	if inner != nil {
		inner.applyKinds(p.rc, qm.Cols)
		p.scopeSubqueryCols(qm, isInner)
	}

	if qm.Distinct != nil {
		if frags.Distinct, err = rndr.Distinct(p.rc, qm.Distinct); err != nil {
			return "", err
		}
	}

	if qm.Range != nil {
		if frags.Range, err = rndr.Range(p.rc, qm.Range); err != nil {
			return "", err
		}
	}

	if qm.Where != nil {
		if frags.Where, err = rndr.Where(p.rc, qm.Where); err != nil {
			return "", err
		}
	}

	if sc != nil {
		sc.PreferAliases = true
	}

	// A subquery's row order only matters when it has a row range: without
	// one, the ORDER BY can't change the outer query's result. And SQL
	// Server rejects an ORDER BY in a subquery that has no OFFSET.
	if qm.OrderBy != nil && (!isInner || qm.Range != nil) {
		if frags.OrderBy, err = p.renderOrderBy(qm, isInner); err != nil {
			return "", err
		}
	}

	if sc != nil && (qm.GroupBy != nil || qm.Having != nil) {
		if sc.GroupExprs, err = p.groupExprs(qm); err != nil {
			return "", err
		}
		defer func() { sc.GroupExprs = nil }()
	}

	if qm.GroupBy != nil {
		if frags.GroupBy, err = p.renderGroupBy(qm); err != nil {
			return "", err
		}
	}

	if qm.Having != nil {
		if frags.Having, err = rndr.Having(p.rc, qm.Having); err != nil {
			return "", err
		}
	}

	for _, fn := range rndr.PreRender {
		if err = fn(p.rc, frags); err != nil {
			return "", err
		}
	}

	var sql string
	if sql, err = rndr.Render(p.rc, frags); err != nil {
		return "", err
	}

	p.qc.PreExecStmts = append(p.qc.PreExecStmts, frags.PreExecStmts...)
	p.qc.PostExecStmts = append(p.qc.PostExecStmts, frags.PostExecStmts...)

	return sql, nil
}

// scopeSubqueryCols sets p.rc.SubqueryCols for the clauses after qm's
// projection. The subquery's columns are qualified with its alias, so that
// they're distinct from the projection's aliases, unless a join brings in
// other tables' columns. A name of the projection's result columns that
// isn't a subquery column refers to the result column; in ORDER BY, GROUP
// BY and HAVING, it does so even if it is.
func (p *pipeline) scopeSubqueryCols(qm *queryModel, isInner bool) {
	sc := p.rc.SubqueryCols
	sc.Qualify = len(qm.Joins) == 0
	sc.Aliases = qm.aliasNames(isInner)
}

// qualifyResolved returns true if a selector that resolves to a subquery
// column can be qualified with the subquery's alias: the query doesn't join
// other tables, or the subquery's columns are known, so that a column of a
// joined table doesn't resolve to the subquery.
func qualifyResolved(qm *queryModel, sc *render.SubqueryCols) bool {
	return len(qm.Joins) == 0 || sc.Cols != nil
}

// renderOrderBy renders qm's ORDER BY.
func (p *pipeline) renderOrderBy(qm *queryModel, isInner bool) (string, error) {
	sc := p.rc.SubqueryCols
	var quals map[string]string
	if sc == nil && qm.orderBeforeProj() {
		// The order_by precedes the projection, in the query as written:
		// it sorts on the table's columns. One that a result column's name
		// would shadow is qualified.
		if quals = qm.shadowedOrderCols(); len(quals) > 0 {
			p.rc.ColQualifiers = quals
			defer func() { p.rc.ColQualifiers = nil }()
		}
	}

	switch {
	case sc == nil && !qm.orderAfterProj:
		return p.rc.Renderer.OrderBy(p.rc, qm.OrderBy)
	case sc == nil && isInner:
		// The subquery renames result columns whose names differ only in
		// case: an order_by after the projection that names such a column
		// sorts on its expression. A term that sorts on the table's column
		// isn't such a name.
		if colliding := collidingCols(qm); len(colliding) > 0 {
			exprs := map[string]string{}
			for _, col := range colliding {
				if _, ok := quals[naturalName(col)]; ok {
					continue
				}
				expr, err := render.ColExpr(p.rc, col)
				if err != nil {
					return "", err
				}
				exprs[naturalName(col)] = expr
			}
			p.rc.ColExprs = exprs
			defer func() { p.rc.ColExprs = nil }()
		}
		return p.rc.Renderer.OrderBy(p.rc, qm.OrderBy)
	case sc == nil:
		return p.rc.Renderer.OrderBy(p.rc, qm.OrderBy)
	case qm.sortsOnInnerCols():
		// The ordering moved out of the subquery: it sorts on the
		// subquery's columns.
		return render.OrderByCols(p.rc, qm.orderCols), nil
	case !qm.orderAfterProj && len(qm.Cols) > 0:
		// The order_by precedes the projection: it sorts on the subquery's
		// columns, which are qualified, so that a result column of the same
		// name doesn't shadow them. A name that isn't a column of the
		// subquery is a result column's.
		if refs := p.resultColRefs(qm, isInner); len(refs) > 0 {
			p.rc.ColRefs = refs
			defer func() { p.rc.ColRefs = nil }()
		}
		qualify, prefer := sc.Qualify, sc.PreferAliases
		sc.Qualify, sc.PreferAliases = qualifyResolved(qm, sc), false
		defer func() { sc.Qualify, sc.PreferAliases = qualify, prefer }()
		return p.rc.Renderer.OrderBy(p.rc, qm.OrderBy)
	}

	if refs := p.inputColRefs(qm.movedOrderKeys()); len(refs) > 0 {
		// The order_by precedes the projection, in the query as written: a
		// term that names a group key sorts on the column that the
		// projection reads, though a result column takes its name.
		p.rc.ColRefs = refs
		defer func() { p.rc.ColRefs = nil }()
	}

	// Result column names that differ only in case are ambiguous on SQLite
	// and SQL Server: such a column sorts on its expression. A subquery
	// renames such columns.
	if colliding := collidingCols(qm); len(colliding) > 0 && !isInner {
		exprs, err := p.colExprs(colliding)
		if err != nil {
			return "", err
		}
		sc.GroupExprs = exprs
		defer func() { sc.GroupExprs = nil }()
	}
	return p.rc.Renderer.OrderBy(p.rc, qm.OrderBy)
}

// inputColRefs returns the rendered references of the columns cols that a
// query reads, by the names of cols: see render.Context.ColRefs. A column
// of the subquery that the query reads from is qualified with the
// subquery's alias, and a joined table's column with its table.
func (p *pipeline) inputColRefs(cols map[string]inputCol) map[string]string {
	if len(cols) == 0 {
		return nil
	}

	enquote := p.rc.Dialect.Enquote
	refs := make(map[string]string, len(cols))
	for name, col := range cols {
		tbl := col.tbl
		if tbl == "" {
			tbl = p.rc.SubqueryCols.Alias
		}
		refs[name] = enquote(tbl) + "." + enquote(col.name)
	}
	return refs
}

// resultColRefs returns the rendered references of qm's result columns that
// its order_by names, and that aren't columns of the subquery that qm reads
// from, by name: see render.Context.ColRefs. The order_by precedes the
// projection, so any other name is a subquery column's. For example, the
// order_by sorts on the result column x in:
//
//	.first_name, .last_name | unique | order_by(.x) | .first_name:x
//
// If the subquery's columns aren't known, or if qm joins tables, the name
// could be a column that qm reads, and it's left for the database to bind.
func (p *pipeline) resultColRefs(qm *queryModel, isInner bool) map[string]string {
	sc := p.rc.SubqueryCols
	if sc.Cols == nil || len(qm.Joins) > 0 {
		return nil
	}

	var refs map[string]string
	aliases := qm.aliasNames(isInner)
	for _, term := range qm.OrderBy.Terms() {
		sel, ok := term.Selector().(*ast.ColSelectorNode)
		if !ok {
			continue
		}
		if _, known := sc.Cols["."+sel.ColName()]; known {
			continue
		}
		if alias, isAlias := aliases[sel.ColName()]; isAlias {
			if refs == nil {
				refs = map[string]string{}
			}
			refs[sel.ColName()] = p.rc.Dialect.Enquote(alias)
		}
	}
	return refs
}

// collidingCols returns qm's result columns whose names differ only in case
// from another's.
func collidingCols(qm *queryModel) []ast.ResultColumn {
	count := map[string]int{}
	for _, col := range qm.Cols {
		if name := naturalName(col); name != "" {
			count[strings.ToLower(name)]++
		}
	}
	var colliding []ast.ResultColumn
	for _, col := range qm.Cols {
		if count[strings.ToLower(naturalName(col))] > 1 {
			colliding = append(colliding, col)
		}
	}
	return colliding
}

// colExprs returns the rendered expressions of the result columns cols, by
// name. The expressions refer to the subquery's columns, not to the result
// column names: see render.SubqueryCols.GroupExprs.
func (p *pipeline) colExprs(cols []ast.ResultColumn) (map[string]string, error) {
	sc := p.rc.SubqueryCols
	aliases, prefer := sc.Aliases, sc.PreferAliases
	sc.Aliases, sc.PreferAliases = nil, false
	defer func() { sc.Aliases, sc.PreferAliases = aliases, prefer }()

	exprs := map[string]string{}
	for _, col := range cols {
		expr, err := render.ColExpr(p.rc, col)
		if err != nil {
			return nil, err
		}
		exprs[naturalName(col)] = expr
	}
	return exprs, nil
}

// rowNumOrder returns the ORDER BY clause of the window of rownum() in qm,
// which reads from a subquery. The window sorts on qm's ordering, or else on
// the subquery's ordering, if qm can't sort on that: see
// queryModel.rowNumCols. The clause is empty if there's neither, or if qm's
// ordering can't be rendered there.
func (p *pipeline) rowNumOrder(qm *queryModel) string {
	switch {
	case qm.sortsOnInnerCols():
		return render.OrderByCols(p.rc, qm.orderCols)
	case qm.OrderBy == nil && len(qm.rowNumCols) > 0:
		// The query can't sort on the subquery's ordering, but the window
		// can.
		return render.OrderByCols(p.rc, qm.rowNumCols)
	case qm.OrderBy == nil:
		return ""
	}

	// The window applies before the projection: it sorts on the subquery's
	// columns.
	sc := p.rc.SubqueryCols
	qualify, prefer := sc.Qualify, sc.PreferAliases
	sc.Qualify, sc.PreferAliases = qualifyResolved(qm, sc), false
	defer func() { sc.Qualify, sc.PreferAliases = qualify, prefer }()

	clause, err := p.rc.Renderer.OrderBy(p.rc, qm.OrderBy)
	if err != nil {
		// The subquery doesn't select the ordering's columns.
		return ""
	}
	return clause
}

// renderGroupBy renders qm's GROUP BY. A group_by that precedes the
// projection groups the columns that the projection reads, and names a
// result column only if no column that it reads has that name.
func (p *pipeline) renderGroupBy(qm *queryModel) (string, error) {
	sc := p.rc.SubqueryCols
	if sc != nil && qm.groupBeforeProj {
		prefer := sc.PreferAliases
		sc.PreferAliases, sc.GroupInputFirst, sc.ReadCols = false, true, readColNames(qm.Cols)
		defer func() { sc.PreferAliases, sc.GroupInputFirst, sc.ReadCols = prefer, false, nil }()
	}

	// The ORDER BY sorts on a group key that it qualifies (see
	// renderOrderBy), so the GROUP BY qualifies it too. A database such as
	// ClickHouse otherwise groups by the result column of that name, and
	// then can't sort on the table's column.
	switch {
	case sc == nil && qm.OrderBy != nil && qm.orderBeforeProj():
		if quals := qm.shadowedOrderCols(); len(quals) > 0 {
			p.rc.ColQualifiers = quals
			defer func() { p.rc.ColQualifiers = nil }()
		}
	case sc != nil && qm.OrderBy != nil:
		if refs := p.inputColRefs(qm.movedOrderKeys()); len(refs) > 0 {
			p.rc.ColRefs = refs
			defer func() { p.rc.ColRefs = nil }()
		}
	}
	return p.rc.Renderer.GroupBy(p.rc, qm.GroupBy)
}

// groupExprs returns the rendered expressions of qm's result columns whose
// names differ from the subquery's columns that they render as, by name, for
// GROUP BY and HAVING: see render.SubqueryCols.GroupExprs. That's an aliased
// column, or a column that the subquery renamed. The expressions refer to the
// subquery's columns, not to the result column names, which SQL Server can't
// group by.
func (p *pipeline) groupExprs(qm *queryModel) (map[string]string, error) {
	sc := p.rc.SubqueryCols
	aliases, prefer := sc.Aliases, sc.PreferAliases
	sc.Aliases, sc.PreferAliases = nil, false
	defer func() { sc.Aliases, sc.PreferAliases = aliases, prefer }()

	exprs := map[string]string{}
	for _, col := range qm.Cols {
		name := col.Alias()
		if name == "" {
			sub, ok, err := sc.ColName(col)
			if err != nil {
				return nil, err
			}
			if name = selectorColName(col); !ok || name == sub {
				continue
			}
		}
		expr, err := render.ColExpr(p.rc, col)
		if err != nil {
			return nil, err
		}
		exprs[name] = expr
	}
	return exprs, nil
}

// subqueryScope returns a description of the columns of qm.Inner, the
// subquery that qm reads from, against which qm resolves its selectors.
func subqueryScope(qm *queryModel) *render.SubqueryCols {
	alias := subqueryAliasFor(qm)
	sc := qm.Inner.subqueryCols()
	sc.Alias = alias
	sc.LeftTable = qm.Inner.sourceAlias()
	sc.Joined = len(qm.Joins) > 0
	sc.Tables = map[string]bool{alias: true}
	for _, name := range qm.Inner.tableNames() {
		sc.Tables[name] = true
	}
	for _, join := range qm.Joins {
		// A selector of a table that this query joins refers to that
		// table, even if a table of the same name is inside the subquery.
		if tbl := join.Table(); tbl.Alias() != "" {
			delete(sc.Tables, tbl.Alias())
		} else {
			delete(sc.Tables, tbl.Table().Table)
		}
	}
	return sc
}

// subqueryAliasFor returns the alias of qm.Inner, the subquery that qm reads
// from: the name or alias of its left table, so that a selector such as
// ".actor.first_name" still refers to it. If a table that qm joins has that
// name, a suffix is added: ClickHouse would read the joined table's name as
// the subquery's alias.
func subqueryAliasFor(qm *queryModel) string {
	alias := qm.Inner.sourceAlias()

	used := map[string]bool{}
	for _, join := range qm.Joins {
		tbl := join.Table()
		used[strings.ToLower(tbl.Table().Table)] = true
		if tbl.Alias() != "" {
			used[strings.ToLower(tbl.Alias())] = true
		}
	}
	if !used[strings.ToLower(alias)] {
		return alias
	}

	for n := 1; ; n++ {
		if alt := alias + "_" + strconv.Itoa(n); !used[strings.ToLower(alt)] {
			return alt
		}
	}
}

// subqueryInfo describes a rendered subquery: see pipeline.renderFromSubquery.
type subqueryInfo struct {
	// kinds is the subquery's render.Context.ResultColumnKinds.
	kinds map[int]kind.Kind

	// names holds the names of the subquery's result columns, by position.
	// It's nil if the subquery selects all columns.
	names []string
}

// applyKinds carries the subquery's forced result column kinds over to the
// outer query's result columns cols, in rc.ResultColumnKinds: a column that
// the outer query selects from the subquery keeps its kind. For example,
// Oracle's count() is pinned to kind.Int.
func (si *subqueryInfo) applyKinds(rc *render.Context, cols []ast.ResultColumn) {
	if len(si.kinds) == 0 {
		return
	}

	set := func(i int, knd kind.Kind) {
		if rc.ResultColumnKinds == nil {
			rc.ResultColumnKinds = map[int]kind.Kind{}
		}
		if _, ok := rc.ResultColumnKinds[i]; !ok {
			rc.ResultColumnKinds[i] = knd
		}
	}

	if len(cols) == 0 {
		// SELECT *: the subquery's columns come first, in order.
		for i, knd := range si.kinds {
			set(i, knd)
		}
		return
	}

	for i, col := range cols {
		// Only a selector of a subquery column, not of a joined table's
		// column of the same name, keeps the subquery column's kind.
		name, ok, err := render.SubqueryColName(rc, col)
		if err != nil || !ok {
			continue
		}

		for j, innerName := range si.names {
			if knd, ok := si.kinds[j]; ok && innerName == name {
				set(i, knd)
				break
			}
		}
	}
}

// renderFromSubquery renders qm.Inner, and returns the FROM clause, which
// reads from it as a subquery, and joins any of qm.Joins to it. On return,
// p.rc.SubqueryCols describes the subquery's columns.
func (p *pipeline) renderFromSubquery(ctx context.Context, qm *queryModel) (string, *subqueryInfo, error) {
	// The scope is built before rendering the subquery: rendering a
	// cross-source join can rename its tables.
	sc := subqueryScope(qm)

	innerSQL, err := p.renderModel(ctx, qm.Inner, true)
	if err != nil {
		return "", nil, err
	}

	// The kinds recorded while rendering the subquery's columns are carried
	// over by subqueryInfo.applyKinds.
	inner := &subqueryInfo{kinds: p.rc.ResultColumnKinds, names: qm.Inner.resultNames()}
	p.rc.ResultColumnKinds = nil

	// The subquery is aliased with the name or alias of its left table, so
	// that a selector such as ".actor.first_name" still refers to it.
	alias := sc.Alias
	p.rc.SubqueryCols = sc

	p.rc.Subquery = innerSQL
	defer func() { p.rc.Subquery = "" }()

	if len(qm.Joins) == 0 {
		return render.FromSubquery(p.rc, alias), inner, nil
	}

	leftTbl := qm.Inner.sourceTable()
	if leftTbl == nil || qm.Inner.isCrossSource() {
		return "", nil, errz.Errorf("invalid query: join {%s} can't follow a subquery of a cross-source join",
			qm.Joins[0].Text())
	}
	for _, join := range qm.Joins {
		if h := join.Table().Handle(); h != "" && h != leftTbl.Handle() {
			return "", nil, errz.Errorf("invalid query: cross-source join {%s} can't follow a subquery",
				join.Text())
		}
	}

	from, err := p.rc.Renderer.Join(p.rc, leftTbl, qm.Joins)
	return from, inner, err
}
