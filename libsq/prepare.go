package libsq

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
)

// subqueryAlias is the alias of a subquery that has no table, such as one
// that selects only literals. A subquery that has a table is aliased with
// that table's alias or name. See queryModel.Inner.
const subqueryAlias = "sq_subquery"

// prepare prepares the pipeline to execute queryModel.
// When this method returns, target and targetSQL will be set, as will
// staged (which may be empty): the reads to load into target before
// targetSQL is executed. The queryPlan.execute method does that work.
func (p *pipeline) prepare(ctx context.Context, qm *queryModel) error {
	err := p.loadReads(ctx)
	if err != nil {
		return err
	}
	if done, readErr := p.prepareTableRead(ctx, qm); done || readErr != nil {
		return readErr
	}
	if p.targetSQL, err = p.renderModel(ctx, qm, false); err != nil {
		return err
	}
	return p.checkScratch()
}

// renderModel renders qm into a SQL query. If qm reads from a subquery
// (qm.Inner), that subquery is rendered first, as the FROM clause. If isInner
// is true, qm is itself rendered as a subquery.
func (p *pipeline) renderModel(ctx context.Context, qm *queryModel, isInner bool) (string, error) {
	var (
		err   error
		inner *subqueryInfo
	)

	frags := &render.Fragments{
		OuterJoin: slices.ContainsFunc(qm.Joins, func(j *ast.JoinNode) bool { return j.JoinType().IsOuter() }),
	}

	// After this switch, p.rc and p.target will be set.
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
		if frags.From, err = p.prepareFromJoin(ctx, qm); err != nil {
			return "", err
		}
	case p.reads[qm.Table] != nil:
		if frags.From, err = p.stageFrom(ctx, qm); err != nil {
			return "", err
		}
	default:
		var grip driver.Grip
		if frags.From, grip, err = p.prepareFromTable(ctx, qm.Table); err != nil {
			return "", err
		}
		p.target = queryTarget{grip: grip}
	}

	p.rc.Fragments = frags
	p.rc.OrderBy = qm.OrderBy
	rndr := p.rc.Renderer

	p.skipRepeatedOrderTerms(qm)

	// sc is non-nil if qm reads from a subquery.
	sc := p.rc.SubqueryCols
	switch {
	case !qm.numbersRows():
	case sc != nil:
		sc.RowNumOrder = p.rowNumOrder(qm)
	case qm.OrderBy != nil:
		// The window of rownum() sorts on the same columns as the ORDER BY:
		// see renderOrderBy.
		if p.rc.RowNumRefs, err = p.clauseRefs(qm, isInner, clauseWindow); err != nil {
			return "", err
		}
	}

	if isInner {
		// The query that reads from this subquery refers to its columns by
		// name, so the names must be distinct.
		p.rc.ColAliases = qm.renamedResultCols()
	}
	frags.Columns, err = p.selectCols(qm)
	p.rc.ColAliases, p.rc.RowNumRefs = nil, nil
	if err != nil {
		return "", err
	}
	frags.Columns = p.renderHiddenOrderCols(qm, frags.Columns)
	p.setAggregateKinds(qm)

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
		if frags.Where, err = p.renderWhere(qm); err != nil {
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

	if qm.GroupBy != nil {
		if frags.GroupBy, err = p.renderGroupBy(qm, isInner); err != nil {
			return "", err
		}
	}

	if qm.Having != nil {
		if frags.Having, err = p.renderHaving(qm, isInner); err != nil {
			return "", err
		}
	}

	if qm.GroupBy != nil && frags.GroupBy == "" {
		// Only constant group keys were omitted. A group requires input
		// rows, even when the SQL aggregates it without a GROUP BY.
		having := "HAVING max(1) = 1"
		if frags.Having != "" {
			having += " AND (" + strings.TrimPrefix(frags.Having, "HAVING ") + ")"
		}
		frags.Having = having
	}

	frags.Hint = p.noMergeHint(qm, isInner, frags)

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

// renderHiddenOrderCols adds sort keys carried to the next SELECT. A SELECT
// * reading such a subquery lists its visible columns so the keys stay hidden.
func (p *pipeline) renderHiddenOrderCols(qm *queryModel, columns string) string {
	enquote := p.rc.Dialect.Enquote
	if len(qm.Cols) == 0 && qm.Inner != nil && len(qm.Inner.hiddenOrderCols) > 0 {
		names := qm.resultNames()
		for i, name := range names {
			names[i] = enquote(name)
		}
		columns = strings.Join(names, ", ")
	}
	if len(qm.hiddenOrderCols) == 0 {
		return columns
	}
	var selected strings.Builder
	selected.WriteString(columns)
	for _, col := range qm.hiddenOrderCols {
		selected.WriteString(", " + p.inputRef(col.source) + " AS " + enquote(col.name))
	}
	return selected.String()
}

// noMergeHint returns the optimizer hint that keeps the database from merging
// the subquery that qm reads from into qm, if the database needs one (see
// render.Renderer.NoMergeHint), or empty. frags holds qm's rendered clauses.
//
// MySQL needs the hint where a clause names a column of the subquery in
// full, and a result column has that column's name, as in
//
//	SELECT `first_name` AS `actor_id` FROM (...) `actor` ORDER BY `actor`.`actor_id`
//
// Once MySQL has merged the subquery, it binds `actor`.`actor_id` to the
// result column in ORDER BY, GROUP BY and HAVING, if a subquery inside the
// merged one has the same alias, as sq's subqueries do. A result column that
// selects the column under its own name is that column either way. A joined
// table's column of that name isn't, so it gets the hint too, though MySQL
// was only seen to go wrong for a column of the subquery itself.
//
// A result column has a name without an alias too: a selector's column name,
// as in ".payment.customer_id", which can select the subquery's column
// customer_id_1. And a subquery renames a result column whose name another
// has: see queryModel.resultNames.
func (p *pipeline) noMergeHint(qm *queryModel, isInner bool, frags *render.Fragments) string {
	rndr, sc := p.rc.Renderer, p.rc.SubqueryCols
	if rndr.NoMergeHint == nil || sc == nil {
		return ""
	}

	// MySQL matches the names of columns case-insensitively.
	clauses := strings.ToLower(frags.OrderBy + " " + frags.GroupBy + " " + frags.Having)

	r := p.resolver(qm)
	enquote := p.rc.Dialect.Enquote
	for i, col := range qm.Cols {
		name := naturalName(col)
		if isInner {
			name = r.names[i]
		}
		if name == "" {
			continue
		}
		if in, ok := r.inputOfResult(i); ok && in.tbl == "" && strings.EqualFold(in.name, name) {
			continue
		}
		if strings.Contains(clauses, strings.ToLower(p.rc.FromName(sc.Alias)+"."+enquote(name))) {
			return rndr.NoMergeHint(p.rc, sc.Alias)
		}
	}
	return ""
}

// scopeSubqueryCols sets p.rc.SubqueryCols for the clauses after qm's
// projection. The subquery's columns are qualified with its alias, so that
// they're distinct from the projection's aliases, unless a join brings in
// other tables' columns. A name of the projection's result columns that
// isn't a subquery column refers to the result column. What a name of ORDER
// BY, GROUP BY or HAVING refers to is decided by the resolver first: see
// clauseRefs.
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

// clauseKind is a clause of a SELECT whose names the resolver decides: see
// pipeline.clauseRefs.
type clauseKind int

const (
	clauseOrderBy clauseKind = iota

	// clauseWindow is the ORDER BY of the window of rownum(), which sorts
	// on the query's ordering.
	clauseWindow
	clauseGroupBy
	clauseHaving
)

// resolver returns a resolver for qm, the query that p is rendering.
func (p *pipeline) resolver(qm *queryModel) *resolver {
	sc := p.rc.SubqueryCols
	if sc == nil {
		return newResolver(qm, nil)
	}

	// The scope as renderFromSubquery built it, without the state that
	// rendering sets on it.
	scope := *sc
	scope.Aliases, scope.PreferAliases, scope.BySource = nil, false, false
	return newResolver(qm, &scope)
}

// clauseRefs returns the rendered references of the names in a clause of qm,
// by name: see render.Context.ColRefs. The names are those of the column
// selectors without a table: what each refers to is decided by the resolver.
// A name that the resolver can't place has no reference, and renders as any
// other selector does.
func (p *pipeline) clauseRefs(qm *queryModel, isInner bool, clause clauseKind) (map[string]string, error) {
	var sels []*ast.ColSelectorNode
	switch clause {
	case clauseOrderBy, clauseWindow:
		for _, term := range qm.OrderBy.Terms() {
			if sel, ok := term.Selector().(*ast.ColSelectorNode); ok {
				sels = append(sels, sel)
			}
		}
	case clauseGroupBy:
		sels = bareSelectors(qm.GroupBy)
	case clauseHaving:
		sels = bareSelectors(qm.Having)
	}
	r := p.resolver(qm)
	refs := map[string]string{}
	seen := map[string]bool{}
	for _, sel := range sels {
		name := sel.ColName()
		if seen[name] {
			continue
		}
		seen[name] = true

		var ref colRef
		switch clause {
		case clauseOrderBy, clauseWindow:
			ref = r.orderRef(sel, qm.orderBeforeProj())
		case clauseGroupBy:
			ref = r.groupRef(sel, qm.groupBeforeProj, false)
			// If the columns that the query reads are known, and none has the
			// name, it's the result column's.
			if _, asked := r.askedCol(name); !asked && !r.inputsKnown() && r.isLeftToDatabase(name, qm.groupBeforeProj, ref) {
				return nil, errz.Errorf("invalid query: can't tell whether {.%s} is a column or a result column", name)
			}
		case clauseHaving:
			ref = r.groupRef(sel, qm.havingBeforeProj, true)
		}

		rendered, ok, err := p.renderRef(r, isInner, clause, name, ref)
		if err != nil {
			return nil, err
		}
		if ok {
			refs[name] = rendered
		}
	}
	return refs, nil
}

// renderRef renders ref, what the name names in a clause of the query that r
// resolves. It returns false if the name renders as any other selector does.
// The reference is empty for a term that's left out of an ORDER BY: see
// render.Context.ColRefs.
//
// A column that the query reads is named in full, with its table or with the
// subquery's alias, so that no result column's name shadows it. A query that
// reads from one table only does so where a result column takes the name: its
// SQL is otherwise as it always was. A query that joins tables names the
// column's table: another of its tables could have a column of that name.
//
// A result column is named by its alias in ORDER BY, which is the one clause
// that every database lets name it. If another result column has that name
// in another case, the name is ambiguous on databases such as SQLite, and
// the ORDER BY sorts on the column's expression. It does so too for a joined
// table's column that's selected without an alias, whose name another of the
// tables could have. The other clauses render its expression, which the
// database evaluates again there: the window of rownum() doesn't sort on the
// values of a column that isn't deterministic, such as "_random():k" (#1756).
// A HAVING on MySQL, MariaDB or BigQuery names an expression's alias instead:
// see render.Renderer.HavingAlias. So does a HAVING on a database that prefers
// an alias to a column, if the query reads from tables and the expression has an
// aggregate: see havingPrefersAlias. The expression could then need its own
// columns' tables, because the alias can have the name of one.
//
// A result column that's a constant, such as "1:g", is never rendered as its
// expression in ORDER BY or GROUP BY, where an integer is a result column's
// position. Sorting on a constant doesn't order the rows, so the ORDER BY
// leaves the term out. Nor does grouping by a constant split the rows into
// groups, so the GROUP BY of a projection that aggregates leaves the term
// out too: its alias could be bound to a column that the query reads, which
// GROUP BY binds a name to first. If all keys are omitted, renderModel adds a
// HAVING condition to keep the group only when there are input rows. A
// projection without an aggregate keeps its GROUP BY and names the constant
// by its alias.
func (p *pipeline) renderRef(r *resolver, isInner bool, clause clauseKind, name string, ref colRef,
) (rendered string, ok bool, err error) {
	enquote := p.rc.Dialect.Enquote
	switch ref.kind {
	case refInput:
		if ref.rowNumAlias && p.rc.Renderer.RowNumGroupKey {
			return enquote(name), true, nil
		}
		if r.sc == nil && len(r.qm.Joins) == 0 && !r.shadows(name) {
			return "", false, nil
		}
		return p.inputRef(ref.input), true, nil
	case refName:
		return enquote(name), true, nil
	case refResult:
		col := r.qm.Cols[ref.result]
		alias := naturalName(col)
		if isInner {
			// A subquery's result columns have distinct names.
			alias = r.names[ref.result]
		}
		if clause == clauseOrderBy {
			_, isTblCol := col.(*ast.TblColSelectorNode)
			_, isCol := col.(*ast.ColSelectorNode)
			inJoin := col.Alias() == "" && len(r.qm.Joins) > 0
			switch {
			case isInner && (!isCol || r.sc == nil || !inJoin):
				return enquote(alias), true, nil
			case (isTblCol || isCol && r.sc != nil) && inJoin:
				// The column of a joined table, selected without an alias,
				// as in ".payment.customer_id": another of the tables could
				// have a column of that name, and SQLite then takes the
				// name to be ambiguous. The ORDER BY names the table. So it
				// does for a subquery's column that's selected without its
				// table, in a join to the subquery: the SELECT names the
				// subquery for it.
			case !r.collides(ref.result) && r.sc == nil:
				return "", false, nil
			case !r.collides(ref.result):
				return enquote(alias), true, nil
			}
		}

		if isConstant(col) {
			switch clause {
			case clauseOrderBy, clauseWindow:
				return "", true, nil
			case clauseGroupBy:
				if slices.ContainsFunc(r.qm.Cols, aggregates) {
					return "", true, nil
				}
				return enquote(alias), true, nil
			case clauseHaving:
			}
		}

		if ast.HasFunc(col, func(fn *ast.FuncNode) bool { return fn.Class() == ast.FuncWindow }) {
			// A window can't order its input by another window expression.
			return "", false, nil
		}
		if in, isInput := r.inputOfResult(ref.result); isInput {
			if _, isBare := col.(*ast.ColSelectorNode); isBare && r.sc == nil && !r.shadows(in.name) {
				return enquote(in.name), true, nil
			}
			return p.inputRef(in), true, nil
		}
		if clause == clauseHaving && p.rc.Renderer.HavingAlias && r.havingByAlias(ref.result, isInner) {
			return enquote(alias), true, nil
		}
		if clause == clauseHaving && r.sc == nil && aggregates(col) && p.havingPrefersAlias() && !r.collides(ref.result) {
			return enquote(alias), true, nil
		}
		if name := selectorColName(col); name != "" && p.rc.Renderer.ResultColsFirst && r.resultTakes(name) &&
			(clause == clauseGroupBy || clause == clauseHaving) {
			// The table of the selector's column isn't known, and another
			// result column takes the column's name.
			return enquote(alias), true, nil
		}
		expr, err := p.colExpr(col)
		if err != nil || selectorColName(col) != "" {
			// A selector of a column that isn't known, as it's written.
			return expr, err == nil, err
		}
		return "(" + expr + ")", true, nil
	case refUnknown:
	}
	return "", false, nil
}

// havingPrefersAlias returns true if the database binds a name in a HAVING to a
// result column before a column that the query reads.
func (p *pipeline) havingPrefersAlias() bool {
	rndr := p.rc.Renderer
	return rndr.HavingAlias || rndr.HavingArgsPreferResult || rndr.ResultColsFirst || rndr.SelectAliasesFirst
}

// isConstant returns true if the result column col is a constant: its
// expression reads no column and calls no function, as in "1:g".
func isConstant(col ast.ResultColumn) bool {
	constant := true
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		switch n.(type) {
		case *ast.ColSelectorNode, *ast.TblColSelectorNode, *ast.TblSelectorNode, *ast.FuncNode:
			constant = false
			return
		}
		for _, child := range n.Children() {
			walk(child)
		}
	}
	walk(col)
	return constant
}

// selectCols qualifies input references that a SELECT alias would shadow.
func (p *pipeline) selectCols(qm *queryModel) (string, error) {
	if p.rc.Renderer.SelectAliasesFirst {
		r := p.resolver(qm)
		prev := p.rc.ArgRef
		p.rc.ArgRef = func(sel *ast.ColSelectorNode) (string, error) {
			if r.shadows(sel.ColName()) {
				if input, ok := r.inputColOf(sel); ok {
					return p.inputRef(input), nil
				}
			}
			return "", nil
		}
		defer func() { p.rc.ArgRef = prev }()
	}
	return p.rc.Renderer.SelectCols(p.rc, qm.Cols)
}

// inputRef renders a reference to col, a column that the query reads: a
// column of the subquery is qualified with the subquery's alias, and a
// table's column with its table.
func (p *pipeline) inputRef(col inputCol) string {
	tbl := col.tbl
	if tbl == "" {
		tbl = p.rc.SubqueryCols.Alias
	}
	return p.rc.FromName(tbl) + "." + p.rc.Dialect.Enquote(col.name)
}

// colExpr returns the rendered expression of the result column col, without
// its alias. The expression refers to the columns that the query reads, not
// to its result columns.
func (p *pipeline) colExpr(col ast.ResultColumn) (string, error) {
	if sc := p.rc.SubqueryCols; sc != nil {
		aliases, prefer := sc.Aliases, sc.PreferAliases
		sc.Aliases, sc.PreferAliases = nil, false
		defer func() { sc.Aliases, sc.PreferAliases = aliases, prefer }()
	}
	return render.ColExpr(p.rc, col)
}

// skipRepeatedOrderTerms records, in p.rc.OrderSkip, the terms of qm's
// order_by that sort on a column that an earlier term sorts on, as the
// second term does in each of
//
//	order_by(.actor_id, .actor.actor_id)
//	.actor_id:z | order_by(.z, .actor_id)
//
// See resolver.orderKey.
func (p *pipeline) skipRepeatedOrderTerms(qm *queryModel) {
	if qm.OrderBy == nil {
		return
	}
	if p.rc.OrderSkip == nil {
		p.rc.OrderSkip = map[*ast.OrderByTermNode]bool{}
	}

	r := p.resolver(qm)
	beforeProj := qm.orderBeforeProj()
	seen := map[orderKey]bool{}
	for _, term := range qm.OrderBy.Terms() {
		delete(p.rc.OrderSkip, term)
		key, ok := r.orderKey(term.Selector(), beforeProj)
		switch {
		case !ok:
		case seen[key]:
			p.rc.OrderSkip[term] = true
		default:
			seen[key] = true
		}
	}
}

// renderOrderBy renders qm's ORDER BY.
func (p *pipeline) renderOrderBy(qm *queryModel, isInner bool) (string, error) {
	sc := p.rc.SubqueryCols
	byPosition := p.rc.Renderer.DistinctOrderByPosition && qm.Distinct != nil && len(qm.Cols) > 0
	if sc != nil && qm.sortsOnInnerCols() {
		// The ordering moved out of the subquery: it sorts on the
		// subquery's columns.
		cols := qm.orderCols
		if byPosition {
			r := p.resolver(qm)
			cols = slices.Clone(cols)
			for i := range cols {
				cols[i].Position = r.distinctOrderPosition(inputCol{name: cols[i].Name}, isInner)
			}
		}
		return render.OrderByCols(p.rc, cols), nil
	}

	refs, err := p.clauseRefs(qm, isInner, clauseOrderBy)
	if err != nil {
		return "", err
	}
	p.rc.ColRefs = refs
	defer func() { p.rc.ColRefs = nil }()

	if byPosition {
		r := p.resolver(qm)
		p.rc.OrderByPositions = make(map[*ast.OrderByTermNode]int)
		for _, term := range qm.OrderBy.Terms() {
			if ref := r.orderRef(term.Selector(), qm.orderBeforeProj()); ref.kind == refInput {
				if pos := r.distinctOrderPosition(ref.input, isInner); pos > 0 {
					p.rc.OrderByPositions[term] = pos
				}
			}
		}
		defer func() { p.rc.OrderByPositions = nil }()
	}

	if sc != nil && qm.orderBeforeProj() && len(qm.Cols) > 0 {
		// The order_by precedes the projection: a name that the resolver
		// can't place is a column that the query reads.
		qualify, prefer := sc.Qualify, sc.PreferAliases
		sc.Qualify, sc.PreferAliases = qualifyResolved(qm, sc), false
		defer func() { sc.Qualify, sc.PreferAliases = qualify, prefer }()
	}
	return p.rc.Renderer.OrderBy(p.rc, qm.OrderBy)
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

	// The window applies before the projection: it sorts on the columns that
	// the query reads, and on the expressions of its result columns.
	sc := p.rc.SubqueryCols
	qualify, prefer := sc.Qualify, sc.PreferAliases
	sc.Qualify, sc.PreferAliases = qualifyResolved(qm, sc), false
	defer func() { sc.Qualify, sc.PreferAliases = qualify, prefer }()

	refs, err := p.clauseRefs(qm, false, clauseWindow)
	if err != nil {
		return ""
	}
	p.rc.ColRefs = refs
	defer func() { p.rc.ColRefs = nil }()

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
func (p *pipeline) renderGroupBy(qm *queryModel, isInner bool) (string, error) {
	refs, err := p.clauseRefs(qm, isInner, clauseGroupBy)
	if err != nil {
		return "", err
	}
	p.rc.ColRefs = refs
	defer func() { p.rc.ColRefs = nil }()

	if sc := p.rc.SubqueryCols; sc != nil && qm.groupBeforeProj {
		prefer := sc.PreferAliases
		sc.PreferAliases = false
		defer func() { sc.PreferAliases = prefer }()
	}
	return p.rc.Renderer.GroupBy(p.rc, qm.GroupBy)
}

// renderHaving renders qm's HAVING. Its names are resolved as those of the
// GROUP BY are: see renderGroupBy.
//
// A name in a function's arguments, or in a result column's expression, is a
// column that the query reads. See render.Renderer.ResultColsFirst for the
// databases that would read it as a result column.
func (p *pipeline) renderHaving(qm *queryModel, isInner bool) (string, error) {
	if p.rc.Renderer.ResultColsFirst || p.rc.Renderer.HavingArgsPreferResult {
		r := p.resolver(qm)
		p.rc.ArgRef = func(sel *ast.ColSelectorNode) (string, error) {
			input, taken, err := r.takenInput(sel)
			if err != nil || !taken {
				return "", err
			}
			return p.inputRef(input), nil
		}
		defer func() { p.rc.ArgRef = nil }()
	}

	refs, err := p.clauseRefs(qm, isInner, clauseHaving)
	if err != nil {
		return "", err
	}
	p.rc.ColRefs = refs
	defer func() { p.rc.ColRefs = nil }()

	if sc := p.rc.SubqueryCols; sc != nil && qm.havingBeforeProj {
		prefer := sc.PreferAliases
		sc.PreferAliases = false
		defer func() { sc.PreferAliases = prefer }()
	}
	return p.rc.Renderer.Having(p.rc, qm.Having)
}

// subqueryScope returns a description of the columns of qm.Inner, the
// subquery that qm reads from, against which qm resolves its selectors.
func subqueryScope(qm *queryModel) *render.SubqueryCols {
	alias := subqueryAliasFor(qm)
	sc := qm.Inner.subqueryCols()
	sc.Alias = alias
	sc.LeftTable = qm.Inner.sourceAlias()
	if qm.Inner.joinsLeftTableName() {
		// The subquery joins a table of its left table's name, as in
		// ".actor | join(.actor, .actor_id)": there, a selector of that name
		// refers to the joined table (see below), so no selector names the
		// left table. That holds for a subquery that selects every column
		// of such a join too.
		sc.LeftTable = ""
	}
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
			delete(sc.Tables, tbl.Table())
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
		used[strings.ToLower(tbl.Table())] = true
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
	if sc.SelectsJoin && sc.LeftTable != "" {
		left := qm.Inner.sourceTable()
		handle, table := left.Handle(), left.Table()
		checked := map[string]error{}
		sc.CheckLeftColumn = func(col string) error {
			if err, ok := checked[col]; ok {
				return err
			}
			var err error
			if rt := p.reads[left]; rt == nil {
				err = p.checkTableColumn(ctx, handle, table, col)
			} else if rt.col(col) == nil {
				err = errz.Errorf("column {%s} not found in {%s.%s}", col, handle, table)
			}
			checked[col] = err
			return err
		}
	}

	innerSQL, err := p.renderModel(ctx, qm.Inner, true)
	if err != nil {
		return "", nil, err
	}

	// The kinds recorded while rendering the subquery's columns are carried
	// over by subqueryInfo.applyKinds.
	inner := &subqueryInfo{kinds: p.rc.ResultColumnKinds, names: qm.Inner.resultNames()}
	p.rc.ResultColumnKinds = nil

	// The inner SELECT's fragments have been consumed. The outer SELECT attaches its
	// own after rendering the FROM clause, including any joins.
	p.rc.Fragments = nil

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

	if p.reads[leftTbl] != nil {
		if err = p.stageTables(ctx, qm); err != nil {
			return "", nil, err
		}
	} else {
		var grip driver.Grip
		if grip, err = p.openHandle(ctx, leftTbl.Handle()); err != nil {
			return "", nil, err
		}
		for _, join := range qm.Joins {
			if err = p.nameTables(grip, join.Table()); err != nil {
				return "", nil, err
			}
		}
	}

	from, err := p.rc.Renderer.Join(p.rc, leftTbl, qm.Joins)
	return from, inner, err
}

// checkTableColumn binds a qualified column against the columns exposed by
// SELECT * from its original table. The join subquery exposes columns from
// both tables under the same alias.
func (p *pipeline) checkTableColumn(ctx context.Context, handle, tbl, col string) error {
	src, err := p.qc.Collection.Get(handle)
	if err != nil {
		return err
	}
	grip, err := p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src))
	if err != nil {
		return err
	}
	// A group key check may have reserved the only connection. The
	// qualified column must be checked against the same temporary tables.
	var db sqlz.Queryer
	if p.session != nil && p.session.conn != nil {
		db = p.session.conn
	} else if db, err = grip.DB(ctx); err != nil {
		return err
	}
	enquote := grip.SQLDriver().Dialect().Enquote
	from := grip.QualifyTable(tbl).Render(enquote)
	query := "SELECT sq_left." + enquote(col) + " FROM (SELECT * FROM " + from + ") sq_left WHERE 1 = 0"
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return errz.Err(err)
	}
	return errz.Err(rows.Close())
}
