package libsq

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/langz"
)

// queryModel is a model of an SLQ query built from the AST.
type queryModel struct {
	AST      *ast.AST
	Table    *ast.TblSelectorNode
	Range    *ast.RowRangeNode
	Where    *ast.WhereNode
	OrderBy  *ast.OrderByNode
	GroupBy  *ast.GroupByNode
	Having   *ast.HavingNode
	Distinct *ast.UniqueNode
	// Inner, if non-nil, is the subquery that this query reads from, in place
	// of a table. In that case, Table is nil, and any Joins join to the
	// subquery. See planQuery.
	Inner *queryModel
	Joins []*ast.JoinNode
	Cols  []ast.ResultColumn

	// orderCols holds the columns of the subquery that the query sorts on,
	// if orderFromInner is true.
	orderCols []render.OrderCol

	// orderFromInner is true if OrderBy is Inner's, or an inner subquery's,
	// moved out of the subquery. The query sorts on orderCols.
	orderFromInner bool

	// orderAfterProj is true if the order_by follows the projection in the
	// pipeline: it refers to the projection's result columns, rather than
	// to the columns that the projection reads.
	orderAfterProj bool

	// orderMoved is true if the order_by follows the projection only
	// because the plan moved it there (see alignGroupBy): it's written
	// between a group_by and the aggregate projection that the group_by
	// groups. It sorts the groups, on the columns that an order_by before
	// the projection sorts on: see orderBeforeProj.
	orderMoved bool

	// groupBeforeProj is true if the group_by precedes the projection in the
	// pipeline: it refers to the columns that the projection reads, rather
	// than to the projection's result columns.
	groupBeforeProj bool
}

func (qm *queryModel) String() string {
	s := fmt.Sprintf("%v | %v  |  %v", qm.Table, qm.Cols, qm.Range)
	if qm.Inner != nil {
		s = "(" + qm.Inner.String() + ") | " + s
	}
	return s
}

// sourceTable returns the table that the query, or its innermost subquery,
// reads from: the left table of any join. It returns nil if there's no table.
func (qm *queryModel) sourceTable() *ast.TblSelectorNode {
	if qm.Table != nil {
		return qm.Table
	}
	if qm.Inner != nil {
		return qm.Inner.sourceTable()
	}
	return nil
}

// sourceAlias returns the alias or name of qm.sourceTable, which is the
// alias given to qm when it's rendered as a subquery. If there's no table, it
// returns subqueryAlias.
func (qm *queryModel) sourceAlias() string {
	tbl := qm.sourceTable()
	if tbl == nil {
		return subqueryAlias
	}
	return tbl.TblAliasOrName().Table
}

// tableNames returns the names and aliases of the tables that qm, and its
// subqueries, read from.
func (qm *queryModel) tableNames() []string {
	var names []string
	if qm.Inner != nil {
		names = qm.Inner.tableNames()
	}

	tbls := make([]*ast.TblSelectorNode, 0, len(qm.Joins)+1)
	if qm.Table != nil {
		tbls = append(tbls, qm.Table)
	}
	for _, join := range qm.Joins {
		tbls = append(tbls, join.Table())
	}

	for _, tbl := range tbls {
		names = append(names, tbl.Table().Table)
		if tbl.Alias() != "" {
			names = append(names, tbl.Alias())
		}
	}
	return names
}

// aggregates returns true if qm groups its rows, or its projection holds
// an aggregate function.
func (qm *queryModel) aggregates() bool {
	if qm.GroupBy != nil {
		return true
	}
	for _, col := range qm.Cols {
		if ast.HasFunc(col, (*ast.FuncNode).IsAggregate) {
			return true
		}
	}
	return false
}

// resultNames returns the names of qm's result columns, by position, or
// nil if qm selects all columns. A name is empty if it's not known, such as
// for an expression without an alias.
func (qm *queryModel) resultNames() []string {
	if len(qm.Cols) == 0 {
		if qm.Inner != nil && len(qm.Joins) == 0 {
			return qm.Inner.resultNames()
		}
		return nil
	}

	names := make([]string, len(qm.Cols))
	for i, col := range qm.Cols {
		names[i] = naturalName(col)
	}

	// A repeated name, as in ".a.first_name, .b.first_name", gets a suffix,
	// "first_name_1", as sq's result columns do.
	// Names are compared case-insensitively: SQLite, for one, matches
	// column names that way, even quoted.
	taken := map[string]bool{}
	for _, name := range names {
		taken[strings.ToLower(name)] = true
	}
	seen := map[string]bool{}
	for i, name := range names {
		if name == "" {
			continue
		}
		if key := strings.ToLower(name); !seen[key] {
			seen[key] = true
			continue
		}
		for n := 1; ; n++ {
			alt := name + "_" + strconv.Itoa(n)
			if key := strings.ToLower(alt); !taken[key] {
				names[i], taken[key], seen[key] = alt, true, true
				break
			}
		}
	}
	return names
}

// aliasNames maps the names of qm's result columns, as a selector can name
// them, to the names that qm renders them as: see render.SubqueryCols.Aliases.
// If isInner is true, qm renders as a subquery, which renames a repeated
// result column name: see resultNames.
func (qm *queryModel) aliasNames(isInner bool) map[string]string {
	names := qm.resultNames()
	aliases := map[string]string{}
	for i, col := range qm.Cols {
		rendered := naturalName(col)
		if isInner {
			rendered = names[i]
		}
		if rendered != "" {
			aliases[rendered] = rendered
		}
	}
	for i, col := range qm.Cols {
		if natural := naturalName(col); natural != "" && names[i] != "" {
			if _, ok := aliases[natural]; !ok {
				aliases[natural] = names[i]
			}
		}
	}
	return aliases
}

// orderBeforeProj returns true if qm's order_by precedes its projection in
// the query as written, even if the plan moved it after the projection: see
// orderMoved. A name that it sorts on is then a column that the projection
// reads, though a result column takes that name: see shadowedOrderCols and
// shadowedGroupKeys.
func (qm *queryModel) orderBeforeProj() bool {
	return !qm.orderAfterProj || qm.orderMoved
}

// orderResultCols returns qm's result columns that qm's ordering sorts on,
// so that a query that reads from qm can sort on them too, or false if qm
// doesn't select them all. An order_by that follows qm's projection sorts on
// its result columns. Otherwise, each name is resolved as qm's ORDER BY binds
// it: to a result column, or to a column that the projection reads, which
// the projection must select, under any name.
func (qm *queryModel) orderResultCols() ([]render.OrderCol, bool) {
	cols := make([]render.OrderCol, 0, len(qm.OrderBy.Terms()))
	if qm.orderFromInner {
		for _, oc := range qm.orderCols {
			name, ok := qm.resultColOf(oc.Name)
			if !ok {
				return nil, false
			}
			cols = append(cols, render.OrderCol{Name: name, Direction: oc.Direction})
		}
		return cols, true
	}

	if qm.Inner != nil {
		return qm.orderResultColsFromInner()
	}

	// An order_by that precedes the projection is resolved as its ORDER BY
	// binds: a name that's qualified with its table (see shadowedOrderCols)
	// is the table's column, which the projection must select. Any other
	// name is a result column of that name, or else the table's column.
	sc := qm.subqueryCols()
	beforeProj := len(qm.Cols) > 0 && qm.orderBeforeProj()
	var shadowed map[string]string
	if beforeProj {
		shadowed = qm.shadowedOrderCols()
	}
	for _, term := range qm.OrderBy.Terms() {
		var tbl, col string
		switch sel := term.Selector().(type) {
		case *ast.ColSelectorNode:
			col = sel.ColName()
		case *ast.TblColSelectorNode:
			tbl, col = sel.TblName(), sel.ColName()
		default:
			return nil, false
		}

		_, isShadowed := shadowed[col]
		sc.BySource = beforeProj && tbl == "" && isShadowed
		name, err := sc.Resolve(term.Selector(), tbl, col)
		if err != nil && beforeProj && tbl == "" && !isShadowed {
			sc.BySource = true
			name, err = sc.Resolve(term.Selector(), tbl, col)
		}
		if err != nil {
			return nil, false
		}
		cols = append(cols, render.OrderCol{Name: name, Direction: term.Direction()})
	}
	return cols, true
}

// orderResultColsFromInner implements orderResultCols for qm that reads
// from a subquery, qm.Inner, and whose order_by is its own. It resolves each
// term as the ORDER BY renders it: an order_by that follows the projection
// names a result column first, and otherwise a subquery column, which the
// projection must select.
func (qm *queryModel) orderResultColsFromInner() ([]render.OrderCol, bool) {
	sc := subqueryScope(qm)
	names := qm.resultNames()
	aliases := qm.aliasNames(true)
	groupKeys := qm.shadowedGroupKeys()
	cols := make([]render.OrderCol, 0, len(qm.OrderBy.Terms()))
	for _, term := range qm.OrderBy.Terms() {
		sel := term.Selector()
		name, ok := "", false
		if col, isCol := sel.(*ast.ColSelectorNode); isCol && (qm.orderAfterProj || len(qm.Cols) == 0) &&
			!groupKeys[col.ColName()] {
			name, ok = aliases[col.ColName()]
		}
		if !ok {
			// A selector that the projection selects, such as a joined
			// table's column.
			for i, col := range qm.Cols {
				if sameCol(sc, col, sel) && names[i] != "" {
					name, ok = names[i], true
					break
				}
			}
		}
		if !ok {
			sub, isSub, err := sc.ColName(sel)
			if err != nil || !isSub {
				return nil, false
			}
			if name, ok = qm.resultColOf(sub); !ok {
				return nil, false
			}
		}
		cols = append(cols, render.OrderCol{Name: name, Direction: term.Direction()})
	}
	return cols, true
}

// sameCol returns true if the column selectors a and b, of a query that reads
// from the subquery sc, select the same column: they're the same selector, or
// one is a column of a table that the query joins, such as ".customer.store_id",
// and the other names that column without its table, ".store_id".
func sameCol(sc *render.SubqueryCols, a, b ast.Node) bool {
	if sameSelector(a, b) {
		return true
	}

	if name := selectorColName(a); name == "" || name != selectorColName(b) {
		return false
	}
	_, aQualified := a.(*ast.TblColSelectorNode)
	_, bQualified := b.(*ast.TblColSelectorNode)
	if aQualified == bQualified {
		return false
	}

	// Neither is a column of the subquery.
	for _, sel := range []ast.Node{a, b} {
		if _, isSub, err := sc.ColName(sel); err != nil || isSub {
			return false
		}
	}
	return true
}

// sameSelector returns true if a and b are column selectors of the same
// column, as written: ".actor.first_name" and ".actor.first_name", or
// ".first_name" and ".first_name".
func sameSelector(a, b ast.Node) bool {
	switch a := a.(type) {
	case *ast.ColSelectorNode:
		b, ok := b.(*ast.ColSelectorNode)
		return ok && a.ColName() == b.ColName()
	case *ast.TblColSelectorNode:
		b, ok := b.(*ast.TblColSelectorNode)
		return ok && a.TblName() == b.TblName() && a.ColName() == b.ColName()
	default:
		return false
	}
}

// shadowedOrderCols returns the table columns that qm's order_by sorts on,
// and that the name of one of qm's result columns would shadow in ORDER BY,
// with the table name or alias to qualify each with. The order_by precedes
// qm's projection, and qm reads from tables.
//
// SQL binds an ORDER BY name to a result column before a table column, and
// databases such as SQLite match the names case-insensitively. So in
//
//	order_by(.actor_id) | 1000 - .actor_id:ACTOR_ID
//
// an unqualified ORDER BY "actor_id" sorts on the computed column. A name
// is only taken as a table column if the projection reads a column of that
// name: otherwise it may name a result column alone, as in
// "order_by(.n) | .customer_id, count:n", which sorts on the count, as it
// always has. In a join, the projection must name the column's table, as in
// ".film_actor.film_id". And the query must be able to sort on the table's
// column: see canSortOn.
func (qm *queryModel) shadowedOrderCols() map[string]string {
	if len(qm.Cols) == 0 || qm.Table == nil {
		return nil
	}

	var quals map[string]string
	for _, term := range qm.OrderBy.Terms() {
		sel, ok := term.Selector().(*ast.ColSelectorNode)
		if !ok {
			continue
		}

		tbl := qm.readColTable(sel.ColName())
		if tbl == "" || !qm.canSortOn(tbl, sel.ColName()) {
			continue
		}

		for _, col := range qm.Cols {
			// The name as written: a query that doesn't render as a
			// subquery doesn't rename a repeated result column name.
			name := naturalName(col)
			if !strings.EqualFold(name, sel.ColName()) {
				continue
			}
			if name == sel.ColName() && col.Alias() == "" && selectorColName(col) == sel.ColName() {
				// The result column is the table's column, by its own name.
				continue
			}
			if quals == nil {
				quals = map[string]string{}
			}
			quals[sel.ColName()] = tbl
		}
	}
	return quals
}

// readColTable returns the name or alias of the table whose column name
// qm's projection reads, or empty if the projection doesn't read a column of
// that name, or if its table isn't known: qm joins tables, and the projection
// doesn't name the column's table, or names more than one.
func (qm *queryModel) readColTable(name string) string {
	if len(qm.Joins) == 0 {
		if qm.Table == nil || !readColNames(qm.Cols)[name] {
			return ""
		}
		return qm.Table.TblAliasOrName().Table
	}

	var tbls []string
	for _, col := range qm.Cols {
		_ = ast.NewWalker(col).
			AddVisitor(reflect.TypeFor[*ast.TblColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
				if sel := n.(*ast.TblColSelectorNode); sel.ColName() == name && !slices.Contains(tbls, sel.TblName()) {
					tbls = append(tbls, sel.TblName())
				}
				return nil
			}).Walk()
	}
	if len(tbls) != 1 {
		return ""
	}
	return tbls[0]
}

// shadowedGroupKeys returns the names of the group keys that qm's order_by
// sorts on, and that the name of one of qm's result columns would shadow in
// ORDER BY. It's the counterpart of shadowedOrderCols for qm that reads from
// a subquery, and whose order_by the plan moved after the projection: see
// orderMoved. In
//
//	group_by(.customer_id) | order_by(.customer_id) | 1000 - .customer_id:customer_id, count
//
// the order_by sorts the groups on the subquery's column, as it does when
// it's written before the group_by. Any other name is a result column
// first, as in "group_by(.customer_id) | order_by(.n) | .customer_id, count:n",
// which sorts on the count. If the subquery's columns aren't known, a name is
// only taken as one of them if the projection reads a column of that name.
// A SELECT DISTINCT sorts only on the columns that it selects.
func (qm *queryModel) shadowedGroupKeys() map[string]bool {
	if !qm.orderMoved || qm.GroupBy == nil || qm.Inner == nil {
		return nil
	}

	sc := subqueryScope(qm)
	var read map[string]bool
	if sc.Cols == nil {
		read = readColNames(qm.Cols)
	}

	var keys map[string]bool
	for _, term := range qm.OrderBy.Terms() {
		sel, ok := term.Selector().(*ast.ColSelectorNode)
		if !ok {
			continue
		}

		name := sel.ColName()
		sub, isSub, err := sc.ColName(sel)
		if err != nil || !isSub || (sc.Cols == nil && !read[name]) {
			continue
		}

		isKey := slices.ContainsFunc(qm.GroupBy.Children(), func(key ast.Node) bool {
			got, isCol, keyErr := sc.ColName(key)
			return keyErr == nil && isCol && got == sub
		})
		shadowed := slices.ContainsFunc(qm.Cols, func(col ast.ResultColumn) bool {
			return strings.EqualFold(naturalName(col), name) &&
				(col.Alias() != "" || selectorColName(col) != name)
		})
		canSort := qm.Distinct == nil
		if !canSort {
			_, canSort = qm.resultColOf(sub)
		}
		if isKey && shadowed && canSort {
			if keys == nil {
				keys = map[string]bool{}
			}
			keys[name] = true
		}
	}
	return keys
}

// canSortOn returns true if qm's ORDER BY can name the column col of the
// table named tbl, other than by the name of a result column: a SELECT
// DISTINCT sorts only on the columns that it selects, and a query that
// aggregates only on the columns that it groups by.
func (qm *queryModel) canSortOn(tbl, col string) bool {
	if qm.Distinct != nil && !slices.ContainsFunc(qm.Cols, func(c ast.ResultColumn) bool {
		return selectsTableCol(c, tbl, col)
	}) {
		return false
	}

	if qm.aggregates() {
		return qm.GroupBy != nil && slices.ContainsFunc(qm.GroupBy.Children(), func(n ast.Node) bool {
			if selectsTableCol(n, tbl, col) {
				return true
			}

			// The group key may name the alias of a result column that
			// selects the table's column, as in ".actor_id:id | group_by(.id)".
			key, ok := n.(*ast.ColSelectorNode)
			return ok && slices.ContainsFunc(qm.Cols, func(c ast.ResultColumn) bool {
				return c.Alias() == key.ColName() && selectsTableCol(c, tbl, col)
			})
		})
	}
	return true
}

// selectsTableCol returns true if node is a selector of the column col of
// the table named tbl, with or without its table.
func selectsTableCol(node ast.Node, tbl, col string) bool {
	switch sel := node.(type) {
	case *ast.ColSelectorNode:
		return sel.ColName() == col
	case *ast.TblColSelectorNode:
		return sel.TblName() == tbl && sel.ColName() == col
	default:
		return false
	}
}

// resultColOf returns the name of qm's result column that selects the
// column name of qm.Inner, or false if qm doesn't select it.
func (qm *queryModel) resultColOf(name string) (string, bool) {
	if len(qm.Cols) == 0 {
		// The query selects the subquery's columns, by the same names.
		return name, true
	}

	sc := subqueryScope(qm)
	names := qm.resultNames()
	for i, col := range qm.Cols {
		if got, ok, err := sc.ColName(col); err == nil && ok && got == name && names[i] != "" {
			return names[i], true
		}
	}
	return "", false
}

// groupsBy returns true if qm groups by each of qm.Inner's columns cols: its
// ORDER BY can then sort its groups on them, though it doesn't select them.
func (qm *queryModel) groupsBy(cols []render.OrderCol) bool {
	if qm.GroupBy == nil {
		return false
	}

	sc := subqueryScope(qm)
	for _, col := range cols {
		if !slices.ContainsFunc(qm.GroupBy.Children(), func(key ast.Node) bool {
			if sel, isCol := key.(*ast.ColSelectorNode); isCol && !qm.groupBeforeProj {
				// A group_by after the projection groups a result column
				// of that name.
				if slices.ContainsFunc(qm.Cols, func(c ast.ResultColumn) bool {
					return strings.EqualFold(naturalName(c), sel.ColName())
				}) {
					return false
				}
			}
			got, ok, err := sc.ColName(key)
			return err == nil && ok && got == col.Name
		}) {
			return false
		}
	}
	return true
}

// selectsAll returns true if qm selects each of qm.Inner's columns cols.
func (qm *queryModel) selectsAll(cols []render.OrderCol) bool {
	for _, col := range cols {
		if _, ok := qm.resultColOf(col.Name); !ok {
			return false
		}
	}
	return true
}

// renamedResultCols returns the aliases, by position, that qm's result
// columns render with when qm is a subquery: those that give the columns
// distinct names (see resultNames), and the plain column name of a
// table-qualified selector, which ClickHouse would otherwise name with its
// table, as in "staff.first_name". It returns nil if there are none.
func (qm *queryModel) renamedResultCols() map[int]string {
	names := qm.resultNames()
	var renamed map[int]string
	for i, col := range qm.Cols {
		_, qualified := col.(*ast.TblColSelectorNode)
		if names[i] == "" || (names[i] == naturalName(col) && (!qualified || col.Alias() != "")) {
			continue
		}
		if renamed == nil {
			renamed = map[int]string{}
		}
		renamed[i] = names[i]
	}
	return renamed
}

// naturalName returns the name of the result column col, as rendered
// without renaming: its alias, or its column name. It's empty if unknown.
func naturalName(col ast.ResultColumn) string {
	if col.Alias() != "" {
		return col.Alias()
	}
	switch col := col.(type) {
	case *ast.ColSelectorNode:
		return col.ColName()
	case *ast.TblColSelectorNode:
		return col.ColName()
	default:
		return ""
	}
}

// subqueryCols returns a description of qm's result columns, for a query
// that reads from qm as a subquery. The caller sets its Alias and Tables.
func (qm *queryModel) subqueryCols() *render.SubqueryCols {
	if len(qm.Cols) == 0 {
		switch {
		case len(qm.Joins) > 0:
			return &render.SubqueryCols{SelectsJoin: true}
		case qm.Inner != nil:
			return qm.Inner.subqueryCols()
		default:
			return &render.SubqueryCols{SingleTable: true}
		}
	}

	names := qm.resultNames()
	cols := map[string]string{}

	// An unqualified selector names a result column first: after
	// ".actor_id:first_name", ".first_name" is the actor_id column.
	for _, name := range names {
		if name != "" {
			cols["."+name] = name
		}
	}

	// A result column that's renamed to keep names distinct is still found
	// by its own name.
	for i, col := range qm.Cols {
		if natural := naturalName(col); natural != "" && natural != names[i] {
			if _, ok := cols["."+natural]; !ok {
				cols["."+natural] = names[i]
			}
		}
	}

	// A selector can also name the source column of a result column.
	bare := map[string]bool{}
	sources := map[string]string{}
	for i, col := range qm.Cols {
		if src := selectorColName(col); src != "" {
			if _, ok := sources[src]; !ok {
				sources[src] = names[i]
			}
		}

		switch col := col.(type) {
		case *ast.ColSelectorNode:
			if _, ok := cols["."+col.ColName()]; !ok {
				cols["."+col.ColName()] = names[i]
			}
			bare[col.ColName()] = true
		case *ast.TblColSelectorNode:
			key := col.TblName() + "." + col.ColName()
			if prev, ok := cols[key]; ok && prev != names[i] {
				cols[key] = "" // Ambiguous.
			} else {
				cols[key] = names[i]
			}
		}
	}

	return &render.SubqueryCols{Cols: cols, Bare: bare, Sources: sources, SingleTable: !qm.joins()}
}

// joins returns true if qm, or any of its subqueries, joins tables.
func (qm *queryModel) joins() bool {
	return len(qm.Joins) > 0 || (qm.Inner != nil && qm.Inner.joins())
}

// isCrossSource returns true if qm, or any of its subqueries, joins tables
// from more than one source.
func (qm *queryModel) isCrossSource() bool {
	if qm.Inner != nil && qm.Inner.isCrossSource() {
		return true
	}
	if qm.Table == nil || len(qm.Joins) == 0 {
		return false
	}
	jc := &joinClause{leftTbl: qm.Table, joins: qm.Joins}
	return !jc.isSingleSource()
}

// buildQueryModel creates a queryModel instance from the AST. If the query
// needs subqueries, the returned model reads from a chain of one or more
// inner models: see planQuery.
func buildQueryModel(qc *QueryContext, a *ast.AST) (*queryModel, error) {
	if len(a.Segments()) == 0 {
		return nil, errz.Errorf("invalid query: no segments")
	}

	chunks, err := planQuery(a)
	if err != nil {
		return nil, err
	}

	var (
		qm *queryModel

		// lostOrder is an order_by whose ordering didn't reach the outer
		// query, because a subquery doesn't select its columns, or a
		// grouped query doesn't select or group by them.
		lostOrder *ast.OrderByNode
	)
	for _, chunk := range chunks {
		outer, err := buildSingleQueryModel(qc, chunk, qm)
		if err != nil {
			return nil, err
		}

		if inner := outer.Inner; inner != nil && inner.OrderBy != nil && outer.OrderBy == nil {
			// The subquery's rows are ordered, and the outer query keeps
			// that order: a subquery's row order isn't kept by SQL, and a
			// subquery without a row range doesn't render its ORDER BY. A
			// SELECT DISTINCT can only sort on columns that it selects. A
			// query that aggregates can only sort on columns that it selects
			// or groups by: it then sorts its groups, as a single SELECT
			// does.
			if cols, ok := inner.orderResultCols(); ok &&
				((outer.Distinct == nil && !outer.aggregates()) || outer.selectsAll(cols) ||
					(outer.Distinct == nil && outer.groupsBy(cols))) {
				outer.OrderBy = inner.OrderBy
				outer.orderFromInner = true
				outer.orderCols = cols
			}
		}

		if inner := outer.Inner; inner != nil && inner.OrderBy != nil && inner.Range == nil &&
			outer.OrderBy != inner.OrderBy {
			// The subquery doesn't render its ORDER BY, and the ordering
			// didn't move out of it.
			lostOrder = inner.OrderBy
		}
		switch {
		case (outer.aggregates() && outer.GroupBy == nil) || (outer.OrderBy != nil && !outer.orderFromInner):
			// The ordering no longer matters: the query returns one row, or
			// sorts its rows itself. A query that groups its rows returns
			// its groups in no order.
			lostOrder = nil
		case lostOrder != nil && outer.Range != nil:
			return nil, errz.Errorf(
				"invalid query: the ordering of {%s} can't reach the row range {%s}: "+
					"a segment between them doesn't select its columns",
				lostOrder.Text(), outer.Range.Text(),
			)
		}

		qm = outer
	}

	return qm, nil
}

// buildSingleQueryModel creates a queryModel instance from the AST, treating
// it as a single query. If inner is non-nil, the query reads from inner.
func buildSingleQueryModel(qc *QueryContext, a *ast.AST, inner *queryModel) (*queryModel, error) {
	if len(a.Segments()) == 0 {
		return nil, errz.Errorf("invalid query: no segments")
	}

	var (
		ok   bool
		err  error
		insp = ast.NewInspector(a)
		qm   = &queryModel{AST: a, Inner: inner}
	)

	qm.Table = insp.FindFirstTableSelector()
	if err = specifyTableFully(qc, qm.Table); err != nil {
		return nil, err
	}

	if qm.Joins, err = insp.FindJoins(); err != nil {
		return nil, err
	}
	for _, join := range qm.Joins {
		if err = specifyTableFully(qc, join.Table()); err != nil {
			return nil, err
		}
	}

	if len(qm.Joins) > 0 && qm.Table == nil && qm.Inner == nil {
		return nil, errz.Errorf("invalid query: join doesn't have a preceding table selector")
	}

	if qm.Range, err = insp.FindRowRangeNode(); err != nil {
		return nil, err
	}

	seg, err := insp.FindColExprSegment()
	if err != nil {
		return nil, err
	}

	if seg != nil {
		var colExprs []ast.ResultColumn
		if colExprs, ok = langz.TypedSlice[ast.ResultColumn](seg.Children()...); !ok {
			return nil, errz.Errorf("segment children contained elements that were not of type %T: %s",
				ast.ResultColumn(nil), seg.Text())
		}

		qm.Cols = colExprs
	}

	whereClauses, err := insp.FindWhereClauses()
	if err != nil {
		return nil, err
	}

	if len(whereClauses) > 1 {
		return nil, errz.Errorf("only one WHERE clause is supported, but found %d", len(whereClauses))
	} else if len(whereClauses) == 1 {
		qm.Where = whereClauses[0]
	}

	if qm.GroupBy, err = insp.FindGroupByNode(); err != nil {
		return nil, err
	}

	if qm.Having, err = insp.FindHavingNode(); err != nil {
		return nil, err
	}
	if qm.Having != nil && qm.GroupBy == nil {
		return nil, errz.Errorf("having() clause requires preceding group_by() clause")
	}

	if qm.Distinct, err = insp.FindUniqueNode(); err != nil {
		return nil, err
	}
	if qm.OrderBy, err = insp.FindOrderByNode(); err != nil {
		return nil, err
	}
	if qm.OrderBy != nil && seg != nil {
		after := func(segs []*ast.SegmentNode) bool {
			return slices.Index(segs, seg) <
				slices.IndexFunc(segs, func(s *ast.SegmentNode) bool { return s == qm.OrderBy.Parent() })
		}
		qm.orderAfterProj = after(a.Segments())
		if orig, isAST := seg.Parent().(*ast.AST); isAST {
			// The plan moved the order_by after the projection (see
			// alignGroupBy): in the query as written, it precedes it.
			qm.orderMoved = qm.orderAfterProj && !after(orig.Segments())
		}
	}

	if qm.GroupBy != nil && seg != nil {
		qm.groupBeforeProj = slices.Index(a.Segments(), seg) >
			slices.IndexFunc(a.Segments(), func(s *ast.SegmentNode) bool { return s == qm.GroupBy.Parent() })
	}

	return qm, nil
}

// specifyTableFully sets the handle, catalog and schema for tbl, if
// possible. If tbl is nil, this is a no-op.
func specifyTableFully(qc *QueryContext, tbl *ast.TblSelectorNode) error {
	if tbl == nil {
		return nil
	}

	if tbl.Handle() == "" {
		// It's possible that there's no active source: this
		// is effectively a no-op in that case.
		tbl.SetHandle(qc.Collection.ActiveHandle())
	}

	if tbl.Handle() != "" {
		// Check if the source has catalog and schema overrides set,
		// and if so, update tbl with those values.
		src, err := qc.Collection.Get(tbl.Handle())
		if err != nil {
			return err
		}

		tfq := tbl.Table()
		if src.Catalog != "" {
			tfq.Catalog = src.Catalog
		}
		if src.Schema != "" {
			tfq.Schema = src.Schema
		}
		tbl.SetTable(tfq)
	}

	return nil
}
