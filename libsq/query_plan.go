package libsq

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// segKind is the kind of an SLQ segment, for query planning.
type segKind int

const (
	// segOther is a segment that planning doesn't act on. It stays in
	// the current query.
	segOther segKind = iota

	// segSource is a handle or table selector, e.g. "@sakila.actor".
	segSource

	// segJoin is a join, e.g. "join(.film_actor, .actor_id)".
	segJoin

	// segWhere is a where clause.
	segWhere

	// segProject is a projection: column expressions, such as
	// ".first_name, count".
	segProject

	// segGroup is group_by or having. These group an aggregate projection,
	// the one before them or the one after them, rather than act on the
	// pipeline at their position: see planQuery and alignGroupBy.
	segGroup

	// segUnique is unique.
	segUnique

	// segOrderBy is order_by.
	segOrderBy

	// segRange is a row range, e.g. ".[0:5]".
	segRange
)

// keptCol is a column that a projection selects: the name of its table, or
// empty if the selector doesn't name the table, its name as written, and
// its name lowercased.
type keptCol struct {
	tbl, name, col string
}

// planChunk is a run of segments that renders as one SELECT.
type planChunk struct {
	// orderKeys holds the column names that the chunk's order_by sorts on,
	// and that it doesn't qualify with a table: a name, lowercased, maps to
	// its spellings. A term that names its table, such as
	// ".film_actor.film_id", can't be shadowed by a result column's name: see
	// shadowsOrderKey.
	orderKeys map[string][]string

	// projAliases holds the aliases of the chunk's most recent projection,
	// lowercased: a name maps to its spellings.
	projAliases map[string][]string

	// projCols holds the columns that the chunk's most recent projection
	// selects, by a column selector, with or without an alias.
	projCols []keptCol

	// projNames holds the names, lowercased, that a selector without a table
	// can name a result column of the chunk's most recent projection by: its
	// alias, or the name of the column that it selects, unless it selects
	// that column with its table, and under an alias. After
	// ".actor.actor_id:id", the column is ".id" or ".actor.actor_id", but not
	// ".actor_id". A result column whose name another one has is also named
	// as a subquery renames it: see distinctNames. It's nil if a result
	// column's name isn't known: an expression without an alias.
	projNames map[string]bool

	// projExact holds the names of projNames as they're written. A
	// subquery's columns are looked up by their exact names.
	projExact map[string]bool

	// projSelf holds the names of the table's columns that the chunk's most
	// recent projection selects under their own names, such as amount in
	// ".amount, .customer_id:n". A column of a subquery that the chunk reads
	// is one of them only if it holds the table's column of that name: see
	// inputSelf. In
	//
	//	.customer_id:amount, .amount:x | unique | .amount, .x | unique
	//
	// the second projection's amount is the customer's id.
	projSelf map[string]bool

	// inputNames holds the names, lowercased, of the columns that the chunk
	// reads, if they're known: the chunk reads from a subquery whose
	// projection gives them. It's nil if they aren't known, as for a table's
	// columns. The columns of a table that the chunk joins aren't known
	// either.
	inputNames map[string]bool

	// inputExact holds the names of inputNames as they're written: see
	// projExact.
	inputExact map[string]bool

	// inputSelf holds the names of the columns that the chunk reads, and
	// that hold the table's column of that name, if a projection gave the
	// chunk's input its columns: see projSelf. It's nil if the chunk reads a
	// table's columns.
	inputSelf map[string]bool

	// projSeg is the segment of the chunk's most recent projection, or nil.
	projSeg *ast.SegmentNode

	// projBinds holds the names that only the chunk's most recent projection
	// gives their meaning: without the projection, the name is another
	// column, or none. That's an alias, unless it's the alias of a column of
	// that name, as in ".x:x", and a column that the projection selects with
	// its table and without an alias, where the chunk's input could hold
	// another column under that name: see renames. A column of a join in the
	// chunk isn't one of them: see rebindsOrderKey.
	projBinds map[string]bool

	// orderBinds holds the names of projBinds that the chunk's order_by,
	// which follows its projection, sorts on.
	orderBinds []string

	segs []*ast.SegmentNode

	// rangeOffset is the offset of the chunk's row range, if any.
	rangeOffset int

	// has records which kinds of segment the chunk holds.
	has [segRange + 1]bool

	// readsSubquery is true if the chunk reads from the chunk before it.
	readsSubquery bool

	// innerJoins is true if a chunk before this one joins tables. Then the
	// subquery that it reads from can rename a column, to keep the names of
	// two tables' columns distinct. A join in this chunk can likewise make a
	// table-qualified projection's column name ambiguous.
	innerJoins bool

	// projPlain is true if the chunk's most recent projection holds only
	// column selectors without aliases.
	projPlain bool

	// projAgg is true if the chunk's most recent projection aggregates, or
	// numbers the rows: it reads more than one row.
	projAgg bool

	// projGroups is true if the chunk's most recent projection holds an
	// aggregate function, which a group_by can group.
	projGroups bool
}

// newPlanChunk returns a chunk that follows prev, the chunks before it.
func newPlanChunk(prev []*planChunk) *planChunk {
	c := &planChunk{readsSubquery: len(prev) > 0}

	// The chunk reads the result columns of the nearest projection before
	// it, unless a join after that projection adds a table's columns.
	for _, p := range slices.Backward(prev) {
		if p.has[segProject] {
			c.inputNames, c.inputExact, c.inputSelf = p.projNames, p.projExact, p.projSelf
		}
		if p.has[segProject] || p.has[segJoin] {
			break
		}
	}
	for _, p := range prev {
		if p.has[segJoin] {
			c.innerJoins = true
		}
	}
	return c
}

func (c *planChunk) add(seg *ast.SegmentNode, kind segKind) {
	switch kind {
	case segProject:
		c.addProject(seg)
	case segRange:
		if rr, ok := seg.Children()[0].(*ast.RowRangeNode); ok {
			c.rangeOffset = rr.Offset
		}
	case segOrderBy:
		if ob, ok := seg.Children()[0].(*ast.OrderByNode); ok {
			c.addOrderBy(ob)
		}
	case segOther, segSource, segJoin, segWhere, segGroup, segUnique:
	}
	c.segs = append(c.segs, seg)
	c.has[kind] = true
}

// addOrderBy records the columns that ob, the chunk's order_by, sorts on:
// see add.
func (c *planChunk) addOrderBy(ob *ast.OrderByNode) {
	c.orderKeys = map[string][]string{}
	c.orderBinds = nil
	for _, term := range ob.Terms() {
		sel, isBare := term.Selector().(*ast.ColSelectorNode)
		if !isBare {
			continue
		}

		// Databases such as SQLite match names case-insensitively.
		key := strings.ToLower(sel.ColName())
		c.orderKeys[key] = append(c.orderKeys[key], sel.ColName())
		if c.projSeg != nil && c.projBinds[sel.ColName()] && !slices.Contains(c.orderBinds, sel.ColName()) {
			c.orderBinds = append(c.orderBinds, sel.ColName())
		}
	}
}

// addProject records the projection seg as the chunk's most recent one: see
// add.
func (c *planChunk) addProject(seg *ast.SegmentNode) {
	c.projSeg = seg
	c.projPlain = isPlainProjection(seg)
	c.projAliases = map[string][]string{}
	c.projNames = map[string]bool{}
	c.projExact = map[string]bool{}
	c.projSelf = selfNamedCols(seg)
	if c.inputSelf != nil {
		// The projection reads a subquery's columns, which hold the table's
		// columns of their names only if the subquery kept those names.
		maps.DeleteFunc(c.projSelf, func(name string, _ bool) bool { return !c.inputSelf[name] })
	}
	c.projCols = nil
	c.projBinds = map[string]bool{}
	addAlias := func(name string) {
		key := strings.ToLower(name)
		c.projAliases[key] = append(c.projAliases[key], name)
	}
	addName := func(name string) {
		c.projNames[strings.ToLower(name)] = true
		c.projExact[name] = true
	}
	namesKnown := true
	natural := make([]string, 0, len(seg.Children()))
	for _, child := range seg.Children() {
		col, _ := child.(ast.ResultColumn)
		aliased := col != nil && col.Alias() != ""
		if col != nil {
			natural = append(natural, naturalName(col))
		}

		name := selectorColName(child)
		if name != "" {
			kc := keptCol{name: name, col: strings.ToLower(name)}
			if sel, ok := child.(*ast.TblColSelectorNode); ok {
				kc.tbl = sel.TblName()
			}
			c.projCols = append(c.projCols, kc)
			if kc.tbl == "" || !aliased {
				addName(name)
			}
		}

		if aliased {
			addAlias(col.Alias())
			addName(col.Alias())

			// An alias that's the name of the column that it selects gives
			// the name no other meaning: ".actor_id:actor_id", or
			// ".actor.actor_id:actor_id" where the chunk's input holds the
			// table's column under that name (see renames).
			binds := true
			switch sel := child.(type) {
			case *ast.ColSelectorNode:
				binds = name != col.Alias()
			case *ast.TblColSelectorNode:
				binds = name != col.Alias() || c.renames(sel.ColName())
			}
			if binds {
				c.projBinds[col.Alias()] = true
			}
			continue
		}
		if name == "" {
			// An expression without an alias: the database names it.
			namesKnown = false
		}
		if col, ok := child.(*ast.TblColSelectorNode); ok && c.renames(col.ColName()) {
			// The result column may be another column than the one that
			// its name selects.
			addAlias(col.ColName())
			if !c.has[segJoin] {
				c.projBinds[col.ColName()] = true
			}
		}
	}

	// A query that reads the chunk as a subquery reads a result column whose
	// name another one has under the name that the subquery gives it, such
	// as K_1 for the second column of ".actor_id:k, .first_name:K".
	for i, name := range distinctNames(natural) {
		if name != natural[i] {
			addName(name)
		}
	}
	if !namesKnown {
		c.projNames, c.projExact = nil, nil
	}
	c.projGroups = ast.HasFunc(seg, (*ast.FuncNode).IsAggregate)
	c.projAgg = ast.HasFunc(seg, func(fn *ast.FuncNode) bool {
		return fn.IsAggregate() || fn.FuncName() == ast.FuncNameRowNum
	})
}

// renames returns true if a table-qualified selector of the column name,
// such as ".payment.amount", could select another column of c's input than
// the one that the name alone selects, ".amount". A join's tables can each
// have a column of that name, and a subquery that joins holds them under
// distinct names. A subquery's projection can also hold the column under
// another name, and another column under that name, as in:
//
//	.payment | .customer_id:amount, .amount:x | unique | .payment.amount
func (c *planChunk) renames(name string) bool {
	return c.innerJoins || c.has[segJoin] || (c.inputNames != nil && !c.inputSelf[name])
}

// selfNamedCols returns the names of the columns that the projection seg
// selects under their own names: the first result column that selects the
// column has no alias, or its alias is the column's name, and no other
// result column has that name, in any case.
func selfNamedCols(seg *ast.SegmentNode) map[string]bool {
	count := map[string]int{}
	first := map[string]string{}
	for _, child := range seg.Children() {
		col, ok := child.(ast.ResultColumn)
		if !ok {
			continue
		}

		src := selectorColName(child)
		name := col.Alias()
		if name == "" {
			name = src
		}
		if name != "" {
			count[strings.ToLower(name)]++
		}
		if _, seen := first[src]; src != "" && !seen {
			first[src] = name
		}
	}

	self := map[string]bool{}
	for src, name := range first {
		if src == name && count[strings.ToLower(name)] == 1 {
			self[src] = true
		}
	}
	return self
}

// narrowed returns true if c holds a unique or a row range.
func (c *planChunk) narrowed() bool {
	return c.has[segUnique] || c.has[segRange]
}

// keeps returns true if c's projection selects every column that seg reads,
// so that a unique after the projection kept them. Without a projection, the
// chunk selects every column that it reads: if those are known (see
// inputExact), a name that isn't one of them isn't kept. A column is kept if
// a column selector of the projection selects it, whatever its alias, or if
// it's the alias of a result column. A table-qualified column is a
// different column from one that the projection qualifies with another
// table. Names are matched case-insensitively, as databases such as SQLite
// match them.
//
// In a chunk that reads from a subquery, a column is kept only by a
// selector that's written as the projection writes it: with or without its
// table, and in the same case. A subquery's columns are looked up by their
// exact names.
//
// A segment that reads another column doesn't join the chunk: it reads the
// chunk as a subquery, which doesn't select that column.
func (c *planChunk) keeps(seg *ast.SegmentNode) bool {
	if !c.has[segProject] {
		if c.inputExact == nil || c.has[segJoin] {
			return true
		}

		keepsAll := true
		_ = ast.NewWalker(seg).
			AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
				if !c.inputExact[n.(*ast.ColSelectorNode).ColName()] {
					keepsAll = false
				}
				return nil
			}).Walk()
		return keepsAll
	}

	// In a chunk that reads from a subquery, a name with its table and the
	// same name without it can be two columns: ".amount" is the subquery's
	// result column of that name, and ".payment.amount" is the column that
	// the subquery selected from that table, under any name. So can two
	// names that differ only in case.
	exact := c.readsSubquery
	kept := func(tbl, name string) bool {
		col := strings.ToLower(name)
		if tbl == "" && (slices.Contains(c.projAliases[col], name) || (!exact && len(c.projAliases[col]) > 0)) {
			return true
		}
		return slices.ContainsFunc(c.projCols, func(pc keptCol) bool {
			if exact {
				return pc.name == name && pc.tbl == tbl
			}
			return pc.col == col && (pc.tbl == tbl || pc.tbl == "" || tbl == "")
		})
	}

	keepsAll := true
	_ = ast.NewWalker(seg).
		AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
			if !kept("", n.(*ast.ColSelectorNode).ColName()) {
				keepsAll = false
			}
			return nil
		}).
		AddVisitor(reflect.TypeFor[*ast.TblColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
			if sel := n.(*ast.TblColSelectorNode); !kept(sel.TblName(), sel.ColName()) {
				keepsAll = false
			}
			return nil
		}).Walk()
	return keepsAll
}

// accepts returns true if seg, of kind, can be added to c without changing
// the query's result. SQL evaluates a SELECT's clauses in a fixed order
// (FROM and JOIN, WHERE, GROUP BY, HAVING, the projection, DISTINCT, ORDER
// BY, LIMIT), whereas SLQ applies its segments in pipeline order. Only
// unique and a row range are planned for: a segment after them that SQL
// would apply before them starts a new chunk. Otherwise, segments are
// combined into one SELECT, as they always were.
//
// For an aggregate projection, clauses are the group_by and having that are
// written after it, and that group it: see groupClausesAfter.
func (c *planChunk) accepts(seg *ast.SegmentNode, kind segKind, clauses []*ast.SegmentNode) bool {
	if kind == segProject && (c.narrowed() || c.readsSubquery) &&
		(c.unbindsOrderKey(seg, clauses...) || c.shadowsOrderKey(seg) || c.rebindsOrderKey(seg)) {
		// The chunk's order_by, which precedes the projection, sorts on a
		// column that the projection's alias would shadow in ORDER BY, or
		// that the projection would have it take from another table. Or it
		// sorts on a name that only the chunk's projection, which precedes
		// it, gives its meaning: see unbindsOrderKey.
		return false
	}

	if !c.narrowed() {
		if !c.readsSubquery {
			// The first chunk combines its segments into one SELECT, as
			// they always were.
			return true
		}

		// In a chunk that reads from a subquery, a where after an
		// aggregation or rownum(), or that refers to an alias of the
		// projection before it, and a join after an aggregation, read from
		// the projection as a subquery.
		switch kind {
		case segWhere:
			return !c.has[segGroup] && !c.projAgg && !refersToAny(seg, c.projAliases)
		case segJoin:
			return !c.has[segGroup] && !c.projAgg
		case segOther, segSource, segProject, segGroup, segUnique, segOrderBy, segRange:
			return true
		}
		return true
	}

	switch kind {
	case segWhere:
		// Filtering before a unique keeps the same distinct rows, if the
		// where reads only columns that the unique kept. Filtering before
		// an aggregation, or rownum(), doesn't. Nor can a where that
		// refers to an alias of the projection filter before it.
		return !c.has[segRange] && !c.has[segGroup] && !c.projAgg && !c.has[segWhere] &&
			!refersToAny(seg, c.projAliases) && c.keeps(seg)
	case segProject:
		if c.has[segUnique] {
			// DISTINCT applies to the projected columns.
			return false
		}
		if c.has[segProject] && (!c.projPlain || refersToAny(seg, c.projAliases) || !c.keeps(seg)) {
			// The projection could refer to the aliases or expressions of
			// the chunk's projection, which it would replace. A projection
			// of plain columns can also hold a table's column under the
			// name of another column that the chunk reads (see renames),
			// which seg would read instead. And seg would read a column
			// that the chunk's projection doesn't select from the chunk's
			// input, where the range's result doesn't have it.
			return false
		}
		// Projecting before a row range selects the same rows, unless the
		// projection aggregates, or numbers the rows of a range that doesn't
		// start at the first row.
		if ast.HasFunc(seg, (*ast.FuncNode).IsAggregate) {
			return false
		}
		return !c.has[segRange] || c.rangeOffset == 0 || !ast.HasFunc(seg, func(fn *ast.FuncNode) bool {
			return fn.FuncName() == ast.FuncNameRowNum
		})
	case segUnique, segRange:
		// SQL applies DISTINCT, then ORDER BY, then LIMIT.
		return !c.has[segRange]
	case segOrderBy:
		// An order_by after a unique sorts on the columns that the unique
		// kept.
		return !c.has[segRange] && (!c.has[segUnique] || c.keeps(seg))
	case segJoin:
		return false
	case segOther, segSource, segGroup:
		// planQuery places these without asking.
		return true
	default:
		return true
	}
}

// unbindsOrderKey returns true if c's order_by, which follows c's projection,
// sorts on a name that only that projection gives its meaning (see
// projBinds), and that the projection seg doesn't give to the same column,
// as z is in each of
//
//	.x, .y:z | order_by(.z) | .x, .l:z
//	.x, .y:z | order_by(.z) | .x
//
// The projection seg would replace the chunk's, and the ORDER BY would then
// sort on its z, or on no column. A projection that selects the column the
// same way, and under the same name, leaves the ORDER BY as it was, as in
//
//	.x, .y:z | order_by(.z, .w) | .x, .l:w, .y:z
//
// where the order_by sorts on w too, which only that projection defines.
//
// The projection seg can't replace the chunk's either if it, or one of
// clauses, the group_by and having that group it, reads another name that
// only the chunk's projection gives its meaning: see readsBound.
func (c *planChunk) unbindsOrderKey(seg *ast.SegmentNode, clauses ...*ast.SegmentNode) bool {
	if len(c.orderBinds) == 0 {
		return false
	}
	if slices.ContainsFunc(c.orderBinds, func(name string) bool { return !c.keepsBound(seg, clauses, name) }) {
		return true
	}
	return c.readsBound(seg, clauses)
}

// keepsBound returns true if the projection seg selects the result columns
// named name as c's projection does, so that the name means the same once seg
// has replaced that projection: they're written the same way.
//
// The name must then be that result column's alone. An order_by or a group_by
// that's written before a projection names a column that the projection reads
// first (see resolver.inputColOf), and seg would follow c's order_by. So the
// name isn't kept if the chunk reads a column of that name, as x is in
//
//	.actor_id:x, .first_name:y | unique | .y:x | order_by(.x) | .y:x
//
// where the order_by would sort on the subquery's x. Nor is it kept if seg, or
// one of clauses, the group_by and having that group it, selects a column of
// that name with its table, as in
//
//	join(.customer, .customer_id) | .payment.amount:x, .customer.first_name:amount
//
// which makes the name amount that table's column.
func (c *planChunk) keepsBound(seg *ast.SegmentNode, clauses []*ast.SegmentNode, name string) bool {
	if c.inputExact[name] || !slices.Equal(colsNamed(c.projSeg, name), colsNamed(seg, name)) {
		return false
	}
	return len(tablesNaming(seg, name)) == 0 && !slices.ContainsFunc(clauses, func(clause *ast.SegmentNode) bool {
		return len(tablesNaming(clause, name)) > 0
	})
}

// readsBound returns true if the projection seg, or one of clauses, the
// group_by and having that group it, reads a name that only c's projection
// gives its meaning (see projBinds). If seg replaced that
// projection, the name would be another column, or none, as l would be in
//
//	.x, .y:z, 1000-.x:l | order_by(.z) | .x, .y:z, .l
//
// where the first projection's l is computed, and the l that it reads is
// another column. A group_by or a having can also name a result column of
// seg: a name that seg selects as c's projection does is the same column
// either way, as z is in
//
//	.x, .y:z | order_by(.z) | group_by(.z) | .y:z, count
//
// A function's arguments read the rows' columns, as seg does.
func (c *planChunk) readsBound(seg *ast.SegmentNode, clauses []*ast.SegmentNode) bool {
	bound := func(sel *ast.ColSelectorNode) bool { return c.projBinds[sel.ColName()] }
	if slices.ContainsFunc(colSelectors(seg), bound) {
		return true
	}

	for _, clause := range clauses {
		named := bareSelectors(clause)
		for _, sel := range colSelectors(clause) {
			if bound(sel) && (!slices.Contains(named, sel) || !c.keepsBound(seg, clauses, sel.ColName())) {
				return true
			}
		}
	}
	return false
}

// displacesOrder returns true if the aggregate projection seg, whose group_by
// is written before it, and after c's order_by, would change the column that
// the order_by sorts on, if the two shared c's SELECT: see unbindsOrderKey
// and shadowsOrderKey. The group_by and any having are clauses. Where the
// columns that the chunk reads aren't known, a group_by and its projection
// share the order_by's SELECT, as they always have.
func (c *planChunk) displacesOrder(seg *ast.SegmentNode, clauses []*ast.SegmentNode) bool {
	if c.unbindsOrderKey(seg, clauses...) {
		return true
	}
	return c.inputNames != nil && !c.has[segJoin] && c.shadowsOrderKey(seg)
}

// colsNamed returns the text of each result column of the projection seg
// whose name is name: its alias, or the name of the column that it selects.
func colsNamed(seg *ast.SegmentNode, name string) []string {
	var cols []string
	for _, child := range seg.Children() {
		if col, ok := child.(ast.ResultColumn); ok && naturalName(col) == name {
			cols = append(cols, col.Text())
		}
	}
	return cols
}

// shadowsOrderKey returns true if an alias of the projection seg has the name
// of a column that c's order_by sorts on, and names without its table: see
// orderKeys. A name that isn't a column of the chunk's input doesn't count:
// the order_by can only name the projection's result column, as in
// "order_by(.n) | .customer_id, count:n". If the chunk reads a subquery whose
// columns are known, they're looked up by their exact names: after
// ".actor_id:x, .first_name:y", the alias X in
//
//	order_by(.X) | .x:id, .y:X
//
// has the name of no column, so the order_by names that result column, and
// shares the projection's SELECT.
//
// Nor does a column of a join that the projection names with its table, and
// with no other table, count, as in
//
//	join(.customer, .customer_id) | order_by(.payment_id) | .payment.payment_id:staff_id, .payment.staff_id:payment_id
//
// The order_by is then known to sort on that table's column, and the ORDER
// BY names it in full (see resolver.inputColOf), so the projection shares
// the order_by's SELECT. On its own, that SELECT would select every column
// of the join.
//
// Nor does a column of a subquery whose columns are known count, if the
// order_by also sorts on an alias that only the projection defines, as z is
// in
//
//	order_by(.x, .z) | .x:x, .y:z
//
// The order_by can't do without the projection, so the two share a SELECT,
// whose ORDER BY names the column x in full, as it does for a column of a
// table.
func (c *planChunk) shadowsOrderKey(seg *ast.SegmentNode) bool {
	for _, child := range seg.Children() {
		col, ok := child.(ast.ResultColumn)
		if !ok || col.Alias() == "" {
			continue
		}

		alias := col.Alias()
		for _, name := range c.orderKeys[strings.ToLower(alias)] {
			switch {
			case c.has[segJoin] && len(tablesNaming(seg, name)) == 1:
			case c.inputNames == nil || c.has[segJoin]:
				// The names of the columns that the chunk reads aren't
				// known. Databases such as SQLite match names
				// case-insensitively.
				return true
			case name == alias && c.inputExact[name] && !c.orderNeeds(seg):
				return true
			}
		}
	}
	return false
}

// orderNeeds returns true if c's order_by sorts on an alias that only the
// projection seg defines: the name of no column that the chunk reads, which
// are known. See shadowsOrderKey.
func (c *planChunk) orderNeeds(seg *ast.SegmentNode) bool {
	for _, child := range seg.Children() {
		col, ok := child.(ast.ResultColumn)
		if !ok || col.Alias() == "" || c.inputExact[col.Alias()] {
			continue
		}
		if slices.Contains(c.orderKeys[strings.ToLower(col.Alias())], col.Alias()) {
			return true
		}
	}
	return false
}

// rebindsOrderKey returns true if the projection seg would change the table
// whose column c's order_by sorts on. In a chunk that joins tables, a name
// that the order_by doesn't qualify with a table is the column of the table
// that the chunk's projection qualifies it with. In
//
//	join(.customer, .customer_id) | .customer.store_id, .payment.payment_id
//	  | order_by(.store_id) | .[0:3] | .staff.store_id
//
// the order_by sorts on customer's store_id. A projection that qualifies the
// name with another table, or with none, would replace the chunk's
// projection, and so have the ORDER BY name another column: it reads the
// chunk as a subquery instead. So does any projection, if the chunk's
// projection qualifies the name with more than one table.
func (c *planChunk) rebindsOrderKey(seg *ast.SegmentNode) bool {
	if !c.has[segJoin] || c.projSeg == nil {
		return false
	}

	for _, names := range c.orderKeys {
		for _, name := range names {
			tbls := tablesNaming(c.projSeg, name)
			switch {
			case len(tbls) == 0:
			case len(tbls) > 1, !slices.Equal(tbls, tablesNaming(seg, name)):
				return true
			}
		}
	}
	return false
}

// planQuery splits a's segments into chunks, each of which renders as one
// SELECT. Each chunk after the first reads from the one before it, as a
// subquery. A chunk ends where a segment that follows a unique or a row
// range must apply after them, but SQL would apply it before them. For
// example:
//
//	.actor | .first_name | unique | count
//
// has two chunks: ".actor | .first_name | unique" and "count". SQL applies
// an aggregate before DISTINCT, so the count reads from a subquery.
//
// Only unique and a row range are planned for: a query that has neither is
// one chunk, the query itself, and renders as one SELECT.
//
// The group_by and having segments group an aggregate projection: the
// previous projection, if it aggregates, or else the next projection, if it
// aggregates: see alignGroupBy. Without an aggregate projection, a group_by
// applies at its position.
func planQuery(a *ast.AST) ([]*ast.AST, error) {
	segs := a.Segments()
	if !slices.ContainsFunc(segs, func(seg *ast.SegmentNode) bool {
		kind := classifySegment(seg)
		return kind == segUnique || kind == segRange
	}) {
		return []*ast.AST{a}, nil
	}

	segs = alignGroupBy(segs)
	chunks := []*planChunk{newPlanChunk(nil)}
	projChunk := -1 // Index of the chunk with the most recent projection.

	// groupChunk is the index of the chunk that holds a group_by that groups
	// the aggregate projection after it, until that projection is placed, or
	// -1. Only a having can come between the two: see alignGroupBy.
	groupChunk := -1

	for i, seg := range segs {
		kind := classifySegment(seg)
		cur := chunks[len(chunks)-1]

		switch kind {
		case segOther:
			cur.add(seg, kind)
			continue
		case segGroup:
			switch {
			case groupChunk >= 0:
				// A having after the group_by.
				chunks[groupChunk].add(seg, kind)
			case projChunk >= 0 && chunks[projChunk].projGroups:
				// The grouping applies with the aggregate projection.
				chunks[projChunk].add(seg, kind)
			default:
				// The grouping applies here: with the aggregate projection
				// after it, if there is one. That projection would replace
				// the chunk's, which gives the chunk's order_by its column,
				// as z in
				//
				//	.x, .y:z, .l | order_by(.z) | group_by(.l) | .l, count:z
				//
				// So the two read the order_by's SELECT as a subquery, as
				// the projection does without a group_by before it: see
				// accepts. They do so too if the projection's alias has the
				// name of a column that the order_by sorts on, where the
				// chunk's columns are known, as y in
				//
				//	.x, .y, .l | order_by(.y) | group_by(.l) | .l:y, count
				groups := nextProjectionAggregates(segs, i)
				displaces := groups && cur.readsSubquery &&
					cur.displacesOrder(nextProjection(segs, i), groupClauses(segs, i))
				if cur.narrowed() || displaces {
					cur = newPlanChunk(chunks)
					chunks = append(chunks, cur)
				}
				cur.add(seg, kind)
				if groups {
					groupChunk = len(chunks) - 1
				}
			}
			continue
		case segSource:
			if len(chunks) > 1 {
				return nil, errz.Errorf("invalid query: table selector {%s} can't follow a subquery",
					seg.Text())
			}
			cur.add(seg, kind)
			continue
		case segProject:
			if groupChunk >= 0 {
				// The aggregate projection that the group_by before it
				// groups: it applies with the group_by.
				chunks[groupChunk].add(seg, kind)
				projChunk, groupChunk = groupChunk, -1
				continue
			}
		case segJoin, segWhere, segUnique, segOrderBy, segRange:
		}

		var clauses []*ast.SegmentNode
		if kind == segProject {
			clauses = groupClausesAfter(segs, i)
		}
		if !cur.accepts(seg, kind, clauses) {
			cur = newPlanChunk(chunks)
			chunks = append(chunks, cur)
		}

		cur.add(seg, kind)
		if kind == segProject {
			projChunk = len(chunks) - 1
		}
	}

	asts := make([]*ast.AST, 0, len(chunks))
	for _, c := range chunks {
		if len(c.segs) > 0 {
			asts = append(asts, a.WithSegments(c.segs))
		}
	}
	return asts, nil
}

// alignGroupBy returns segs with each group_by that groups the aggregate
// projection after it placed directly before that projection, together
// with any having. That's a group_by whose previous projection, if any,
// doesn't aggregate, and whose next projection does.
//
// The group_by, the projection and the segments between them are one
// grouped query, as they always have been, in which SQL filters and joins
// the rows before grouping them, and applies DISTINCT, ORDER BY and LIMIT
// to the groups. So of the segments between the two, a where or a join
// moves before the group_by, and a unique, an order_by or a row range moves
// after the projection, each in its order. For example:
//
//	group_by(.customer_id) | order_by(.customer_id) | .[0:3] | where(.amount > 5) | .customer_id, count
//
// becomes:
//
//	where(.amount > 5) | group_by(.customer_id) | .customer_id, count | order_by(.customer_id) | .[0:3]
//
// The segments then apply in pipeline order, which planQuery plans for.
func alignGroupBy(segs []*ast.SegmentNode) []*ast.SegmentNode {
	segs = slices.Clone(segs)

	// prevAgg is true if the most recent projection aggregates: a group_by
	// groups it.
	prevAgg := false
	for i := 0; i < len(segs); i++ {
		switch classifySegment(segs[i]) {
		case segProject:
			prevAgg = ast.HasFunc(segs[i], (*ast.FuncNode).IsAggregate)
			continue
		case segGroup:
			if prevAgg || !nextProjectionAggregates(segs, i) {
				continue
			}
		case segOther, segSource, segJoin, segWhere, segUnique, segOrderBy, segRange:
			continue
		}

		// proj is the index of the aggregate projection that segs[i] groups.
		proj := i + slices.IndexFunc(segs[i:], func(seg *ast.SegmentNode) bool {
			return classifySegment(seg) == segProject
		})

		var before, group, after []*ast.SegmentNode
		for _, seg := range segs[i:proj] {
			switch classifySegment(seg) {
			case segGroup:
				group = append(group, seg)
			case segUnique, segOrderBy, segRange:
				after = append(after, seg)
			case segOther, segSource, segJoin, segWhere, segProject:
				before = append(before, seg)
			}
		}

		aligned := slices.Concat(before, group, []*ast.SegmentNode{segs[proj]}, after)
		copy(segs[i:], aligned)

		// Continue after the projection.
		i += len(before) + len(group)
		prevAgg = true
	}
	return segs
}

// nextProjection returns the next projection after segs[i], or nil.
func nextProjection(segs []*ast.SegmentNode, i int) *ast.SegmentNode {
	for _, seg := range segs[i+1:] {
		switch classifySegment(seg) {
		case segProject:
			return seg
		case segSource:
			return nil
		case segOther, segJoin, segWhere, segGroup, segOrderBy, segUnique, segRange:
		}
	}
	return nil
}

// groupClauses returns segs[i], a group_by that groups the aggregate
// projection after it, and the having that follows it, if any: see
// alignGroupBy.
func groupClauses(segs []*ast.SegmentNode, i int) []*ast.SegmentNode {
	end := i
	for end < len(segs) && classifySegment(segs[end]) == segGroup {
		end++
	}
	return segs[i:end]
}

// groupClausesAfter returns the group_by and having segments that group the
// projection segs[i], and that are written after it: those before the next
// projection, if segs[i] aggregates. See planQuery.
func groupClausesAfter(segs []*ast.SegmentNode, i int) []*ast.SegmentNode {
	if !ast.HasFunc(segs[i], (*ast.FuncNode).IsAggregate) {
		return nil
	}

	var clauses []*ast.SegmentNode
	for _, seg := range segs[i+1:] {
		switch classifySegment(seg) {
		case segProject:
			return clauses
		case segGroup:
			clauses = append(clauses, seg)
		case segOther, segSource, segJoin, segWhere, segUnique, segOrderBy, segRange:
		}
	}
	return clauses
}

// nextProjectionAggregates returns true if the next projection after
// segs[i] aggregates.
func nextProjectionAggregates(segs []*ast.SegmentNode, i int) bool {
	next := nextProjection(segs, i)
	return next != nil && ast.HasFunc(next, (*ast.FuncNode).IsAggregate)
}

// refersToAny returns true if seg holds a column selector, at any depth,
// whose column name, lowercased, is in names.
func refersToAny(seg *ast.SegmentNode, names map[string][]string) bool {
	if len(names) == 0 {
		return false
	}
	var found bool
	_ = ast.NewWalker(seg).AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
		if col, ok := n.(*ast.ColSelectorNode); ok && len(names[strings.ToLower(col.ColName())]) > 0 {
			found = true
		}
		return nil
	}).Walk()
	return found
}

// colSelectors returns the column selectors without a table in node, at any
// depth.
func colSelectors(node ast.Node) []*ast.ColSelectorNode {
	var sels []*ast.ColSelectorNode
	_ = ast.NewWalker(node).AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
		if sel, ok := n.(*ast.ColSelectorNode); ok {
			sels = append(sels, sel)
		}
		return nil
	}).Walk()
	return sels
}

// readColNames returns the column names of the column selectors, at any
// depth, in cols.
func readColNames(cols []ast.ResultColumn) map[string]bool {
	names := map[string]bool{}
	for _, col := range cols {
		_ = ast.NewWalker(col).
			AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
				names[n.(*ast.ColSelectorNode).ColName()] = true
				return nil
			}).
			AddVisitor(reflect.TypeFor[*ast.TblColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
				names[n.(*ast.TblColSelectorNode).ColName()] = true
				return nil
			}).Walk()
	}
	return names
}

// selectorColName returns the column name of a column selector, or empty.
func selectorColName(node ast.Node) string {
	switch node := node.(type) {
	case *ast.ColSelectorNode:
		return node.ColName()
	case *ast.TblColSelectorNode:
		return node.ColName()
	default:
		return ""
	}
}

// isPlainProjection returns true if seg holds only column selectors without
// aliases, e.g. ".first_name, .actor.last_name".
func isPlainProjection(seg *ast.SegmentNode) bool {
	for _, child := range seg.Children() {
		switch col := child.(type) {
		case *ast.ColSelectorNode:
			if col.Alias() != "" {
				return false
			}
		case *ast.TblColSelectorNode:
			if col.Alias() != "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// classifySegment returns the kind of seg.
func classifySegment(seg *ast.SegmentNode) segKind {
	children := seg.Children()
	if len(children) == 0 {
		return segOther
	}

	switch children[0].(type) {
	case *ast.HandleNode, *ast.TblSelectorNode:
		return segSource
	case *ast.JoinNode:
		return segJoin
	case *ast.WhereNode:
		return segWhere
	case *ast.GroupByNode, *ast.HavingNode:
		return segGroup
	case *ast.UniqueNode:
		return segUnique
	case *ast.OrderByNode:
		return segOrderBy
	case *ast.RowRangeNode:
		return segRange
	case ast.ResultColumn:
		return segProject
	default:
		return segOther
	}
}
