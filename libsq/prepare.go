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
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

// subqueryAlias is the alias of a subquery that has no table, such as one
// that selects only literals. A subquery that has a table is aliased with
// that table's alias or name. See queryModel.Inner.
const subqueryAlias = "sq_subquery"

// outerQuery keeps the original source of the left table for validation.
// Preparing a cross-source join renames that table in the query model.
type outerQuery struct {
	model      *queryModel
	scope      *render.SubqueryCols
	leftHandle string
	leftTable  tablefq.T
}

// prepare opens the target and renders the query from the innermost
// SELECT out. A group key that needs the database to resolve it waits
// for the connection that will execute the query.
func (p *pipeline) prepare(ctx context.Context, qm *queryModel) error {
	root := qm
	var outer []outerQuery
	for qm.Inner != nil {
		q := outerQuery{model: qm, scope: subqueryScope(qm)}
		if q.scope.SelectsJoin && q.scope.LeftTable != "" {
			left := qm.Inner.sourceTable()
			q.leftHandle, q.leftTable = left.Handle(), left.Table()
		}
		outer = append(outer, q)
		qm = qm.Inner
	}

	var from string
	var openErr error
	switch {
	case qm.Table == nil:
		openErr = p.prepareNoTable(ctx, qm)
	case len(qm.Joins) > 0:
		jc := &joinClause{leftTbl: qm.Table, joins: qm.Joins}
		from, p.targetGrip, openErr = p.prepareFromJoin(ctx, jc)
	default:
		from, p.targetGrip, openErr = p.prepareFromTable(ctx, qm.Table)
	}
	if openErr != nil {
		return openErr
	}

	renderSQL := func(db sqlz.DB) (string, error) {
		query, err := p.renderModel(ctx, db, qm, from, nil, len(outer) > 0)
		if err != nil {
			return "", err
		}
		for i := len(outer) - 1; i >= 0; i-- {
			q := outer[i]
			from, inner, err := p.renderFromSubquery(ctx, db, q, query)
			if err != nil {
				return "", err
			}
			query, err = p.renderModel(ctx, db, q.model, from, inner, i > 0)
			if err != nil {
				return "", err
			}
		}
		return query, nil
	}

	// Validate the whole query before setup can change the database. Keep
	// ambiguous keys by name until the query connection can bind them.
	// The second render starts with the original context and scopes.
	if p.rc.Renderer.GroupInput != nil && root.needsGroupInput() {
		initial := *p.rc
		p.renderOnConn = func(db sqlz.DB) (string, error) {
			p.rc = &initial
			return renderSQL(db)
		}
	}
	var err error
	p.targetSQL, err = renderSQL(nil)
	return err
}

// needsGroupInput reports whether any SELECT has a group key that could
// name either an input column or a projected alias.
func (qm *queryModel) needsGroupInput() bool {
	for ; qm != nil; qm = qm.Inner {
		if qm.GroupBy == nil {
			continue
		}
		r := qm.resolver()
		r.expandGroupAliases = true
		if len(r.ambiguousGroupKeys()) > 0 {
			return true
		}
	}
	return false
}

// renderModel renders one SELECT. If isInner is true, another SELECT
// reads it as a subquery.
func (p *pipeline) renderModel(ctx context.Context, db sqlz.DB, qm *queryModel, from string,
	inner *subqueryInfo, isInner bool,
) (string, error) {
	var err error
	frags := &render.Fragments{From: from}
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
		if p.rc.RowNumRefs, err = p.clauseRefs(p.resolver(qm), isInner, clauseWindow); err != nil {
			return "", err
		}
	}

	if isInner {
		// The query that reads from this subquery refers to its columns by
		// name, so the names must be distinct.
		p.rc.ColAliases = qm.renamedResultCols()
	}
	frags.Columns, err = rndr.SelectCols(p.rc, qm.Cols)
	p.rc.ColAliases, p.rc.RowNumRefs = nil, nil
	if err != nil {
		return "", err
	}
	frags.Columns = p.renderHiddenOrderCols(qm, frags.Columns)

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

	var groups *resolver
	if qm.GroupBy != nil || qm.Having != nil {
		if groups, err = p.groupResolver(ctx, db, qm); err != nil {
			return "", err
		}
	}
	if qm.GroupBy != nil {
		if frags.GroupBy, err = p.renderGroupBy(groups, isInner); err != nil {
			return "", err
		}
	}

	if qm.Having != nil {
		if frags.Having, err = p.renderHaving(groups, isInner); err != nil {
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

	// Collect setup and cleanup only on the initial render.
	if db == nil {
		p.qc.PreExecStmts = append(p.qc.PreExecStmts, frags.PreExecStmts...)
		p.qc.PostExecStmts = append(p.qc.PostExecStmts, frags.PostExecStmts...)
	}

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
		if strings.Contains(clauses, strings.ToLower(enquote(sc.Alias)+"."+enquote(name))) {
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
func (p *pipeline) clauseRefs(r *resolver, isInner bool, clause clauseKind) (map[string]string, error) {
	qm := r.qm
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
// A HAVING on MySQL or MariaDB names an expression's alias instead: see
// render.Renderer.HavingAlias.
//
// A result column that's a constant, such as "1:g", is never rendered as its
// expression in ORDER BY or GROUP BY, where an integer is a result column's
// position. Sorting on a constant doesn't order the rows, so the ORDER BY
// leaves the term out. Nor does grouping by a constant split the rows into
// groups, so the GROUP BY of a projection that aggregates leaves the term
// out too: its alias could be bound to a column that the query reads, which
// GROUP BY binds a name to first. If all keys are omitted, renderModel adds a
// HAVING condition to keep the group only when there are input rows. A
// projection without an aggregate keeps the constant by its alias unless
// the database can't group by an alias.
func (p *pipeline) renderRef(r *resolver, isInner bool, clause clauseKind, name string, ref colRef,
) (rendered string, ok bool, err error) {
	enquote := p.rc.Dialect.Enquote
	switch ref.kind {
	case refInput:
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
				if r.expandGroupAliases || slices.ContainsFunc(r.qm.Cols, aggregates) {
					return "", true, nil
				}
				return enquote(alias), true, nil
			case clauseHaving:
			}
		}

		if ast.HasFunc(col, func(fn *ast.FuncNode) bool { return fn.FuncName() == ast.FuncNameRowNum }) {
			// The rows can't be numbered in the order of their numbers.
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

// inputRef renders a reference to col, a column that the query reads: a
// column of the subquery is qualified with the subquery's alias, and a
// table's column with its table.
func (p *pipeline) inputRef(col inputCol) string {
	tbl := col.tbl
	if tbl == "" {
		tbl = p.rc.SubqueryCols.Alias
	}
	return p.rc.Dialect.Enquote(tbl) + "." + p.rc.Dialect.Enquote(col.name)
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

	refs, err := p.clauseRefs(p.resolver(qm), isInner, clauseOrderBy)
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

	refs, err := p.clauseRefs(p.resolver(qm), false, clauseWindow)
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

// ambiguousGroupKeys returns the aliases that could hide input columns.
// A direct table's columns take precedence in either clause order. For a
// subquery, a group_by after the projection names the result column first.
func (r *resolver) ambiguousGroupKeys() []string {
	qm := r.qm
	if qm.GroupBy == nil || r.inputsKnown() || (qm.Table == nil && !qm.groupBeforeProj) {
		return nil
	}
	var names []string
	for _, sel := range bareSelectors(qm.GroupBy) {
		if r.groupRef(sel, qm.groupBeforeProj, false).kind == refResult && !slices.Contains(names, sel.ColName()) {
			names = append(names, sel.ColName())
		}
	}
	return names
}

// groupResolver checks whether each ambiguous key binds to an input
// before expanding a projected alias.
func (p *pipeline) groupResolver(ctx context.Context, db sqlz.DB, qm *queryModel) (*resolver, error) {
	r := p.resolver(qm)
	bind := p.rc.Renderer.GroupInput
	r.expandGroupAliases = bind != nil
	if bind == nil || p.rc.Fragments.From == "" {
		return r, nil
	}

	r.groupInputs = make(map[string]bool)
	for _, name := range r.ambiguousGroupKeys() {
		if db == nil {
			// Preserve the bare name for validation and for SQL previews
			// where the table has yet to be created.
			r.groupInputs[name] = true
			continue
		}
		input, err := bind(ctx, db, p.rc.Fragments.From, name)
		if err != nil {
			return nil, err
		}
		r.groupInputs[name] = input
	}
	return r, nil
}

// renderGroupBy renders the GROUP BY. A group_by that precedes the
// projection groups the columns that the projection reads, and names a
// result column only if no column that it reads has that name.
func (p *pipeline) renderGroupBy(r *resolver, isInner bool) (string, error) {
	qm := r.qm
	refs, err := p.clauseRefs(r, isInner, clauseGroupBy)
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

// renderHaving renders the HAVING. Its names are resolved as those of the
// GROUP BY are: see renderGroupBy.
func (p *pipeline) renderHaving(r *resolver, isInner bool) (string, error) {
	qm := r.qm
	refs, err := p.clauseRefs(r, isInner, clauseHaving)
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

// renderFromSubquery builds the FROM clause for qm from its inner SELECT.
// On return, p.rc.SubqueryCols describes the subquery's columns.
func (p *pipeline) renderFromSubquery(ctx context.Context, db sqlz.DB, q outerQuery, innerSQL string,
) (string, *subqueryInfo, error) {
	qm, sc := q.model, q.scope
	if p.renderOnConn != nil && db == nil {
		// Keep validation's aliases and ordering local to this pass.
		// Setup may create the left table, so defer its column checks.
		scope := *sc
		sc = &scope
	} else if sc.SelectsJoin && sc.LeftTable != "" {
		checked := map[string]error{}
		sc.CheckLeftColumn = func(col string) error {
			if err, ok := checked[col]; ok {
				return err
			}
			err := p.checkTableColumn(ctx, db, q.leftHandle, q.leftTable, col)
			checked[col] = err
			return err
		}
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

	from, err := p.rc.Renderer.Join(p.rc, leftTbl, qm.Joins)
	return from, inner, err
}

// checkTableColumn binds a qualified column against the columns exposed by
// SELECT * from its original table. The join subquery exposes columns from
// both tables under the same alias.
func (p *pipeline) checkTableColumn(ctx context.Context, db sqlz.DB, handle string, tbl tablefq.T, col string) error {
	src, err := p.qc.Collection.Get(handle)
	if err != nil {
		return err
	}
	grip, err := p.qc.Grips.Open(ctx, src, p.qc.openModeFor(src.Handle))
	if err != nil {
		return err
	}
	if db == nil || grip != p.targetGrip {
		if db, err = grip.DB(ctx); err != nil {
			return err
		}
	}
	enquote := grip.SQLDriver().Dialect().Enquote
	query := "SELECT sq_left." + enquote(col) + " FROM (SELECT * FROM " + tbl.Render(enquote) + ") sq_left WHERE 1 = 0"
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return errz.Err(err)
	}
	return errz.Err(rows.Close())
}
