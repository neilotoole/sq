package libsq

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
)

// This file finds the table columns that the column selectors of a query on a
// driver.TableReadPlanner source name: see tableread.go. It relies on resolver
// and render.SubqueryCols to decide which clause sees which names, and checks
// the names that they arrive at against the tables' columns.

// resolveReads finds the columns that a staged query needs of each table of
// p.reads, and the operands of comparisons with those columns. It returns an
// error if a selector names nothing. SQLite would read the name, which sq
// double-quotes, as a string literal.
func (p *pipeline) resolveReads() error {
	p.operands = map[ast.Node]scratchOperand{}
	needsAll := true
	for m := p.root; m != nil; m = m.Inner {
		for _, arg := range ast.FindNodes[*ast.ArgNode](m.AST) {
			if _, err := render.ArgValue(p.qc.Args, arg); err != nil {
				return err
			}
		}
		// A SELECT that selects every column needs them all if the query that
		// reads from it does, or if it drops duplicates.
		needsAll = len(m.Cols) == 0 && (needsAll || m.Distinct != nil)
		if needsAll {
			for _, tbl := range m.levelTables() {
				if rt := p.reads[tbl]; rt != nil {
					rt.usesAll = true
				}
			}
		}
		for _, c := range p.clauses(m) {
			if err := p.resolveClause(m, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolveClause implements resolveReads for c, a clause of m.
func (p *pipeline) resolveClause(m *queryModel, c clause) error {
	isFilter := c.isWhere && slices.ContainsFunc(m.levelTables(), func(tbl *ast.TblSelectorNode) bool {
		_, ok := p.tableFilter(m, tbl, c.node)
		return ok
	})
	for _, sel := range columnSelectors(c.node) {
		match := c.resolve(sel)
		if match.isNone() {
			return p.notFound(m, sel)
		}
		for _, rc := range match.cols {
			if !isFilter {
				rc.table.used[rc.col.Name] = true
			}
		}
	}

	for _, cmp := range comparisonsIn(c.node) {
		val, ok := p.literalValue(cmp.operand)
		if !ok {
			continue
		}
		match := c.resolve(cmp.sel)
		if len(match.cols) != 1 || match.other || match.cols[0].col.Operand == nil {
			continue
		}
		col := match.cols[0].col
		if operand := col.Operand(val); operand != nil {
			p.operands[cmp.operand] = scratchOperand{val: operand, kind: col.Kind}
		}
	}
	return nil
}

// notFound returns the error for sel, a selector in m that names nothing.
func (p *pipeline) notFound(m *queryModel, sel ast.Node) error {
	name := selectorColName(sel)
	if sel, ok := sel.(*ast.TblColSelectorNode); ok {
		name = sel.TblName() + "." + name
	}
	var tbls []string
	for ; m != nil; m = m.Inner {
		for _, tbl := range m.levelTables() {
			tbls = append(tbls, tbl.Handle()+"."+tbl.Table())
		}
	}
	return errz.Errorf("column {%s} not found in {%s}", name, strings.Join(lo.Uniq(tbls), ", "))
}

// clause is a part of a query with column selectors: a result column, a join's
// condition, a term of the where clause's top-level AND, a term of the
// order_by, or a group_by or having.
type clause struct {
	node ast.Node

	// resolve returns what a column selector in node names.
	resolve func(sel ast.Node) colMatch

	isWhere bool
	isOrder bool
}

// clauses returns the clauses of m, without those of its subquery.
func (p *pipeline) clauses(m *queryModel) []clause {
	var clauses []clause
	add := func(node ast.Node, resolve func(ast.Node) colMatch) {
		clauses = append(clauses, clause{node: node, resolve: resolve})
	}
	input := func(sel ast.Node) colMatch { return p.inputMatch(m, sel) }
	for _, col := range m.Cols {
		add(col, input)
	}
	for _, join := range m.Joins {
		if join.Predicate() != nil {
			add(join.Predicate(), func(sel ast.Node) colMatch { return p.joinMatch(m, sel) })
		}
	}
	if m.Where != nil {
		for _, term := range splitOperator(m.Where.Expr(), "&&") {
			clauses = append(clauses, clause{node: term, isWhere: true, resolve: func(sel ast.Node) colMatch {
				return p.inputOrResultMatch(m, sel)
			}})
		}
	}

	r := m.resolver()
	grouped := func(beforeProj, having bool) func(ast.Node) colMatch {
		return func(sel ast.Node) colMatch {
			bare, ok := sel.(*ast.ColSelectorNode)
			if !ok || inFunc(sel) {
				// Rendering leaves a function's argument for SQLite to bind.
				return p.inputOrResultMatch(m, sel)
			}
			return p.refMatch(m, r.groupRef(bare, beforeProj, having), sel)
		}
	}
	if m.GroupBy != nil {
		add(m.GroupBy, grouped(m.groupBeforeProj, false))
	}
	if m.Having != nil {
		add(m.Having, grouped(m.havingBeforeProj, true))
	}

	if m.OrderBy == nil || m.orderFromInner {
		return clauses
	}
	for _, term := range m.OrderBy.Terms() {
		clauses = append(clauses, clause{node: term.Selector(), isOrder: true, resolve: func(sel ast.Node) colMatch {
			return p.orderMatch(m, sel)
		}})
	}
	return clauses
}

// colMatch is what a column selector can name.
type colMatch struct {
	// cols holds the columns of the tables of pipeline.reads that it can name.
	cols []readCol

	// other is true if it can name something else: a column of another source's
	// table, or a result column that's an expression.
	other bool

	// fails is true if rendering the selector returns an error, which says more
	// than that nothing has the name.
	fails bool

	// isAggregate is true if it names a result column that's the min or max of
	// cols.
	isAggregate bool
}

// readCol is a column of a readTable.
type readCol struct {
	table *readTable
	col   *driver.TableReadCol
}

// isNone returns true if the selector names nothing.
func (cm *colMatch) isNone() bool { return len(cm.cols) == 0 && !cm.other && !cm.fails }

// only returns the column of a readTable that the selector names, or false if
// it can name anything else.
func (cm *colMatch) only() (readCol, bool) {
	if len(cm.cols) != 1 || cm.other || cm.isAggregate {
		return readCol{}, false
	}
	return cm.cols[0], true
}

// addCol adds the column name of tbl, if it has one.
func (cm *colMatch) addCol(p *pipeline, tbl *ast.TblSelectorNode, name string) {
	if rt := p.reads[tbl]; rt != nil {
		if col := rt.col(name); col != nil {
			cm.cols = append(cm.cols, readCol{table: rt, col: col})
		}
		return
	}
	cm.other = cm.other ||
		slices.ContainsFunc(p.otherCols[tbl], func(s string) bool { return strings.EqualFold(s, name) })
}

// inputMatch returns what sel names among the columns that m reads.
func (p *pipeline) inputMatch(m *queryModel, sel ast.Node) colMatch {
	var match colMatch
	tblSel, isQualified := sel.(*ast.TblColSelectorNode)
	if m.Inner != nil {
		sc := subqueryScope(m)
		name, isSubqueryCol, err := sc.ColName(sel)
		if err != nil {
			return colMatch{fails: true}
		}
		if isSubqueryCol {
			match = p.subqueryMatch(m.Inner, sel, name)
			if isQualified || sc.Cols != nil {
				return match
			}
		}
	}
	for _, tbl := range m.levelTables() {
		if !isQualified || p.namesTable(tblSel.TblName(), tbl) {
			match.addCol(p, tbl, selectorColName(sel))
		}
	}
	return match
}

// joinMatch returns what sel, in the condition of a join in m, names. Without a
// table, it names a column of each side.
func (p *pipeline) joinMatch(m *queryModel, sel ast.Node) colMatch {
	match := p.inputMatch(m, sel)
	if bare, ok := sel.(*ast.ColSelectorNode); ok && m.Inner != nil {
		for _, tbl := range m.levelTables() {
			match.addCol(p, tbl, bare.ColName())
		}
	}
	return match
}

// namesTable returns true if a selector can name tbl as name. SQLite ignores the
// case of a name, but a driver.TableReadPlanner's names have to match exactly.
func (p *pipeline) namesTable(name string, tbl *ast.TblSelectorNode) bool {
	tblName := tbl.TblAliasOrName()
	return name == tblName || (p.reads[tbl] == nil && strings.EqualFold(name, tblName))
}

// subqueryMatch returns what the column name of the subquery m is. The
// selector sel, in the query that reads from m, names that column.
func (p *pipeline) subqueryMatch(m *queryModel, sel ast.Node, name string) colMatch {
	if len(m.Cols) > 0 {
		if i := slices.Index(m.resultNames(), name); i >= 0 {
			return p.resultMatch(m, i)
		}
		return colMatch{other: true}
	}
	if match := p.inputMatch(m, sel); !match.isNone() {
		return match
	}

	// The selector can name a table by the name that its alias replaces.
	var match colMatch
	for _, tbl := range m.levelTables() {
		match.addCol(p, tbl, name)
	}
	return match
}

// resultMatch returns what result column i of m is.
func (p *pipeline) resultMatch(m *queryModel, i int) colMatch {
	sel, isAggregate := valueSelector(m.Cols[i])
	if sel == nil {
		return colMatch{other: true}
	}
	match := p.inputMatch(m, sel)
	match.isAggregate = match.isAggregate || isAggregate
	return match
}

// inputOrResultMatch returns what sel, in a clause that can name m's result
// columns too, names. SQLite ignores case, and gives precedence to a column that
// m reads, and then to the first result column. So a result column whose name
// differs only by case from that of a column that m reads, or of another result
// column, isn't a match: a filter on it would mean one thing to SQLite and
// another to the source.
func (p *pipeline) inputOrResultMatch(m *queryModel, sel ast.Node) colMatch {
	match := p.inputMatch(m, sel)
	if _, isBare := sel.(*ast.ColSelectorNode); !isBare || !match.isNone() {
		return match
	}
	name, r := selectorColName(sel), m.resolver()
	if i := r.resultNamed(name); i >= 0 && !r.collides(i) && !p.readsFold(m, name) {
		return p.resultMatch(m, i)
	}
	return match
}

// readsFold returns true if a table that m or its subquery reads has a column
// with that name in any case.
func (p *pipeline) readsFold(m *queryModel, name string) bool {
	for _, tbl := range m.levelTables() {
		if rt := p.reads[tbl]; rt != nil && rt.hasFold(name) {
			return true
		}
	}
	return m.Inner != nil && p.readsFold(m.Inner, name)
}

// refMatch returns what sel, a selector that resolver resolved to ref in a
// clause of m, names.
func (p *pipeline) refMatch(m *queryModel, ref colRef, sel ast.Node) colMatch {
	switch ref.kind {
	case refInput:
		if ref.input.tbl == "" {
			return p.subqueryMatch(m.Inner, sel, ref.input.name)
		}
		var match colMatch
		for _, tbl := range m.levelTables() {
			if tbl.TblAliasOrName() == ref.input.tbl {
				match.addCol(p, tbl, ref.input.name)
			}
		}
		return match
	case refResult:
		return p.resultMatch(m, ref.result)
	case refUnknown, refName:
	}
	return p.inputOrResultMatch(m, sel)
}

// orderMatch returns what sel, the selector of a term of m's order_by, names.
// A result column's name isn't its table's column, in
//
//	.x:c, .c:original | order_by(.c)
//
// which sorts on x: see resolver.orderRef.
func (p *pipeline) orderMatch(m *queryModel, sel ast.Node) colMatch {
	beforeProj := m.orderBeforeProj()
	if m.orderOutOfInner {
		// The order_by names the columns that the subquery's projection reads:
		// see queryModel.resolveMovedOrder.
		m, beforeProj = m.Inner.projection(), true
	}
	if len(m.Cols) == 0 {
		return p.inputMatch(m, sel)
	}
	return p.refMatch(m, m.resolver().orderRef(sel, beforeProj), sel)
}

// inFunc returns true if node is in a function's arguments.
func inFunc(node ast.Node) bool {
	for node = node.Parent(); node != nil; node = node.Parent() {
		switch node.(type) {
		case *ast.FuncNode:
			return true
		case *ast.SegmentNode:
			return false
		}
	}
	return false
}

// columnSelectors returns the column selectors in node.
func columnSelectors(node ast.Node) []ast.Node {
	return lo.Filter(ast.FindNodes[ast.Node](node), func(n ast.Node, _ int) bool { return selectorColName(n) != "" })
}

// splitOperator returns the operands of a chain of the binary operator op,
// which may be parenthesized, or node itself if it isn't one.
func splitOperator(node ast.Node, op string) []ast.Node {
	expr, ok := node.(*ast.ExprNode)
	if !ok {
		return []ast.Node{node}
	}
	children := expr.Children()
	if len(children) == 1 {
		if inner := splitOperator(children[0], op); len(inner) > 1 {
			return inner
		}
		return []ast.Node{node}
	}
	if len(children) == 3 && children[1].Text() == op {
		if _, isOp := children[1].(*ast.OperatorNode); isOp {
			return append(splitOperator(children[0], op), splitOperator(children[2], op)...)
		}
	}
	return []ast.Node{node}
}

// comparison is a comparison of a column with something else.
type comparison struct {
	// sel is the column selector.
	sel     ast.Node
	operand ast.Node

	// op is the SLQ operator, with sel on its left.
	op string

	// isAggregate is true if it's the column's min or max that's compared.
	isAggregate bool
}

// flippedOps maps each comparison operator to the one that means the same with
// its operands swapped.
var flippedOps = map[string]string{"==": "==", "!=": "!=", "<": ">", "<=": ">=", ">": "<", ">=": "<="}

// comparisonOf returns node as a comparison, or false if it isn't one.
func comparisonOf(node ast.Node) (cmp comparison, ok bool) {
	expr, ok := unwrapNode(node).(*ast.ExprNode)
	if !ok || len(expr.Children()) != 3 {
		return cmp, false
	}
	opNode, ok := expr.Children()[1].(*ast.OperatorNode)
	if !ok || flippedOps[opNode.Text()] == "" {
		return cmp, false
	}
	left, right := expr.Children()[0], expr.Children()[2]
	cmp.op = opNode.Text()
	if cmp.sel, cmp.isAggregate = valueSelector(left); cmp.sel == nil {
		left, right, cmp.op = right, left, flippedOps[cmp.op]
		cmp.sel, cmp.isAggregate = valueSelector(left)
	}
	cmp.operand = unwrapNode(right)
	return cmp, cmp.sel != nil
}

// comparisonsIn returns the comparisons in node.
func comparisonsIn(node ast.Node) []comparison {
	return lo.FilterMap(ast.FindNodes[*ast.ExprNode](node), func(expr *ast.ExprNode, _ int) (comparison, bool) {
		return comparisonOf(expr)
	})
}

// valueSelector returns the column selector whose values node has: node, or the
// argument of min or max, for which isAggregate is true. It returns nil for any
// other node.
func valueSelector(node ast.Node) (sel ast.Node, isAggregate bool) {
	node = unwrapNode(node)
	if fn, ok := node.(*ast.FuncNode); ok && isMinMax(fn) && len(fn.Children()) == 1 {
		node, isAggregate = unwrapNode(fn.Children()[0]), true
	}
	if selectorColName(node) == "" {
		return nil, false
	}
	return node, isAggregate
}

func isMinMax(fn *ast.FuncNode) bool {
	name := strings.ToLower(fn.FuncName())
	return name == "min" || name == "max"
}

// unwrapNode returns the only descendant of an expression that has just one
// child, such as a parenthesized literal, or else node.
func unwrapNode(node ast.Node) ast.Node {
	for {
		switch node.(type) {
		case *ast.ExprNode, *ast.ExprElementNode:
		default:
			return node
		}
		if len(node.Children()) != 1 {
			return node
		}
		node = node.Children()[0]
	}
}

// literalValue returns the value of a literal, or of a query variable, as a
// value of driver.TableReadFilter.Vals. It returns false for NULL.
func (p *pipeline) literalValue(node ast.Node) (any, bool) {
	switch node := node.(type) {
	case *ast.ArgNode:
		val, ok := p.qc.Args[node.Key()]
		return val, ok && val != nil
	case *ast.LiteralNode:
		text := node.Text()
		switch node.LiteralType() {
		case ast.LiteralNaturalNumber, ast.LiteralAnyNumber:
			return json.Number(text), true
		case ast.LiteralBool:
			return text == "true", true
		case ast.LiteralString:
			val, err := stringz.DecodeStringLiteralBody(strings.TrimSuffix(strings.TrimPrefix(text, `"`), `"`))
			return val, err == nil
		case ast.LiteralNull:
		}
	}
	return nil, false
}

// orderedSelectors returns the column selectors in c whose values' order
// matters: a term of an order_by, an operand of a comparison such as <, or the
// argument of min or max.
func orderedSelectors(c clause) []ast.Node {
	if c.isOrder {
		return []ast.Node{c.node}
	}
	var sels []ast.Node
	add := func(node ast.Node) {
		if sel, _ := valueSelector(node); sel != nil {
			sels = append(sels, sel)
		}
	}
	for _, cmp := range comparisonsIn(c.node) {
		if cmp.op != "==" && cmp.op != "!=" {
			add(cmp.sel)
			add(cmp.operand)
		}
	}
	for _, fn := range ast.FindNodes[*ast.FuncNode](c.node) {
		if isMinMax(fn) {
			add(fn)
		}
	}
	return sels
}
