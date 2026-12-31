package libsq

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/driver"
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

	// projSeg is the segment of the query's projection, Cols, or nil.
	projSeg *ast.SegmentNode

	// rowNumOrderAliases maps an ambiguous group key to the result column
	// that supplies its ordering, if the input has no column of that name.
	rowNumOrderAliases map[string]int

	// askedCols holds what the database answered about a name in the group_by
	// or having that a result column has too: the column of that name that the
	// query reads, or nil if there's none. The key is the name in lower case.
	// See resolveTakenNames.
	askedCols map[string]*inputCol

	// orderCols holds the columns of the subquery that the query sorts on,
	// if orderFromInner or orderOutOfInner is true.
	orderCols []render.OrderCol

	// hiddenOrderCols are extra SQL result columns for carrying an order
	// through a projection. They are outside the SLQ column scope.
	hiddenOrderCols []hiddenOrderCol

	// rowNumCols holds the columns of the subquery that the rows are ordered
	// on, if the query can't sort on them itself, as a SELECT DISTINCT that
	// doesn't select them. The window of rownum() still sorts on them: it
	// numbers the subquery's rows in their order.
	rowNumCols []render.OrderCol

	// orderFromInner is true if OrderBy is Inner's, or an inner subquery's,
	// moved out of the subquery. The query sorts on orderCols.
	orderFromInner bool

	// orderOutOfInner is true if OrderBy is the query's own, and names the
	// columns that the subquery's projection reads: it's written before that
	// projection, and the plan moved it after the projection, and after a
	// unique or a row range that separates the two. See resolveMovedOrder.
	// The query sorts on orderCols.
	orderOutOfInner bool

	// orderAfterProj is true if the order_by follows the projection in the
	// pipeline: it refers to the projection's result columns, rather than
	// to the columns that the projection reads.
	orderAfterProj bool

	// orderMoved is true if the order_by follows the projection only
	// because the plan moved it there (see alignGroupBy): it's written
	// between a group_by and the aggregate projection that the group_by
	// groups. It sorts the groups, on the columns that an order_by before
	// the projection sorts on: see orderBeforeProj. If the plan moved it to
	// a later query than the projection's, that query's orderOutOfInner is
	// set instead.
	orderMoved bool

	// groupBeforeProj is true if the group_by precedes the projection in the
	// pipeline: it refers to the columns that the projection reads, rather
	// than to the projection's result columns.
	groupBeforeProj bool

	// havingBeforeProj is true if the having precedes the projection in the
	// pipeline: as for groupBeforeProj.
	havingBeforeProj bool

	// resultColsFirst is true if the database that executes the query binds a
	// name in a GROUP BY or HAVING to a result column first: see
	// render.Renderer.ResultColsFirst.
	resultColsFirst bool
}

type hiddenOrderCol struct {
	name   string
	source inputCol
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

// colsLevel returns the query whose result columns are qm's: qm itself, or
// if qm selects every column of a subquery, and joins no table, the query
// inside it of which that isn't true. See subqueryCols.
func (qm *queryModel) colsLevel() *queryModel {
	for len(qm.Cols) == 0 && len(qm.Joins) == 0 && qm.Inner != nil {
		qm = qm.Inner
	}
	return qm
}

// joinsLeftTableName returns true if qm's result columns include every
// column of a join whose joined table has the name of qm's left table: qm,
// or a query inside it whose columns it selects all of, is such a join. A
// query with a projection hides the joins inside it.
func (qm *queryModel) joinsLeftTableName() bool {
	name := qm.sourceAlias()
	for m := qm.colsLevel(); len(m.Cols) == 0; m = m.Inner.colsLevel() {
		if m.joinsTable(name) {
			return true
		}
		if m.Inner == nil {
			break
		}
	}
	return false
}

// sourceAlias returns the alias or name of qm.sourceTable, which is the
// alias given to qm when it's rendered as a subquery. If there's no table, it
// returns subqueryAlias.
func (qm *queryModel) sourceAlias() string {
	tbl := qm.sourceTable()
	if tbl == nil {
		return subqueryAlias
	}
	return tbl.TblAliasOrName()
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
		names = append(names, tbl.Table())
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

// numbersRows returns true if qm's projection holds rownum().
func (qm *queryModel) numbersRows() bool {
	for _, col := range qm.Cols {
		if ast.HasFunc(col, (*ast.FuncNode).IsRowNum) {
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
	return distinctNames(names)
}

// distinctNames returns names, the names of a query's result columns by
// position, with each repeated name renamed, so that the query can render
// as a subquery: a repeated name, as in ".a.first_name, .b.first_name",
// gets a suffix, "first_name_1", as sq's result columns do. An empty name
// isn't known, and stays empty. Names are compared case-insensitively:
// SQLite, for one, matches column names that way, even quoted.
func distinctNames(names []string) []string {
	names = slices.Clone(names)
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
// reads, though a result column takes that name: see resolver.orderRef.
func (qm *queryModel) orderBeforeProj() bool {
	return !qm.orderAfterProj || qm.orderMoved
}

// sortsOnInnerCols returns true if qm sorts on orderCols, the columns of the
// subquery that it reads from, rather than on the names of its order_by.
func (qm *queryModel) sortsOnInnerCols() bool {
	return qm.orderFromInner || qm.orderOutOfInner
}

// orderResultCols returns the columns that carry qm's order to its reader.
// When both SELECTs can carry an extra column, it retains omitted input keys
// as hidden columns. The hidden columns are added only if every term survives.
func (qm *queryModel) orderResultCols(carry bool) ([]render.OrderCol, bool) {
	var addHidden func(inputCol) string
	var hidden []hiddenOrderCol
	names := qm.resultNames()
	if carry && qm.canCarryHiddenOrder() && len(names) > 0 && !slices.Contains(names, "") {
		addHidden = func(col inputCol) string {
			for _, hc := range hidden {
				if hc.source == col {
					return hc.name
				}
			}
			if len(hidden) == 0 {
				// Keep the generated aliases distinct from source names too.
				if qm.Inner != nil {
					names = append(names, qm.Inner.resultNames()...)
				}
				for _, sel := range ast.NewInspector(qm.AST).FindNodes(reflect.TypeFor[ast.Selector]()) {
					if name := selectorColName(sel); name != "" {
						names = append(names, name)
					}
				}
			}
			names = distinctNames(append(names, "sq_order"))
			name := names[len(names)-1]
			hidden = append(hidden, hiddenOrderCol{name: name, source: col})
			return name
		}
	}
	cols, ok := qm.resolveOrderResultCols(addHidden)
	if ok {
		qm.hiddenOrderCols = hidden
	}
	return cols, ok
}

// canCarryHiddenOrder reports whether hidden columns can pass through this
// SELECT without affecting a join, grouping, or deduplication.
func (qm *queryModel) canCarryHiddenOrder() bool {
	return qm.Distinct == nil && len(qm.Joins) == 0 && !qm.aggregates()
}

func (qm *queryModel) hasHiddenOrderCol(name string) bool {
	return slices.ContainsFunc(qm.hiddenOrderCols, func(col hiddenOrderCol) bool { return col.name == name })
}

// resolveOrderResultCols resolves each term as the ORDER BY renders it.
func (qm *queryModel) resolveOrderResultCols(addHidden func(inputCol) string) ([]render.OrderCol, bool) {
	cols := make([]render.OrderCol, 0, len(qm.OrderBy.Terms()))
	if qm.sortsOnInnerCols() {
		for _, oc := range qm.orderCols {
			// qm sorts on the subquery's column, which it needn't select. A
			// copy of the column that it does select holds the ordering too.
			name := ""
			for _, c := range qm.Inner.copiesOf(oc.Name) {
				if got, ok := qm.resultColOf(c); ok && !qm.Inner.hasHiddenOrderCol(c) {
					name = got
					break
				}
			}
			if name == "" && addHidden != nil {
				name = addHidden(inputCol{name: oc.Name})
			}
			if name == "" {
				return nil, false
			}
			if !slices.ContainsFunc(cols, func(c render.OrderCol) bool { return c.Name == name }) {
				cols = append(cols, render.OrderCol{Name: name, Direction: oc.Direction})
			}
		}
		return cols, true
	}

	r := qm.resolver()
	beforeProj := qm.orderBeforeProj()
	for _, term := range qm.OrderBy.Terms() {
		sel := term.Selector()
		ref := colRef{}
		if len(qm.Cols) > 0 {
			ref = r.orderRef(sel, beforeProj)
		}

		var name string
		switch ref.kind {
		case refResult:
			name = r.names[ref.result]
		case refInput:
			if i := r.resultOfInput(ref.input); i >= 0 {
				name = r.names[i]
			} else if addHidden != nil && (r.sc == nil || r.sc.Cols != nil) {
				name = addHidden(ref.input)
			}
		case refUnknown, refName:
			name = qm.orderColByName(r, sel, beforeProj)
		}
		if name == "" {
			return nil, false
		}
		if slices.ContainsFunc(cols, func(c render.OrderCol) bool { return c.Name == name }) {
			// An earlier term sorts on the column: SQL Server rejects a
			// column that's repeated in ORDER BY.
			continue
		}
		cols = append(cols, render.OrderCol{Name: name, Direction: term.Direction()})
	}
	return cols, true
}

// checkOrderNames checks the scope of ORDER BY selectors before the order is
// moved or discarded. It checks column names when the subquery exposes them.
func (qm *queryModel) checkOrderNames() error {
	if qm.OrderBy == nil || qm.sortsOnInnerCols() {
		// An ordering that moved out of the subquery, or out of the query
		// that its order_by is written in, names the columns of the query
		// that it moved out of, which had them: see resolveMovedOrder.
		return nil
	}
	if qm.Inner == nil {
		for _, term := range qm.OrderBy.Terms() {
			if sel, ok := term.Selector().(*ast.TblColSelectorNode); ok && !qm.readsTable(sel.TblName()) {
				return errz.Errorf("invalid query: column {%s} names an unknown table", sel.Text())
			}
		}
		return nil
	}

	r := qm.resolver()

	// The subquery's columns aren't known if it selects every column of a
	// table, or of a join.
	known := r.sc.Cols != nil
	for _, term := range qm.OrderBy.Terms() {
		var tbl, col string
		switch sel := term.Selector().(type) {
		case *ast.ColSelectorNode:
			col = sel.ColName()
			if !known || r.resultNamed(col) >= 0 || len(qm.Joins) > 0 {
				// A result column, or possibly a joined table's column.
				continue
			}
			if _, isKey := r.groupKeyNamed(col); isKey {
				// The group key of that name, whatever the subquery's
				// column that holds it: see resolver.orderRef.
				continue
			}
		case *ast.TblColSelectorNode:
			tbl, col = sel.TblName(), sel.ColName()
			switch {
			case r.sc.Tables[tbl] && known:
			case r.sc.Tables[tbl], qm.joinsTable(tbl):
				// A column that isn't known, or a joined table's column,
				// which the database checks. The tables are known.
				continue
			default:
				return errz.Errorf("invalid query: column {%s} isn't selected by the subquery", sel.Text())
			}
		default:
			continue
		}

		if _, err := r.sc.Resolve(term.Selector(), tbl, col); err != nil {
			return err
		}
	}
	return nil
}

// orderColByName returns the name of qm's result column that the order_by
// selector sel sorts on, for a selector that the resolver r can't place, or
// for qm that has no projection: the result column of that name, or else
// the one that selects a column of that name. It returns empty if there's
// none.
func (qm *queryModel) orderColByName(r *resolver, sel ast.Node, beforeProj bool) string {
	if qm.Inner != nil {
		// A selector that the projection selects, such as a joined table's
		// column.
		for i, c := range qm.Cols {
			if sameCol(r.sc, c, sel) && r.names[i] != "" {
				return r.names[i]
			}
		}
		if sub, isSub, err := r.sc.ColName(sel); err == nil && isSub {
			name, _ := qm.resultColOf(sub)
			return name
		}
		return ""
	}

	var tbl, col string
	switch sel := sel.(type) {
	case *ast.ColSelectorNode:
		col = sel.ColName()
	case *ast.TblColSelectorNode:
		tbl, col = sel.TblName(), sel.ColName()
	default:
		return ""
	}

	sc := qm.subqueryCols()
	name, err := sc.Resolve(sel, tbl, col)
	if err != nil && beforeProj && tbl == "" && len(qm.Cols) > 0 {
		sc.BySource = true
		name, err = sc.Resolve(sel, tbl, col)
	}
	if err != nil {
		return ""
	}
	return name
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

// resolveMovedOrder sets qm.orderCols, if the plan moved qm's order_by out
// of the query that it's written in. That's an order_by between a group_by
// and the aggregate projection that the group_by groups (see alignGroupBy),
// after a unique or a row range that's also written there: the plan moved
// them all after the projection, and the unique or the range puts the
// order_by in a later query, qm, which reads the grouped query as a
// subquery. For example:
//
//	group_by(.customer_id) | .[0:5] | order_by(.customer_id) | .customer_id:n, count:customer_id
//
// The order_by names the columns that the projection reads, as it does when
// no unique or row range separates the two: see resolver.orderRef. So a term
// that names a group key sorts on the result column that selects the key,
// n, though another result column has the key's name. It's an error if no
// result column selects the key. Any other name is a result column's.
func (qm *queryModel) resolveMovedOrder(ctx context.Context, p *pipeline) error {
	if qm.OrderBy == nil || qm.Inner == nil || qm.orderAfterProj {
		return nil
	}
	proj := qm.Inner.projection()
	if proj == nil || proj.projSeg == nil {
		return nil
	}

	// In the query as written, the order_by precedes the projection.
	orig, ok := proj.projSeg.Parent().(*ast.AST)
	if !ok {
		return nil
	}
	segs := orig.Segments()
	orderIdx := slices.IndexFunc(segs, func(s *ast.SegmentNode) bool { return s == qm.OrderBy.Parent() })
	if orderIdx < 0 || orderIdx > slices.Index(segs, proj.projSeg) {
		return nil
	}

	// Resolve the group key against the original input before mapping
	// the sort to a result column of the subquery.
	if err := proj.resolveRowNumGroupOrder(ctx, p, qm.OrderBy, true); err != nil {
		return err
	}
	r := proj.resolver()
	sc := subqueryScope(qm)
	cols := make([]render.OrderCol, 0, len(qm.OrderBy.Terms()))
	for _, term := range qm.OrderBy.Terms() {
		sel := term.Selector()
		var name string
		switch ref := r.orderRef(sel, true); ref.kind {
		case refResult:
			name = r.names[ref.result]
		case refInput:
			i := r.resultOfInput(ref.input)
			if i < 0 {
				return errz.Errorf("invalid query: column {%s} isn't selected by the subquery", sel.Text())
			}
			name = r.names[i]
		case refUnknown, refName:
			sub, isSub, err := sc.ColName(sel)
			switch {
			case err != nil:
				return err
			case !isSub:
				return errz.Errorf("invalid query: column {%s} isn't selected by the subquery", sel.Text())
			}
			name = sub
		}
		if slices.ContainsFunc(cols, func(c render.OrderCol) bool { return c.Name == name }) {
			// An earlier term sorts on the column: SQL Server rejects a
			// column that's repeated in ORDER BY.
			continue
		}
		cols = append(cols, render.OrderCol{Name: name, Direction: term.Direction()})
	}

	qm.orderCols, qm.orderOutOfInner = cols, true
	return nil
}

// projection returns the query whose projection gives qm's result columns:
// qm, or the subquery that qm selects all the columns of. It returns nil if
// there's no such projection: qm, or that subquery, selects all the columns
// of its tables.
func (qm *queryModel) projection() *queryModel {
	for m := qm; m != nil; m = m.Inner {
		switch {
		case len(m.Cols) > 0:
			return m
		case len(m.Joins) > 0:
			return nil
		}
	}
	return nil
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

// copiesOf returns the names of qm's result columns that hold the values of
// its result column name: name itself, and then any other that selects the
// same column, as b does in
//
//	.actor_id:a, .actor_id:b
func (qm *queryModel) copiesOf(name string) []string {
	names := []string{name}
	proj := qm.projection()
	if proj == nil {
		return names
	}

	r := proj.resolver()
	i := slices.Index(r.names, name)
	if i < 0 {
		return names
	}
	col, ok := r.inputOfResult(i)
	if !ok {
		return names
	}
	for j, other := range r.names {
		if j == i || other == "" {
			continue
		}
		if got, ok := r.inputOfResult(j); ok && got == col {
			names = append(names, other)
		}
	}
	return names
}

// keptOrderCols returns the columns of qm.Inner that qm's ORDER BY sorts on,
// so that qm keeps the subquery's ordering, which is on cols, or false if it
// can't keep it. A SELECT DISTINCT can only sort on columns that it selects.
// A query that aggregates can only sort on columns that it selects or groups
// by: it then sorts its groups, as a single SELECT does. Such a query sorts
// on a copy of a column that it can't sort on, if it can sort on the copy:
// see copiesOf.
func (qm *queryModel) keptOrderCols(cols []render.OrderCol) ([]render.OrderCol, bool) {
	if qm.Distinct == nil && !qm.aggregates() {
		return cols, true
	}

	r := qm.resolver()
	kept := make([]render.OrderCol, 0, len(cols))
	for _, col := range cols {
		copies := qm.Inner.copiesOf(col.Name)
		i := slices.IndexFunc(copies, func(name string) bool {
			if _, ok := qm.resultColOf(name); ok {
				return true
			}
			return qm.Distinct == nil && r.groupsBySubqueryCol(name)
		})
		if i < 0 {
			return nil, false
		}
		if !slices.ContainsFunc(kept, func(c render.OrderCol) bool { return c.Name == copies[i] }) {
			// SQL Server rejects a column that's repeated in ORDER BY.
			kept = append(kept, render.OrderCol{Name: copies[i], Direction: col.Direction})
		}
	}
	return kept, true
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
//
// A selector that names a table's column, such as ".actor.first_name", is
// the result column that holds that column, whatever the subqueries inside
// qm name it. In
//
//	.actor | .actor_id:first_name, .last_name:x | unique | .first_name, .x | unique
//
// the table's last_name is the column x, and its actor_id is the column
// first_name. The table's first_name isn't selected.
func (qm *queryModel) subqueryCols() *render.SubqueryCols {
	if len(qm.Cols) == 0 {
		switch {
		case len(qm.Joins) > 0:
			// A join that reads from a subquery selects its columns, if
			// another query reads it: see planChunk.checkJoin.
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
	sources := map[string]string{}
	sourceCols := map[string][]string{}
	tblCols := map[string][]string{}
	for i, col := range qm.Cols {
		if src := selectorColName(col); src != "" {
			setIfAbsent(sources, src, names[i])
			if names[i] != "" {
				sourceCols[src] = append(sourceCols[src], names[i])
			}
		}

		switch col := col.(type) {
		case *ast.ColSelectorNode:
			if _, ok := cols["."+col.ColName()]; !ok {
				cols["."+col.ColName()] = names[i]
			}
		case *ast.TblColSelectorNode:
			// The first result column that selects the table's column is
			// it. Any other holds the same values: see TblCols.
			key := col.TblName() + "." + col.ColName()
			if _, ok := cols[key]; !ok {
				cols[key] = names[i]
			}
			if names[i] != "" {
				tblCols[key] = append(tblCols[key], names[i])
			}
		}
	}

	sc := &render.SubqueryCols{
		Cols: cols, Sources: sources, SourceCols: sourceCols, TblCols: tblCols,
		SingleTable: !qm.joins(),
	}
	if qm.Inner == nil {
		return sc
	}

	// qm reads from a subquery, so its selectors name that subquery's
	// columns, which can hold a table's column under another name.
	in := subqueryScope(qm)
	if in.Cols == nil {
		return sc
	}

	r := newResolver(qm, in)
	sc.Inner, sc.InnerCols = in, map[string][]string{}
	for i := range qm.Cols {
		got, ok := r.inputOfResult(i)
		if !ok || got.tbl != "" || names[i] == "" {
			continue
		}
		sc.InnerCols[got.name] = append(sc.InnerCols[got.name], names[i])
	}
	return sc
}

// setIfAbsent sets m[key] to val, unless m has key.
func setIfAbsent(m map[string]string, key, val string) {
	if _, ok := m[key]; !ok {
		m[key] = val
	}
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
func (p *pipeline) buildQueryModel(ctx context.Context, a *ast.AST) (*queryModel, error) {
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
		outer, err := buildSingleQueryModel(p.qc, chunk, qm)
		if err != nil {
			return nil, err
		}
		if err = outer.resolveTakenNames(ctx, p); err != nil {
			return nil, err
		}
		if err = outer.resolveMovedOrder(ctx, p); err != nil {
			return nil, err
		}
		if !outer.sortsOnInnerCols() {
			if err = outer.resolveRowNumGroupOrder(ctx, p, outer.OrderBy, outer.orderBeforeProj()); err != nil {
				return nil, err
			}
		}

		if inner := outer.Inner; inner != nil && inner.OrderBy != nil {
			// A moved ORDER BY uses the subquery's alias. Check the original
			// names before that loses any table qualifiers.
			if err = inner.checkOrderNames(); err != nil {
				return nil, err
			}
			// The subquery's rows are ordered, and the outer query keeps
			// that order, if it can sort on the ordering's columns: a
			// subquery's row order isn't kept by SQL, and a subquery without
			// a row range doesn't render its ORDER BY. If the outer query
			// can't sort on them, as a SELECT DISTINCT that doesn't select
			// them, its rownum() still numbers the subquery's rows in their
			// order.
			outer.keepInnerOrder()
			if outer.OrderBy != inner.OrderBy {
				lostOrder = inner.OrderBy
			}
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
		case lostOrder != nil && outer.numbersRows() && len(outer.rowNumCols) == 0:
			// rownum() numbers the rows in their order, as a row range
			// takes them in it.
			return nil, errz.Errorf(
				"invalid query: the ordering of {%s} can't reach {rownum()}: "+
					"a segment between them doesn't select its columns",
				lostOrder.Text(),
			)
		}

		qm = outer
	}

	qm.discardUnusedOrderCols()
	return qm, nil
}

// resolveRowNumGroupOrder decides whether an ORDER BY on a group key names
// a rownum() alias. MySQL and MariaDB prefer an input column in GROUP BY
// but a result alias in ORDER BY. Resolve the name before the next SELECT
// decides which result columns carry the ordering (#1922).
func (qm *queryModel) resolveRowNumGroupOrder(ctx context.Context, p *pipeline,
	order *ast.OrderByNode, beforeProj bool,
) error {
	if order == nil || qm.GroupBy == nil || !qm.numbersRows() {
		return nil
	}
	r := qm.resolver()
	seen := map[string]bool{}
	for _, term := range order.Terms() {
		sel, ok := term.Selector().(*ast.ColSelectorNode)
		if !ok || seen[sel.ColName()] {
			continue
		}
		name := sel.ColName()
		seen[name] = true
		if !beforeProj && r.resultNamed(name) >= 0 {
			// The sort names the result column directly.
			continue
		}
		key := r.groupKeySelector(name, true)
		if key == nil || !r.groupRef(key, qm.groupBeforeProj, false).rowNumAlias {
			continue
		}
		alias, err := qm.rowNumGroupKeyIsAlias(ctx, p, name)
		if err != nil {
			return err
		}
		if alias {
			if qm.rowNumOrderAliases == nil {
				qm.rowNumOrderAliases = map[string]int{}
			}
			qm.rowNumOrderAliases[name] = r.aggregateNamedFold(name)
		}
	}
	return nil
}

// rowNumGroupKeyIsAlias checks a name only when the input columns are
// unknown. The input is a table or a SELECT * over a table or join.
func (qm *queryModel) rowNumGroupKeyIsAlias(ctx context.Context, p *pipeline, name string) (bool, error) {
	from, grip, err := qm.openInput(ctx, p)
	if err != nil || grip == nil || !p.rc.Renderer.RowNumGroupKey {
		return false, err
	}
	has, err := qm.inputHasCol(ctx, p, grip, from, name)
	return err == nil && !has, err
}

// openInput opens the source of the table that qm reads from, directly or
// through its subqueries, to ask it about the table's columns. It returns the
// table's FROM clause, and sets p.rc. The returned grip is nil if qm isn't
// executed on that source, or has none.
func (qm *queryModel) openInput(ctx context.Context, p *pipeline) (from string, grip driver.Grip, err error) {
	tbl := qm.sourceTable()
	if tbl == nil || qm.isCrossSource() {
		return "", nil, nil
	}
	if p.checkOnly {
		return "", nil, errNeedsMetadata
	}
	if p.isStaged(tbl.Handle()) {
		return "", nil, nil
	}
	if from, grip, err = p.prepareFromTable(ctx, tbl); err != nil {
		return "", nil, err
	}
	for m := qm; m != nil; m = m.Inner {
		for _, join := range m.Joins {
			if err = p.nameTables(grip, join.Table()); err != nil {
				return "", nil, err
			}
		}
	}
	return from, grip, nil
}

// inputHasCol asks the database whether qm's input has a column of the name:
// see render.Renderer.InputHasCol. The from and grip args are those that
// openInput returned. If qm reads from a subquery, the subquery must select all
// the columns of its input. If the table doesn't exist, and can still be created
// before the query is executed, the input is assumed to have the column.
func (qm *queryModel) inputHasCol(ctx context.Context, p *pipeline, grip driver.Grip, from, name string,
) (has bool, err error) {
	hasCol := p.rc.Renderer.InputHasCol
	if qm.Inner != nil {
		if joins := qm.Inner.colsLevel().Joins; len(joins) > 0 {
			if from, err = p.rc.Renderer.Join(p.rc, qm.sourceTable(), joins); err != nil {
				return false, err
			}
		}
		// SELECT * omits invisible columns that the table itself exposes.
		defer func(subquery string) { p.rc.Subquery = subquery }(p.rc.Subquery)
		p.rc.Subquery = "SELECT * " + from
		from = render.FromSubquery(p.rc, subqueryAlias)
	}
	hasSetup := len(p.qc.PreExecStmts) > 0 || len(p.qc.TxStmts) > 0
	if hasSetup && p.session != nil {
		// A temporary table can even shadow a permanent table. Check the
		// columns on the connection that will execute the query.
		if err = p.session.setup(ctx, grip, p.qc, true); err != nil {
			return false, err
		}
		return hasCol(ctx, p.session.conn, from, name)
	}
	db, err := grip.DB(ctx)
	if err != nil {
		return false, err
	}
	has, err = hasCol(ctx, db, from, name)
	if p.session == nil && errz.Has[*driver.NotExistError](err) {
		// SLQ2SQL never runs setup. If the table doesn't exist yet,
		// retain the input binding until ExecSLQ can resolve it.
		return true, nil
	}
	return has, err
}

// resolveTakenNames finds out what the names in qm's group_by and having mean
// that a result column has too, if the query doesn't show it: see
// resolver.unknownNames. It asks the database, and records the answers in
// qm.askedCols. Only a database that binds such a name to the result column
// needs that, in GROUP BY and HAVING (see render.Renderer.ResultColsFirst), or
// only in the arguments of a HAVING's functions (see
// render.Renderer.HavingArgsPreferResult). It's an error if more than one of the
// tables that qm joins has a column of the name.
func (qm *queryModel) resolveTakenNames(ctx context.Context, p *pipeline) error {
	if qm.GroupBy == nil && qm.Having == nil {
		return nil
	}
	rndr, err := p.nameRenderer(ctx, qm)
	if err != nil || rndr == nil {
		return err
	}
	qm.resultColsFirst = rndr.ResultColsFirst
	if !qm.resultColsFirst && !rndr.HavingArgsPreferResult {
		return nil
	}
	if err = qm.askTakenNames(ctx, p); err != nil {
		return err
	}
	if name, tbls := qm.resolver().ambiguousKeys(); name != "" {
		return errAmbiguousName(name, tbls[0], tbls[1])
	}
	return nil
}

// errAmbiguousName returns the error for a name in a group_by or having that a
// result column has, and that a column of each of the two tables has too.
func errAmbiguousName(name, tbl1, tbl2 string) error {
	return errz.Errorf("invalid query: column {.%s} is ambiguous: a result column has that name, "+
		"and so does a column of both {%s} and {%s}", name, tbl1, tbl2)
}

// askTakenNames implements resolveTakenNames: it sets qm.askedCols.
func (qm *queryModel) askTakenNames(ctx context.Context, p *pipeline) error {
	r := qm.resolver()
	names := r.unknownNames()
	if len(names) == 0 {
		return nil
	}
	qm.askedCols = map[string]*inputCol{}
	if r.inputsKnown() {
		// The query shows the names of the subquery's columns. Such a name is
		// one of them if it differs only in case.
		for _, name := range names {
			for _, col := range r.sc.Cols {
				if strings.EqualFold(col, name) {
					qm.askedCols[strings.ToLower(name)] = &inputCol{name: col}
				}
			}
		}
		return nil
	}
	if p.runsOnScratch(qm) {
		return qm.askSources(ctx, p, names)
	}

	from, grip, err := qm.openInput(ctx, p)
	if err != nil || grip == nil {
		return err
	}
	for _, name := range names {
		// The query reads from one table, or from a subquery.
		inputs := []inputCol{{name: name}}
		froms := []string{from}
		if qm.Inner == nil {
			inputs[0].tbl = qm.Table.TblAliasOrName()
		}
		for _, join := range qm.Joins {
			tbl := join.Table()
			joinFrom, err := p.rc.Renderer.FromTable(p.rc, tbl)
			if err != nil {
				return err
			}
			inputs = append(inputs, inputCol{tbl: tbl.TblAliasOrName(), name: name})
			froms = append(froms, joinFrom)
		}

		var found *inputCol
		for i := range inputs {
			has, err := qm.inputHasCol(ctx, p, grip, froms[i], name)
			switch {
			case err != nil:
				return err
			case !has:
			case found != nil:
				return errAmbiguousName(name, found.tbl, inputs[i].tbl)
			default:
				found = &inputs[i]
			}
		}
		qm.askedCols[strings.ToLower(name)] = found
	}
	return nil
}

// askSources implements askTakenNames for a query that the scratch database
// executes. The tables aren't there yet, so it asks their sources.
func (qm *queryModel) askSources(ctx context.Context, p *pipeline, names []string) error {
	// A column is named with the name that its table gets.
	if err := qm.disambiguateLevels(ctx); err != nil {
		return err
	}
	inputs, err := qm.sourceInputs(ctx, p)
	if err != nil {
		return err
	}
	for _, name := range names {
		var found *inputCol
		for _, in := range inputs {
			i := slices.IndexFunc(in.cols, func(col string) bool { return strings.EqualFold(col, name) })
			switch {
			case i < 0:
			case found != nil:
				return errAmbiguousName(name, found.tbl, in.tbl)
			default:
				found = &inputCol{tbl: in.tbl, name: in.cols[i]}
			}
		}
		qm.askedCols[strings.ToLower(name)] = found
	}
	return nil
}

// sourceInput is a table that a query reads, or the subquery that it reads from.
type sourceInput struct {
	// tbl is the table's name in the query, or empty for the subquery.
	tbl  string
	cols []string
}

// sourceInputs returns the tables that qm reads and joins, with the names of the
// columns that they have in their sources. If qm reads from a subquery, that's
// the first input.
func (qm *queryModel) sourceInputs(ctx context.Context, p *pipeline) ([]sourceInput, error) {
	var inputs []sourceInput
	if qm.Inner != nil {
		var subquery sourceInput
		if lvl := qm.Inner.colsLevel(); len(lvl.Cols) > 0 {
			subquery.cols = lvl.resultNames()
		} else {
			// The subquery selects all the columns of its own inputs.
			nested, err := lvl.sourceInputs(ctx, p)
			if err != nil {
				return nil, err
			}
			for _, in := range nested {
				subquery.cols = append(subquery.cols, in.cols...)
			}
		}
		inputs = append(inputs, subquery)
	}
	for _, tbl := range qm.levelTables() {
		cols, err := p.sourceColNames(ctx, tbl)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, sourceInput{tbl: tbl.TblAliasOrName(), cols: cols})
	}
	return inputs, nil
}

// runsOnScratch returns true if the scratch database executes qm, because qm
// joins tables of several sources, or because its source can't execute it.
func (p *pipeline) runsOnScratch(qm *queryModel) bool {
	tbl := qm.sourceTable()
	return tbl != nil && (qm.isCrossSource() || p.isStaged(tbl.Handle()))
}

// nameRenderer returns the renderer of the database that executes qm, to tell how
// it binds the names in qm's group_by and having. It returns nil if there's none,
// or if qm has no name that needs it.
//
// It doesn't open a SQL source. What executes a query on a document is only known
// once the document is ingested, so that's only done for a having with a name that
// the query doesn't settle.
func (p *pipeline) nameRenderer(ctx context.Context, qm *queryModel) (*render.Renderer, error) {
	tbl := qm.sourceTable()
	if tbl == nil || p.qc.Grips == nil {
		return nil, nil //nolint:nilnil
	}
	src, err := p.qc.Collection.Get(cmp.Or(tbl.Handle(), p.qc.Collection.ActiveHandle()))
	if err != nil {
		return nil, nil //nolint:nilerr,nilnil // Rendering reports it.
	}
	drvr, err := p.qc.Grips.DriverOf(src, p.qc.openModeFor(src))
	if err != nil {
		return nil, nil //nolint:nilerr,nilnil // Rendering reports it.
	}

	onScratch := p.runsOnScratch(qm)
	if sqlDrvr, ok := drvr.(driver.SQLDriver); ok && !onScratch {
		return sqlDrvr.Renderer(), nil
	}
	if len(qm.resolver().unknownNames()) == 0 {
		return nil, nil //nolint:nilnil
	}
	if p.checkOnly {
		return nil, errNeedsMetadata
	}
	if onScratch {
		if err = p.setJoinTarget(ctx); err != nil {
			return nil, err
		}
		return p.target.sqlDriver().Renderer(), nil
	}
	grip, err := p.openHandle(ctx, src.Handle)
	if err != nil {
		return nil, err
	}
	return grip.SQLDriver().Renderer(), nil
}

// discardUnusedOrderCols removes keys that were carried toward an outer query
// that couldn't keep the order. An inner SELECT needs them only to order a
// row range, number rows, or export the keys to its own reader.
func (qm *queryModel) discardUnusedOrderCols() {
	for m := qm.Inner; m != nil && m.Inner != nil; m = m.Inner {
		if m.Range == nil && !m.numbersRows() && len(m.hiddenOrderCols) == 0 {
			m.Inner.hiddenOrderCols = nil
		}
	}
}

// keepInnerOrder keeps the subquery's ordering for the SELECT or for rownum().
func (qm *queryModel) keepInnerOrder() {
	if qm.OrderBy != nil {
		return
	}
	cols, ok := qm.Inner.orderResultCols(qm.canCarryHiddenOrder())
	if !ok {
		return
	}
	if kept, keeps := qm.keptOrderCols(cols); keeps {
		qm.OrderBy = qm.Inner.OrderBy
		qm.orderFromInner = true
		qm.orderCols = kept
	} else if !qm.aggregates() {
		qm.rowNumCols = cols
	}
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
	setTableHandle(qc, qm.Table)

	if qm.Joins, err = insp.FindJoins(); err != nil {
		return nil, err
	}
	if inner != nil {
		for _, join := range qm.Joins {
			if err = join.BindSharedName(); err != nil {
				return nil, err
			}
		}
	}
	if len(qm.Joins) > 0 && qm.Table == nil && qm.Inner == nil {
		return nil, errz.New(msgJoinWithoutTable)
	}

	// A query that reads from a subquery has no table of its own: its leftmost
	// table is the one that the innermost subquery reads from.
	leftTbl := qm.sourceTable()
	for _, join := range qm.Joins {
		if leftTbl != nil && join.Table().Handle() == "" {
			// A join table without a handle belongs to the leftmost
			// table's source, not the active source.
			join.Table().SetHandle(leftTbl.Handle())
		}
		setTableHandle(qc, join.Table())
	}

	if qm.Range, err = insp.FindRowRangeNode(); err != nil {
		return nil, err
	}

	seg := insp.FindColExprSegment()
	if seg != nil {
		var colExprs []ast.ResultColumn
		if colExprs, ok = langz.TypedSlice[ast.ResultColumn](seg.Children()...); !ok {
			return nil, errz.Errorf("segment children contained elements that were not of type %T: %s",
				ast.ResultColumn(nil), seg.Text())
		}

		qm.Cols, qm.projSeg = colExprs, seg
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

	if seg != nil {
		precedes := func(clause ast.Node) bool {
			return slices.Index(a.Segments(), seg) >
				slices.IndexFunc(a.Segments(), func(s *ast.SegmentNode) bool { return s == clause.Parent() })
		}
		qm.groupBeforeProj = qm.GroupBy != nil && precedes(qm.GroupBy)
		qm.havingBeforeProj = qm.Having != nil && precedes(qm.Having)
	}

	return qm, nil
}

// setTableHandle sets tbl's handle to the active source's, if tbl has none and
// there's an active source. If tbl is nil, this is a no-op.
func setTableHandle(qc *QueryContext, tbl *ast.TblSelectorNode) {
	if tbl != nil && tbl.Handle() == "" {
		tbl.SetHandle(qc.Collection.ActiveHandle())
	}
}
