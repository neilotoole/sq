package libsq

import (
	"reflect"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// inputCol is a column that a query reads: a column of the subquery that it
// reads from, or a column of a table that it reads or joins.
type inputCol struct {
	// tbl is the name or alias of the column's table. It's empty for a
	// column of the subquery.
	tbl string

	// name is the column's name, in its table or in the subquery.
	name string
}

// refKind is the kind of thing that a column selector names: see colRef.
type refKind int

const (
	// refUnknown is a name that the resolver can't place. It renders as any
	// other selector does: see render.Context.ColRefs.
	refUnknown refKind = iota

	// refInput is a column that the query reads.
	refInput

	// refResult is one of the query's result columns.
	refResult

	// refName is a name that could be a column that the query reads, or a
	// result column. It renders as the name alone, which the database
	// binds.
	refName
)

// colRef is what a column selector of a query's order_by, group_by or having
// names: see resolver.
type colRef struct {
	// input is the column that the query reads, if kind is refInput.
	input inputCol

	// result is the index of the result column, if kind is refResult.
	result int

	kind refKind

	// rowNumAlias marks an inferred input column that could instead be
	// a rownum() alias on MySQL and MariaDB.
	rowNumAlias bool
}

// resolver decides what the column selectors of a query's order_by, group_by
// and having name: a column that the query reads, or one of its result
// columns.
//
// SLQ applies its segments in pipeline order. So a name in a clause that's
// written before the query's projection is a column that the projection
// reads, and a name in a clause that's written after it is a result column.
// SQL binds the names of a SELECT's clauses by rules of its own, which differ
// by clause and by database: ORDER BY binds a name to a result column before
// an input column, GROUP BY and HAVING mostly the other way around, and a
// window doesn't see the result columns. The resolver decides, once and for
// every clause, what a name refers to, and the clause then renders a
// reference that SQL can only bind that way: see pipeline.clauseRefs. The
// same decision tells a query that reads from this one which result column
// holds an ordering: see queryModel.orderResultCols.
//
// The resolver doesn't look up a table's columns, so a name isn't always
// known to be a column. See inputColOf and queryModel.resolveRowNumGroupOrder.
type resolver struct {
	qm *queryModel

	// sc describes the subquery that qm reads from. It's nil if qm reads
	// from tables.
	sc *render.SubqueryCols

	// names holds the names of qm's result columns, by position: see
	// queryModel.resultNames.
	names []string
}

// resolver returns a resolver for qm.
func (qm *queryModel) resolver() *resolver {
	var sc *render.SubqueryCols
	if qm.Inner != nil {
		sc = subqueryScope(qm)
	}
	return newResolver(qm, sc)
}

// newResolver returns a resolver for qm, which reads from the subquery that
// sc describes, or from tables if sc is nil.
func newResolver(qm *queryModel, sc *render.SubqueryCols) *resolver {
	return &resolver{qm: qm, sc: sc, names: qm.resultNames()}
}

// inputColOf returns the column that the column selector sel names, among the
// columns that the query reads, or false if that isn't known.
//
// A selector that names its table, such as ".film_actor.film_id", is that
// table's column, or the subquery's column that holds it. A selector without
// its table is known to be a column if:
//
//   - The query reads from a subquery whose columns are known, and it's one of
//     them.
//   - The query joins tables, and its projection or group_by names the
//     column's table, and no other, as in ".film_actor.film_id": any of the
//     tables could have a column of that name.
//   - The query reads from a single table, or from a subquery that selects all
//     the columns of one, and the projection reads a column of that name, or
//     no result column has the name: then it can't be anything else.
func (r *resolver) inputColOf(sel ast.Node) (inputCol, bool) {
	switch sel := sel.(type) {
	case *ast.TblColSelectorNode:
		return r.tableCol(sel, sel.TblName(), sel.ColName())
	case *ast.ColSelectorNode:
		return r.bareCol(sel)
	default:
		return inputCol{}, false
	}
}

// tableCol returns the column name of the table that selectors name as tbl,
// which the selector sel names.
func (r *resolver) tableCol(sel ast.Node, tbl, name string) (inputCol, bool) {
	if r.sc != nil && r.sc.Tables[tbl] {
		// A table inside the subquery: the subquery's column that holds it.
		sub, err := r.sc.Resolve(sel, tbl, name)
		return inputCol{name: sub}, err == nil
	}
	return inputCol{tbl: tbl, name: name}, r.qm.readsTable(tbl)
}

// bareCol implements inputColOf for a selector without its table.
func (r *resolver) bareCol(sel *ast.ColSelectorNode) (inputCol, bool) {
	qm, name := r.qm, sel.ColName()
	known := r.sc != nil && r.sc.Cols != nil
	if known {
		if sub, ok, err := r.sc.ColName(sel); err == nil && ok {
			return inputCol{name: sub}, true
		}
		if len(qm.Joins) == 0 {
			return inputCol{}, false
		}
	}

	if len(qm.Joins) > 0 {
		tbls := qm.tablesNaming(name)
		switch {
		case len(tbls) != 1:
			return inputCol{}, false
		case r.sc != nil && r.sc.Tables[tbls[0]]:
			// A column of the subquery, whose columns aren't known.
			return inputCol{name: name}, !known
		default:
			return inputCol{tbl: tbls[0], name: name}, qm.readsTable(tbls[0])
		}
	}

	// The query reads one table's columns, which aren't known: the name is a
	// column of it, unless it could be the name of a result column alone.
	col, ok := r.loneInputCol(name)
	return col, ok && (readColNames(qm.Cols)[name] || !r.takesName(name))
}

// loneInputCol returns the column name of the one table that the query
// reads, or of the subquery that it reads from, if the query has such a
// column: it joins no table, and the columns that it reads aren't known. A
// subquery whose columns are known has the column only if it's one of them:
// see bareCol.
func (r *resolver) loneInputCol(name string) (inputCol, bool) {
	switch {
	case len(r.qm.Joins) > 0, r.sc != nil && r.sc.Cols != nil, r.sc == nil && r.qm.Table == nil:
		return inputCol{}, false
	case r.sc == nil:
		return inputCol{tbl: r.qm.Table.TblAliasOrName(), name: name}, true
	default:
		return inputCol{name: name}, true
	}
}

// inputsKnown returns true if every column that a selector without a table
// can name is known: the query reads from a subquery whose columns are known,
// or it joins a table to a subquery. In such a join, a column of the joined
// table names its table, and a name that isn't known to be a column of the
// subquery is an alias of the projection: see planChunk.checkJoin.
func (r *resolver) inputsKnown() bool {
	return r.sc != nil && (r.sc.Cols != nil || len(r.qm.Joins) > 0)
}

// resultNamed returns the index of the result column whose name, as written,
// is name, or -1.
func (r *resolver) resultNamed(name string) int {
	return slices.IndexFunc(r.qm.Cols, func(col ast.ResultColumn) bool {
		return naturalName(col) == name
	})
}

// takesName returns true if a result column has the name, in any case.
// Databases such as SQLite match names case-insensitively.
func (r *resolver) takesName(name string) bool {
	return slices.ContainsFunc(r.qm.Cols, func(col ast.ResultColumn) bool {
		return strings.EqualFold(naturalName(col), name)
	})
}

// shadows returns true if a result column, other than the column name under
// its own name, has that name, in any case: SQL then binds an unqualified
// name to the result column, in a clause that sees result columns. In
//
//	order_by(.actor_id) | 1000 - .actor_id:ACTOR_ID
//
// an unqualified ORDER BY "actor_id" sorts on the computed column.
func (r *resolver) shadows(name string) bool {
	return slices.ContainsFunc(r.qm.Cols, func(col ast.ResultColumn) bool {
		return strings.EqualFold(naturalName(col), name) &&
			(col.Alias() != "" || selectorColName(col) != name)
	})
}

// collides returns true if another result column has the name of result
// column i, in any case. Such a name is ambiguous on databases such as
// SQLite and SQL Server.
func (r *resolver) collides(i int) bool {
	name := naturalName(r.qm.Cols[i])
	for j, col := range r.qm.Cols {
		if j != i && strings.EqualFold(naturalName(col), name) {
			return true
		}
	}
	return false
}

// inputOfResult returns the column that result column i selects, with a
// column selector, or false if it's not a column selector, or if its column
// isn't known.
func (r *resolver) inputOfResult(i int) (inputCol, bool) {
	col := r.qm.Cols[i]
	if selectorColName(col) == "" {
		return inputCol{}, false
	}
	return r.inputColOf(col)
}

// resultOfInput returns the index of the result column that selects col, a
// column that the query reads, with a column selector, or -1 if the
// projection doesn't select it. A selector without its table, in a join,
// selects the column of that name.
func (r *resolver) resultOfInput(col inputCol) int {
	for i, c := range r.qm.Cols {
		if selectorColName(c) == "" || r.names[i] == "" {
			continue
		}

		got, ok := r.inputColOf(c)
		if ok && got == col {
			return i
		}
		if _, isBare := c.(*ast.ColSelectorNode); isBare && !ok && selectorColName(c) == col.name {
			return i
		}
	}
	return -1
}

// distinctOrderPosition returns the one-based position of a renamed sort
// key. Use only a result column known to select the resolved input.
func (r *resolver) distinctOrderPosition(input inputCol, isInner bool) int {
	for i, col := range r.qm.Cols {
		if got, ok := r.inputOfResult(i); !ok || got != input {
			continue
		}
		name := naturalName(col)
		if isInner {
			name = r.names[i]
		}
		if name == input.name && !r.collides(i) {
			return 0
		}
		return i + 1
	}
	return 0
}

// groupKeyInput returns the column that the group key names, among the
// columns that the query reads, or false if that isn't known, or if the key
// isn't a column. A key without its table is what the GROUP BY renders it as:
// see groupRef. A key that the GROUP BY leaves to the database can also name
// the alias of a result column that selects a column, as in
// "group_by(.id) | .actor_id:id, count".
func (r *resolver) groupKeyInput(key ast.Node) (inputCol, bool) {
	sel, isBare := key.(*ast.ColSelectorNode)
	if !isBare {
		return r.inputColOf(key)
	}

	switch ref := r.groupRef(sel, r.qm.groupBeforeProj, false); ref.kind {
	case refInput:
		return ref.input, true
	case refResult:
		return r.inputOfResult(ref.result)
	case refUnknown, refName:
	}

	for i, col := range r.qm.Cols {
		if col.Alias() != sel.ColName() {
			continue
		}
		if in, ok := r.inputOfResult(i); ok {
			return in, true
		}
	}
	return inputCol{}, false
}

// groupKey returns the column that the query groups by, and that its
// group_by names as name, with whatever table, or false if there's no such
// column, or more than one. The key is matched by its name as it's written:
// a subquery can hold the column under another name, as it does the second
// customer_id of
//
//	.payment.customer_id, .customer.customer_id | unique | group_by(.customer.customer_id)
//
// which is its column customer_id_1.
func (r *resolver) groupKey(name string) (inputCol, bool) {
	if r.qm.GroupBy == nil {
		return inputCol{}, false
	}

	var keys []inputCol
	for _, key := range r.qm.GroupBy.Children() {
		if selectorColName(key) != name {
			continue
		}
		if col, ok := r.groupKeyInput(key); ok && !slices.Contains(keys, col) {
			keys = append(keys, col)
		}
	}
	if len(keys) != 1 {
		return inputCol{}, false
	}
	return keys[0], true
}

// groupKeyNamed returns the column that the query groups by, and whose name
// is name, or false if there's no such column, or more than one, or if the
// query's ORDER BY can't sort on it.
func (r *resolver) groupKeyNamed(name string) (inputCol, bool) {
	key, ok := r.groupKey(name)
	if !ok || !r.canSortOn(key) {
		return inputCol{}, false
	}
	return key, true
}

// groupKeySelector returns the selector of the query's group_by that names a
// key as name, without its table, or nil. A MySQL rownum() alias matches
// regardless of case when fold is true.
func (r *resolver) groupKeySelector(name string, fold bool) *ast.ColSelectorNode {
	if r.qm.GroupBy == nil {
		return nil
	}
	for _, key := range r.qm.GroupBy.Children() {
		sel, isBare := key.(*ast.ColSelectorNode)
		if isBare && (sel.ColName() == name || fold && strings.EqualFold(sel.ColName(), name)) {
			return sel
		}
	}
	return nil
}

// groupsBy returns true if the query groups by col, a column that it reads.
func (r *resolver) groupsBy(col inputCol) bool {
	if r.qm.GroupBy == nil {
		return false
	}

	return slices.ContainsFunc(r.qm.GroupBy.Children(), func(key ast.Node) bool {
		got, ok := r.groupKeyInput(key)
		return ok && got == col
	})
}

// groupsBySubqueryCol returns true if the query groups by the column name of
// the subquery that it reads from. The subquery has that column, though its
// columns may not be known, as in
//
//	.payment | unique | order_by(.customer_id) | group_by(.customer_id) | count:customer_id
//
// where the order_by sorts the unique's rows on it. So a group key of that
// name, in a group_by that precedes the projection, is that column, though a
// result column takes its name: the GROUP BY leaves the name for the
// database, which binds it to a column that the query reads first. See
// groupRef.
//
// That only holds for a key whose column isn't known. A key that's known to
// be another column, such as a joined table's column of that name, isn't the
// subquery's.
func (r *resolver) groupsBySubqueryCol(name string) bool {
	if r.groupsBy(inputCol{name: name}) {
		return true
	}
	if r.qm.GroupBy == nil || !r.qm.groupBeforeProj {
		return false
	}

	return slices.ContainsFunc(r.qm.GroupBy.Children(), func(key ast.Node) bool {
		sel, isBare := key.(*ast.ColSelectorNode)
		if !isBare || sel.ColName() != name {
			return false
		}
		_, known := r.groupKeyInput(key)
		return !known
	})
}

// canSortOn returns true if the query's ORDER BY can sort on col, a column
// that the query reads: a SELECT DISTINCT sorts only on the columns that it
// selects, and a query that aggregates only on the columns that it groups
// by.
func (r *resolver) canSortOn(col inputCol) bool {
	if r.qm.Distinct != nil && len(r.qm.Cols) > 0 && r.resultOfInput(col) < 0 {
		return false
	}
	return !r.qm.aggregates() || r.groupsBy(col)
}

// orderRef returns what sel, the selector of a term of the query's order_by,
// sorts on. If beforeProj is true, the order_by is written before the
// query's projection: it sorts on a column that the projection reads, if
// the query can sort on that (see canSortOn), though a result column takes
// its name. A query that groups its rows can only sort on its group keys,
// so there a name without a table is the group key of that name, whatever
// the key's table. A name that isn't such a column is a result column's, as
// in
//
//	order_by(.n) | .customer_id, count:n | group_by(.customer_id)
//
// which sorts on the count. An order_by that follows the projection names a
// result column first. A name that no result column has, as it's written, is
// a group key there too, as customer_id is in
//
//	group_by(.customer_id) | count:CUSTOMER_ID | order_by(.customer_id)
//
// though databases such as SQLite, which match names case-insensitively,
// would sort on the count.
func (r *resolver) orderRef(sel ast.Node, beforeProj bool) colRef {
	col, known := r.inputColOf(sel)
	result := -1
	if bare, ok := sel.(*ast.ColSelectorNode); ok {
		if i, alias := r.qm.rowNumOrderAliases[bare.ColName()]; alias {
			return colRef{kind: refResult, result: i}
		}
		result = r.resultNamed(bare.ColName())
		if (beforeProj || result < 0) && (!known || !r.canSortOn(col)) {
			if key, isKey := r.groupKeyNamed(bare.ColName()); isKey {
				return colRef{kind: refInput, input: key}
			}
		}
	}

	switch {
	case beforeProj && known && r.canSortOn(col):
		return colRef{kind: refInput, input: col}
	case result >= 0:
		return colRef{kind: refResult, result: result}
	case known:
		return colRef{kind: refInput, input: col}
	default:
		return colRef{}
	}
}

// orderKey identifies what a term of the query's order_by sorts on: a
// column that the query reads, or a result column that isn't one of those.
type orderKey struct {
	// input is the column that the query reads, if result is zero.
	input inputCol

	// result is the result column's position, counted from one, or zero.
	result int
}

// orderKey returns what sel, the selector of a term of the query's order_by,
// sorts on, or false if that isn't known. A result column that selects a
// column is that column, so that two terms have the same key if they sort on
// the same values, as the alias z and the column actor_id do in
//
//	.actor_id:z | order_by(.z, .actor_id)
func (r *resolver) orderKey(sel ast.Node, beforeProj bool) (orderKey, bool) {
	switch ref := r.orderRef(sel, beforeProj); ref.kind {
	case refInput:
		return orderKey{input: ref.input}, true
	case refResult:
		if in, ok := r.inputOfResult(ref.result); ok {
			return orderKey{input: in}, true
		}
		return orderKey{result: ref.result + 1}, true
	case refUnknown, refName:
	}
	return orderKey{}, false
}

// groupRef returns what sel, a selector of the query's group_by, or of its
// having if having is true, names. If beforeProj is true, the clause is
// written before the query's projection: the name is a column that the
// projection reads, if that's known. Otherwise it's a result column first if
// the query reads from a subquery, and a table's column first if it reads from
// tables.
//
// A query can't group by an aggregate or a window function. So a group_by
// name that's the alias of one, as customer_id is in
//
//	.payment | max(.staff_id):customer_id, count | group_by(.customer_id)
//
// is a column that the query reads, wherever the group_by is written. So is
// a name that no result column has as it's written, and that only such
// columns have in another case, as in
// "count:CUSTOMER_ID | group_by(.customer_id)".
//
// A query that reads from tables renders the name as it always has: the
// database binds it, to a table's column first. A column that's known is
// still named in full, so that every database binds it alike. So is a result
// column that a clause after the projection names, and whose name another
// result column has in another case: databases such as SQLite match names
// case-insensitively, and would bind the name to either. So is such a result
// column that a having names, wherever it's written. A group_by that precedes
// the projection groups the columns that the projection reads, so its name
// is left for the database, though a result column takes it.
//
// If the name could be either, as the alias k is in
//
//	.payment | unique | group_by(.k) | .customer_id:k, count
//
// where payment's columns aren't known, the GROUP BY leaves it to the
// database, as a single SELECT does.
//
// In a having, a name that isn't a group key's, in any case, is that of the
// result column with that alias, wherever the having is written, though the
// table can have a column of the name too. For example, amount is the average in
//
//	.payment | .staff_id, avg(.amount):amount | group_by(.staff_id) | having(.amount > 4)
//
// A having filters the groups, so a name of it that isn't a result column's
// is a group key: see havingKeyRef. Any other name that could be either is a
// result column's, such as an aggregate's alias.
//
// Some databases would bind a name that's left to them to a result column first:
// see render.Renderer.ResultColsFirst. For these, the name is settled here, as
// the other databases bind it: it's the input's column if the input has one of
// that name, which sq has asked the database if the query alone doesn't show it
// (see queryModel.resolveTakenNames). In a having, it must be a group key too.
func (r *resolver) groupRef(sel *ast.ColSelectorNode, beforeProj, having bool) colRef {
	ref, name := r.queryGroupRef(sel, beforeProj, having), sel.ColName()
	if !r.isLeftToDatabase(name, beforeProj, ref) {
		return ref
	}
	if having {
		if keys := r.keysNamed(name); len(keys) == 1 {
			return colRef{kind: refInput, input: keys[0]}
		}
		return ref
	}
	if col, asked := r.askedCol(name); asked {
		if col == nil {
			return colRef{kind: refName}
		}
		return colRef{kind: refInput, input: *col}
	}
	return ref
}

// isLeftToDatabase returns true if ref, the result of queryGroupRef for the
// name, leaves it to the database to decide whether the name means a column that
// the query reads or a result column that has the name too, and the database
// would prefer the result column.
func (r *resolver) isLeftToDatabase(name string, beforeProj bool, ref colRef) bool {
	if !r.qm.resultColsFirst || ref.kind != refUnknown && ref.kind != refName || !r.resultTakes(name) {
		return false
	}
	// If the query shows the columns that it reads, sq rejects any other name,
	// unless it's a result column's, as it's written, after the projection.
	return !r.inputsKnown() || !beforeProj && r.resultNamed(name) >= 0
}

// askedCol returns what the database answered about the name, and true, or false
// if sq hasn't asked. See queryModel.askedCols.
func (r *resolver) askedCol(name string) (col *inputCol, asked bool) {
	col, asked = r.qm.askedCols[strings.ToLower(name)]
	return col, asked
}

// keysNamed returns the distinct columns that the query reads and groups by, and
// whose name is name, in any case. A key can name such a column directly, or by
// the alias of a result column that selects it, as in
//
//	.staff_id:amount, .payment.amount:k | group_by(.k, .staff_id) | having(.amount > 3)
func (r *resolver) keysNamed(name string) []inputCol {
	var cols []inputCol
	for _, sel := range r.keySelectors(name) {
		col, ok := r.inputColOf(sel)
		if bare, isBare := sel.(*ast.ColSelectorNode); isBare && !ok {
			if asked, _ := r.askedCol(name); asked != nil {
				col, ok = *asked, true
			} else if ref := r.queryGroupRef(bare, r.qm.groupBeforeProj, false); ref.kind == refInput {
				col, ok = ref.input, true
			}
		}
		if ok && !slices.ContainsFunc(cols, func(c inputCol) bool {
			return c.tbl == col.tbl && strings.EqualFold(c.name, col.name)
		}) {
			cols = append(cols, col)
		}
	}
	return cols
}

// keySelectors returns the selectors of a column with the name, in any case,
// that the query groups by: its keys, and the result columns that its keys name.
func (r *resolver) keySelectors(name string) []ast.Node {
	if r.qm.GroupBy == nil {
		return nil
	}

	var sels []ast.Node
	for _, key := range r.qm.GroupBy.Children() {
		keyName := selectorColName(key)
		if keyName != "" && strings.EqualFold(keyName, name) {
			sels = append(sels, key)
			continue
		}
		if _, isBare := key.(*ast.ColSelectorNode); !isBare {
			continue
		}
		for _, col := range r.qm.Cols {
			if sel := bareExpr(col); strings.EqualFold(naturalName(col), keyName) &&
				strings.EqualFold(selectorColName(sel), name) {
				sels = append(sels, sel)
			}
		}
	}
	return sels
}

// bareExpr returns the result column col without the parentheses around it: the
// selector .amount for "(.amount):k".
func bareExpr(col ast.Node) ast.Node {
	if elem, ok := col.(*ast.ExprElementNode); ok {
		col = elem.ExprNode()
	}
	for {
		expr, ok := col.(*ast.ExprNode)
		if !ok || len(expr.Children()) != 1 {
			return col
		}
		col = expr.Children()[0]
	}
}

// queryGroupRef is groupRef without the database's answers.
func (r *resolver) queryGroupRef(sel *ast.ColSelectorNode, beforeProj, having bool) colRef {
	name := sel.ColName()
	col, known := r.inputColOf(sel)
	result := r.resultNamed(name)

	if having && (beforeProj || result < 0) {
		if ref, isKey := r.havingKeyRef(name); isKey {
			return ref
		}
	}

	if having && result >= 0 && r.sc == nil && isRenamed(r.qm.Cols[result]) && len(r.keySelectors(name)) == 0 {
		// A column of that name isn't a group key, so it has no single value in
		// a group. SQLite would use the value of any row.
		return colRef{kind: refResult, result: result}
	}

	if !having && result < 0 {
		result = r.aggregateNamedFold(name)
	}
	if !having && result >= 0 && readsManyRows(r.qm.Cols[result]) {
		if known {
			return colRef{kind: refInput, input: col}
		}
		in, ok := r.loneInputCol(name)
		if !ok {
			return colRef{}
		}

		// A driver-specific aggregate tells the planner which rows to
		// read, but it doesn't establish that a base table has a column
		// of this name. Leave the bare key for the database to bind as
		// before. Oracle 23 can then diagnose GROUP BY on a STDDEV alias.
		if r.sc == nil && !r.collides(result) && !ast.HasFunc(r.qm.Cols[result], func(fn *ast.FuncNode) bool {
			return ast.FuncClassOf(strings.ToLower(fn.FuncName())) != ast.FuncScalar
		}) {
			return colRef{}
		}

		// MySQL and MariaDB can bind the name to a rownum() alias if the
		// table has no such column (#1922). They ignore case, so leave
		// the name unqualified only if it matches a single result column.
		rowNumAlias := ast.HasFunc(r.qm.Cols[result], (*ast.FuncNode).IsRowNum) &&
			!aggregates(r.qm.Cols[result]) && !r.collides(result)
		return colRef{kind: refInput, input: in, rowNumAlias: rowNumAlias}
	}

	switch {
	case r.sc == nil && known:
		return colRef{kind: refInput, input: col}
	case r.sc == nil && result >= 0 && (having || !beforeProj) && r.collides(result):
		return colRef{kind: refResult, result: result}
	case r.sc == nil:
		return colRef{}
	case !beforeProj && result >= 0:
		return colRef{kind: refResult, result: result}
	case known:
		return colRef{kind: refInput, input: col}
	case result >= 0 && (having || !beforeProj || r.inputsKnown()):
		return colRef{kind: refResult, result: result}
	case result >= 0:
		return colRef{kind: refName}
	default:
		return colRef{}
	}
}

// isRenamed returns true if the result column col has an alias, and isn't just a
// column selected under its own name.
func isRenamed(col ast.ResultColumn) bool {
	return col.Alias() != "" && col.Alias() != selectorColName(col)
}

// aggregates returns true if the result column col holds an aggregate
// function.
func aggregates(col ast.ResultColumn) bool {
	return ast.HasFunc(col, (*ast.FuncNode).IsAggregate)
}

// aggregateNamedFold returns the index of a result column named name in
// any case, or -1 if none matches or any match lacks both an aggregate
// function and a window function. See groupRef.
func (r *resolver) aggregateNamedFold(name string) int {
	result := -1
	for i, col := range r.qm.Cols {
		if !strings.EqualFold(naturalName(col), name) {
			continue
		}
		if !readsManyRows(col) {
			return -1
		}
		result = i
	}
	return result
}

// havingKeyRef returns what name, a name without a table in the query's
// having, names, if it's the name of a group key, or false. A key that the
// group_by names that way is the same thing in both clauses, so that the
// HAVING filters on what the GROUP BY groups by: a name that the GROUP BY
// leaves to the database is left to it in the HAVING too. Otherwise it's the
// group key of that name, whatever the key's table, as in
//
//	group_by(.customer.customer_id) | having(.customer_id == 2)
//
// though another column that the query reads has that name.
func (r *resolver) havingKeyRef(name string) (colRef, bool) {
	if key := r.groupKeySelector(name, false); key != nil {
		return r.groupRef(key, r.qm.groupBeforeProj, false), true
	}
	if key, ok := r.groupKey(name); ok {
		return colRef{kind: refInput, input: key}, true
	}
	return colRef{}, false
}

// resultTakes returns true if a result column has the name, in any case, and
// isn't the input's column of that name. A selector without a table, such as
// ".amount" or ".amount:amount", is that column.
func (r *resolver) resultTakes(name string) bool {
	return slices.ContainsFunc(r.qm.Cols, func(col ast.ResultColumn) bool {
		_, isBare := col.(*ast.ColSelectorNode)
		isSame := isBare && strings.EqualFold(selectorColName(col), name)
		return strings.EqualFold(naturalName(col), name) && !isSame
	})
}

// unknownNames returns the names, without a table, in the query's group_by and
// having that a result column has too, and that the query doesn't show to be
// those of columns that it reads: the keys of the group_by, the names of the
// having that a key's column has, the names in the arguments of the having's
// functions, and the names in the expression of a result column that the having
// names. The last two mean the input's columns if it has them. Any other name of
// the having is a result column's: see groupRef. The names differ by more than
// case.
func (r *resolver) unknownNames() []string {
	var names []string
	add := func(name string) {
		if !slices.ContainsFunc(names, func(s string) bool { return strings.EqualFold(s, name) }) {
			names = append(names, name)
		}
	}
	// Each of sels means the input's column of the name, if there's one.
	addInputs := func(sels []*ast.ColSelectorNode) {
		for _, sel := range sels {
			if _, known := r.inputColOf(sel); !known && r.resultTakes(sel.ColName()) {
				add(sel.ColName())
			}
		}
	}
	if r.qm.GroupBy != nil {
		for _, key := range bareSelectors(r.qm.GroupBy) {
			ref := r.queryGroupRef(key, r.qm.groupBeforeProj, false)
			if r.isLeftToDatabase(key.ColName(), r.qm.groupBeforeProj, ref) {
				add(key.ColName())
			}
		}
	}
	if r.qm.Having != nil {
		for _, sel := range bareSelectors(r.qm.Having) {
			name, ref := sel.ColName(), r.queryGroupRef(sel, r.qm.havingBeforeProj, true)
			if r.isLeftToDatabase(name, r.qm.havingBeforeProj, ref) &&
				len(r.keysNamed(name)) == 0 && len(r.keySelectors(name)) > 0 {
				add(name)
			}
			if ref.kind == refResult {
				addInputs(r.havingExprSelectors(ref.result))
			}
		}
		addInputs(argSelectors(r.qm.Having))
	}
	return names
}

// havingExprSelectors returns the column selectors without a table in result
// column i, if a HAVING that names the column has its expression instead: see
// pipeline.renderRef. A database that prefers a result column in the whole of a
// HAVING gets the alias of a result column that's only a selector.
func (r *resolver) havingExprSelectors(i int) []*ast.ColSelectorNode {
	col := r.qm.Cols[i]
	if r.qm.resultColsFirst && selectorColName(col) != "" {
		return nil
	}
	return append(bareSelectors(col), argSelectors(col)...)
}

// ambiguousKeys returns the tables of two group keys that a name of the query's
// having could mean, and the name, if there's such a name that a result column
// has too. A database that leaves the name to the keys reports that itself.
func (r *resolver) ambiguousKeys() (name string, tbls []string) {
	if r.qm.Having == nil {
		return "", nil
	}
	for _, sel := range bareSelectors(r.qm.Having) {
		name, beforeProj := sel.ColName(), r.qm.havingBeforeProj
		if !r.isLeftToDatabase(name, beforeProj, r.queryGroupRef(sel, beforeProj, true)) {
			continue
		}
		if keys := r.keysNamed(name); len(keys) > 1 {
			return name, []string{keys[0].tbl, keys[1].tbl}
		}
	}
	return "", nil
}

// takenInput returns the column that sel names, a selector without a table that
// means a column that the query reads, and true, if a result column takes the
// name. Otherwise it returns false, and the name alone is right: no result
// column takes it, or the input has no such column. It returns an error if the
// column's table isn't known. See render.Renderer.ResultColsFirst.
func (r *resolver) takenInput(sel *ast.ColSelectorNode) (inputCol, bool, error) {
	name := sel.ColName()
	if !r.resultTakes(name) {
		return inputCol{}, false, nil
	}
	if col, ok := r.inputColOf(sel); ok {
		return col, true, nil
	}
	if r.inputsKnown() && len(r.qm.Joins) == 0 {
		return inputCol{}, false, nil
	}
	if col, asked := r.askedCol(name); asked {
		if col == nil {
			return inputCol{}, false, nil
		}
		return *col, true, nil
	}
	if col, ok := r.loneInputCol(name); ok {
		return col, true, nil
	}
	return inputCol{}, false, errz.Errorf(
		"invalid query: column {%s} is ambiguous: a result column has that name, and the column's table isn't known",
		sel.Text(),
	)
}

// havingByAlias returns true if a HAVING can name result column i by its
// alias, on a database whose HAVING can't hold the column's expression: see
// render.Renderer.HavingAlias. The column is an expression that reads a
// column, and that isn't an aggregate function, which every HAVING can hold.
//
// Such a database binds a name in a HAVING to a column that the GROUP BY
// names before it binds it to an alias. So the alias isn't used if the GROUP
// BY names a column of that name, in any case, as it does in each of
//
//	group_by(.staff_id) | .staff_id+10:STAFF_ID, count | having(.STAFF_ID > 11)
//	.staff_id:k, .staff_id+10:STAFF_ID, count | group_by(.k) | having(.STAFF_ID > 11)
//
// where the HAVING holds the expression, which reads a GROUP BY column. The
// second GROUP BY names the column that the key k holds, not k.
//
// It matches an alias in any case too, so the alias isn't used either if
// another result column has its name in another case, as k has K's in
//
//	.staff_id+10:k, .staff_id+20:K, count | group_by(.k, .K) | having(.K > 21)
//
// If isInner is true, the query renders as a subquery, which gives its result
// columns distinct names (see queryModel.resultNames): k and K_1. The HAVING
// names the column by that name, which no other result column has.
func (r *resolver) havingByAlias(i int, isInner bool) bool {
	col := r.qm.Cols[i]
	if col.Alias() == "" || selectorColName(col) != "" || aggregates(col) || isConstant(col) {
		return false
	}

	name := naturalName(col)
	switch {
	case isInner:
		name = r.names[i]
	case r.collides(i):
		return false
	}
	if r.qm.GroupBy == nil {
		return true
	}

	return !slices.ContainsFunc(r.qm.GroupBy.Children(), func(key ast.Node) bool {
		if in, ok := r.groupKeyInput(key); ok && strings.EqualFold(in.name, name) {
			return true
		}
		if !strings.EqualFold(selectorColName(key), name) {
			return false
		}
		sel, isBare := key.(*ast.ColSelectorNode)
		if !isBare {
			return true
		}

		// A key that names a result column which is an expression renders as
		// the expression: see pipeline.renderRef.
		ref := r.groupRef(sel, r.qm.groupBeforeProj, false)
		if ref.kind != refResult {
			return true
		}
		_, isInput := r.inputOfResult(ref.result)
		return isInput || isConstant(r.qm.Cols[ref.result])
	})
}

// readsTable returns true if qm reads or joins a table that selectors name
// as tbl: its alias, or its name if it has no alias.
func (qm *queryModel) readsTable(tbl string) bool {
	if qm.Table != nil && qm.Table.TblAliasOrName() == tbl {
		return true
	}
	return qm.joinsTable(tbl)
}

// joinsTable returns true if qm joins a table that selectors name as tbl:
// its alias, or its name if it has no alias.
func (qm *queryModel) joinsTable(tbl string) bool {
	return slices.ContainsFunc(qm.Joins, func(join *ast.JoinNode) bool {
		return join.Table().TblAliasOrName() == tbl
	})
}

// tablesNaming returns the names or aliases of the tables with which qm's
// projection and group_by qualify a column named name, as in
// ".film_actor.film_id".
func (qm *queryModel) tablesNaming(name string) []string {
	nodes := make([]ast.Node, 0, len(qm.Cols)+1)
	for _, col := range qm.Cols {
		nodes = append(nodes, col)
	}
	if qm.GroupBy != nil {
		nodes = append(nodes, qm.GroupBy)
	}

	var tbls []string
	for _, node := range nodes {
		for _, tbl := range tablesNaming(node, name) {
			if !slices.Contains(tbls, tbl) {
				tbls = append(tbls, tbl)
			}
		}
	}
	return tbls
}

// tablesNaming returns the names or aliases of the tables with which the
// selectors in node qualify a column named name.
func tablesNaming(node ast.Node, name string) []string {
	var tbls []string
	visit := func(_ *ast.Walker, n ast.Node) error {
		if sel := n.(*ast.TblColSelectorNode); sel.ColName() == name && !slices.Contains(tbls, sel.TblName()) {
			tbls = append(tbls, sel.TblName())
		}
		return nil
	}
	_ = ast.NewWalker(node).AddVisitor(reflect.TypeFor[*ast.TblColSelectorNode](), visit).Walk()
	return tbls
}

// argSelectors returns the column selectors without a table in the arguments of
// the functions in node.
func argSelectors(node ast.Node) []*ast.ColSelectorNode {
	var sels []*ast.ColSelectorNode
	var walk func(n ast.Node, inFunc bool)
	walk = func(n ast.Node, inFunc bool) {
		if sel, ok := n.(*ast.ColSelectorNode); ok && inFunc {
			sels = append(sels, sel)
			return
		}
		_, isFunc := n.(*ast.FuncNode)
		for _, child := range n.Children() {
			walk(child, inFunc || isFunc)
		}
	}
	walk(node, false)
	return sels
}

// bareSelectors returns the column selectors without a table in node, other
// than those in a function's arguments, which read the rows' columns.
func bareSelectors(node ast.Node) []*ast.ColSelectorNode {
	var sels []*ast.ColSelectorNode
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		switch n := n.(type) {
		case *ast.FuncNode:
			return
		case *ast.ColSelectorNode:
			sels = append(sels, n)
			return
		}
		for _, child := range n.Children() {
			walk(child)
		}
	}
	walk(node)
	return sels
}
