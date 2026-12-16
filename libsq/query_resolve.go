package libsq

import (
	"reflect"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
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
// A table's columns aren't generally known. See inputColOf and, for an
// ambiguous group key on Oracle, pipeline.groupResolver.
type resolver struct {
	qm *queryModel

	// sc describes the subquery that qm reads from. It's nil if qm reads
	// from tables.
	sc *render.SubqueryCols

	// Input column names for an ambiguous group key. See pipeline.groupResolver.
	groupInputs map[string]bool

	// names holds the names of qm's result columns, by position: see
	// queryModel.resultNames.
	names []string

	// See render.Renderer.GroupInput.
	expandGroupAliases bool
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
		return inputCol{tbl: r.qm.Table.TblAliasOrName().Table, name: name}, true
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
	case refName:
		if r.groupInputs[sel.ColName()] {
			return r.loneInputCol(sel.ColName())
		}
	case refUnknown:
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
// key as name, without its table, or nil.
func (r *resolver) groupKeySelector(name string) *ast.ColSelectorNode {
	if r.qm.GroupBy == nil {
		return nil
	}
	for _, key := range r.qm.GroupBy.Children() {
		if sel, isBare := key.(*ast.ColSelectorNode); isBare && sel.ColName() == name {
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
// projection reads, if that's known. Otherwise it's a result column first.
//
// A query can't group by an aggregate, or by rownum(), which numbers the
// groups. So a group_by name that's the alias of one, as customer_id is in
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
// database, unless the database can't bind an alias there. In that case
// the clause uses the result expression when no input column is known.
//
// A having filters the groups, so a name of it that isn't a result column's
// is a group key: see havingKeyRef. Any other name that could be either is a
// result column's, such as an aggregate's alias.
func (r *resolver) groupRef(sel *ast.ColSelectorNode, beforeProj, having bool) colRef {
	name := sel.ColName()
	col, known := r.inputColOf(sel)
	result := r.resultNamed(name)

	if having && (beforeProj || result < 0) {
		if ref, isKey := r.havingKeyRef(name); isKey {
			return ref
		}
	}

	if !having && (result >= 0 && readsManyRows(r.qm.Cols[result]) || result < 0 && r.onlyAggregatesTake(name)) {
		result = -1
		if !known {
			col, known = r.loneInputCol(name)
		}
	}

	switch {
	case !having && r.groupInputs[name]:
		return colRef{kind: refName}
	case r.expandGroupAliases && result >= 0 && (!known || having && !beforeProj) && r.qm.Cols[result].Alias() != "":
		return colRef{kind: refResult, result: result}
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

// havingRef gives a direct Oracle table's grouped inputs precedence over
// projection aliases. Compare the identifiers as the driver renders them:
// .staff_id and .STAFF_ID both name "STAFF_ID" on Oracle.
func (r *resolver) havingRef(sel *ast.ColSelectorNode, enquote func(string) string) colRef {
	// Keep a group key resolved by its exact spelling. Folding case
	// first can make a qualified column ambiguous across a join.
	ref := r.groupRef(sel, r.qm.havingBeforeProj, true)
	if !r.expandGroupAliases || r.sc != nil || r.qm.GroupBy == nil || ref.kind == refInput {
		return ref
	}

	// When SLQ distinguishes two aliases by case, keep the exact
	// alias unless the projection also reads a grouped input of that name.
	if ref.kind == refResult && r.collides(ref.result) {
		if _, known := r.inputColOf(sel); !known {
			return ref
		}
	}

	name := enquote(sel.ColName())
	var match colRef
	for _, key := range r.qm.GroupBy.Children() {
		for _, col := range r.groupingColumns(key) {
			if enquote(selectorColName(col)) != name {
				continue
			}
			input, known := r.inputColOf(col)
			if !known || match.kind == refInput && enquote(match.input.tbl) != enquote(input.tbl) {
				// Leave a name that could refer to either side of a join
				// for the database to resolve.
				return colRef{kind: refName}
			}
			match = colRef{kind: refInput, input: input}
		}
	}
	if match.kind == refInput {
		return match
	}
	return ref
}

// groupingColumns returns the selectors grouped by key. ROLLUP and CUBE
// group their individual arguments. A scalar function such as floor groups
// only the value of the function.
func (r *resolver) groupingColumns(key ast.Node) []ast.Node {
	if bare, ok := key.(*ast.ColSelectorNode); ok {
		// A key can select the input under another name, as in
		// ".staff_id:k, count:staff_id | group_by(.k)".
		if ref := r.groupRef(bare, r.qm.groupBeforeProj, false); ref.kind == refResult {
			key = r.qm.Cols[ref.result]
		}
	}
	if selectorColName(key) != "" {
		return []ast.Node{key}
	}
	fn, ok := key.(*ast.FuncNode)
	if !ok || !strings.EqualFold(fn.FuncName(), "rollup") && !strings.EqualFold(fn.FuncName(), "cube") {
		return nil
	}
	var cols []ast.Node
	for _, arg := range fn.Children() {
		for {
			expr, ok := arg.(*ast.ExprNode)
			if !ok || len(expr.Children()) != 1 {
				break
			}
			arg = expr.Children()[0]
		}
		if selectorColName(arg) != "" {
			cols = append(cols, arg)
		}
	}
	return cols
}

// aggregates returns true if the result column col holds an aggregate
// function.
func aggregates(col ast.ResultColumn) bool {
	return ast.HasFunc(col, (*ast.FuncNode).IsAggregate)
}

// onlyAggregatesTake returns true if a result column has the name, in any
// case, and every result column that does holds an aggregate function or
// rownum(): see readsManyRows and takesName.
func (r *resolver) onlyAggregatesTake(name string) bool {
	found := false
	for _, col := range r.qm.Cols {
		if !strings.EqualFold(naturalName(col), name) {
			continue
		}
		if !readsManyRows(col) {
			return false
		}
		found = true
	}
	return found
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
	if key := r.groupKeySelector(name); key != nil {
		return r.groupRef(key, r.qm.groupBeforeProj, false), true
	}
	if key, ok := r.groupKey(name); ok {
		return colRef{kind: refInput, input: key}, true
	}
	return colRef{}, false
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
	if qm.Table != nil && qm.Table.TblAliasOrName().Table == tbl {
		return true
	}
	return qm.joinsTable(tbl)
}

// joinsTable returns true if qm joins a table that selectors name as tbl:
// its alias, or its name if it has no alias.
func (qm *queryModel) joinsTable(tbl string) bool {
	return slices.ContainsFunc(qm.Joins, func(join *ast.JoinNode) bool {
		return join.Table().TblAliasOrName().Table == tbl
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
