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

	// projOwnAliases holds those of projAliases that the projection itself
	// gives: every one but the name of a column that it selects with its
	// table, without an alias, in a SELECT that joins. See replacedBy.
	projOwnAliases map[string][]string

	// projCols holds the columns that the chunk's most recent projection
	// selects, by a column selector, with or without an alias.
	projCols []keptCol

	// projNames holds the names, lowercased, that a selector without a table
	// can name a result column of the chunk's most recent projection by: its
	// alias, or the name of the column that it selects, unless it selects
	// that column with its table, and under an alias. After
	// ".actor.actor_id:id", the column is ".id" or ".actor.actor_id", but not
	// ".actor_id". It's nil if a result column's name isn't known: an
	// expression without an alias.
	projNames map[string]bool

	// projExact holds the names of projNames as they're written. A
	// subquery's columns are looked up by their exact names.
	projExact map[string]bool

	// projSelf maps each column selected under its own name to the name
	// of its first copy. For ".actor_id:k, .actor_id" it maps actor_id to k.
	// For a subquery, the input must already hold the table's column
	// under that name (see inputSelf). In
	//
	//	.customer_id:amount, .amount:x | unique | .amount, .x | unique
	//
	// the second projection's amount is the customer's id.
	projSelf map[string]string

	// inputNames holds the names, lowercased, of the columns that the chunk
	// reads, if they're known: the chunk reads from a subquery whose
	// projection gives them. It's nil if they aren't known, as for a table's
	// columns. The columns of a table that the chunk joins aren't known
	// either.
	inputNames map[string]bool

	// inputExact holds the names of inputNames as they're written: see
	// projExact.
	inputExact map[string]bool

	// inputSelf is projSelf of the projection that supplied the chunk's
	// input columns. It's nil if the chunk reads a table's columns.
	inputSelf map[string]string

	// chainAliases holds the aliases, as projOwnAliases does, of the
	// projections before the chunk's most recent one whose rows a later
	// projection reads, where no other segment stands between them and the
	// most recent projection: that one doesn't replace them. Nor does a
	// projection after it that refers to one of these aliases, though it
	// replaces the chunk's most recent projection. See chain.
	chainAliases map[string][]string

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

	// beforeRange is the chunk as it was when its row range was added, or
	// nil if it has none. The range's rows have the columns of the
	// projection that the chunk had then: a projection after the range
	// replaces that one, and any other after the range.
	beforeRange *planChunk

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
		before := *c
		c.beforeRange = &before
	case segOrderBy:
		if ob, ok := seg.Children()[0].(*ast.OrderByNode); ok {
			c.addOrderBy(ob)
		}
	case segOther, segSource, segJoin, segWhere, segGroup, segUnique:
	}
	if kind != segProject {
		// A later projection doesn't directly follow the ones before seg.
		c.chainAliases = nil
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
	c.projOwnAliases = map[string][]string{}
	c.projNames = map[string]bool{}
	c.projExact = map[string]bool{}
	c.projSelf = selfNamedCols(seg)
	if c.inputSelf != nil {
		// The projection reads a subquery's columns, which hold the table's
		// columns of their names only if the subquery kept those names.
		maps.DeleteFunc(c.projSelf, func(name, _ string) bool { return c.inputSelf[name] != name })
	}
	c.projCols = nil
	c.projBinds = map[string]bool{}
	addAlias := func(name string, own bool) {
		key := strings.ToLower(name)
		c.projAliases[key] = append(c.projAliases[key], name)
		if own {
			c.projOwnAliases[key] = append(c.projOwnAliases[key], name)
		}
	}
	addName := func(name string) {
		c.projNames[strings.ToLower(name)] = true
		c.projExact[name] = true
	}
	namesKnown := true
	for _, child := range seg.Children() {
		col, _ := child.(ast.ResultColumn)
		aliased := col != nil && col.Alias() != ""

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
			addAlias(col.Alias(), true)
			addName(col.Alias())

			if !c.selfAlias(col) {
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
			addAlias(col.ColName(), !c.has[segJoin])
			if !c.has[segJoin] {
				c.projBinds[col.ColName()] = true
			}
		}
	}

	if !namesKnown {
		c.projNames, c.projExact = nil, nil
	}
	c.projGroups = ast.HasFunc(seg, (*ast.FuncNode).IsAggregate)
	c.projAgg = readsManyRows(seg)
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
	return c.innerJoins || c.has[segJoin] || (c.inputNames != nil && c.inputSelf[name] != name)
}

// selfNamedCols records the first output name for each source column also
// selected under its own name. The renderer uses the first copy for a
// qualified selector. A filter can read any unambiguous copy (see selectsOwn).
func selfNamedCols(seg *ast.SegmentNode) map[string]string {
	count := map[string]int{}
	first := map[string]string{}
	self := map[string]string{}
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
		if src == "" {
			continue
		}
		setIfAbsent(first, src, name)
		if src == name {
			self[src] = first[src]
		}
	}

	maps.DeleteFunc(self, func(name, _ string) bool { return count[strings.ToLower(name)] > 1 })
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
func (c *planChunk) accepts(seg *ast.SegmentNode, kind segKind) bool {
	if kind == segProject && (c.narrowed() || c.readsSubquery) &&
		(c.sortsOnBound() || c.shadowsOrderKey(seg) || c.rebindsOrderKey(seg)) {
		// The chunk's order_by, which precedes the projection, sorts on a
		// column that the projection's alias would shadow in ORDER BY, or
		// that the projection would have it take from another table. Or it
		// sorts on a name that only the chunk's projection, which precedes
		// it, gives its meaning: see sortsOnBound.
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
		if c.readsProjAlias(seg) {
			return false
		}
		if c.misreadsRanged(seg) {
			return false
		}
		// Projecting before a row range selects the same rows, unless the
		// projection aggregates or looks at other rows in a window. Only
		// rownum() can number a prefix before the range is applied.
		if ast.HasFunc(seg, (*ast.FuncNode).IsAggregate) {
			return false
		}
		return !c.has[segRange] || !ast.HasFunc(seg, func(fn *ast.FuncNode) bool {
			return fn.Class() == ast.FuncWindow && (c.rangeOffset != 0 || !fn.IsRowNum())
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

// readsProjAlias returns true if the projection seg refers to an alias of c's
// projection, which it would replace if it shared c's SELECT.
func (c *planChunk) readsProjAlias(seg *ast.SegmentNode) bool {
	return c.has[segProject] && refersToAny(seg, c.projAliases)
}

// replacedBy returns true if the projection seg takes the place of c's
// projection, which it directly follows, as columns that directly follow
// other columns always have: the query is then planned as it is without that
// projection. See planQuery and dropProjectionsAfterRange. One that
// aggregates, or numbers the rows, doesn't replace it: where it can't share
// c's SELECT, it reads the rows of the projection before it, as it always
// has. Nor does one that refers to an alias of that projection.
//
// In a SELECT that joins, the name of a column that the projection selects
// with its table counts as its alias (see renames), so that
//
//	join(.customer:c, ...) | .[0:3] | .c.first_name | .first_name
//
// reads the customer's first_name. The spelling must match exactly.
// With .FIRST_NAME instead, the later projection replaces .c.first_name
// and the database resolves the bare name against the join. A projection
// that refers to no other alias and reads a missing column, as
//
//	join(.customer:c, ...) | .[0:3] | .c.first_name | .actor_id, .first_name
//
// does, can't read its rows. It replaces the projection, as it would without
// the row range. So does one that names a column with its table, where the
// projection selected the column without one, as the last one does in
//
//	join(.film_actor:f, ...) | .[0:3] | .a.first_name, .film_id | .first_name, .f.film_id
//
// since a join's rows hold a table's column only where the projection named
// the table: see exposesJoinCols.
func (c *planChunk) replacedBy(seg *ast.SegmentNode) bool {
	switch {
	case readsManyRows(seg):
		return false
	case !c.readsProjAlias(seg):
		return true
	default:
		return !refersToAny(seg, c.projOwnAliases) && (!c.keeps(seg) || !c.exposesJoinCols(seg))
	}
}

// exposesJoinCols checks whether seg can read the join's projection as a
// subquery. Bare names must match the exposed names exactly. For example,
// .fa.film_id:x exposes .x and .fa.film_id, but not .film_id. A qualified
// selector must match the table as well (see render.SubqueryCols).
func (c *planChunk) exposesJoinCols(seg *ast.SegmentNode) bool {
	if !c.has[segJoin] {
		return true
	}

	holds := true
	_ = ast.NewWalker(seg).
		AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
			if c.projExact != nil && !c.projExact[n.(*ast.ColSelectorNode).ColName()] {
				holds = false
			}
			return nil
		}).
		AddVisitor(reflect.TypeFor[*ast.TblColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
			sel := n.(*ast.TblColSelectorNode)
			if !slices.ContainsFunc(c.projCols, func(pc keptCol) bool {
				return pc.tbl == sel.TblName() && pc.name == sel.ColName()
			}) {
				holds = false
			}
			return nil
		}).Walk()
	return holds
}

// replacesAll returns true if the projection seg replaces each of c's
// projections that it follows, with no other segment between them. It
// replaces the most recent one (see replacedBy), and then the one before
// that, and so on. A projection that a later one of c reads isn't replaced
// with that one, if seg refers to an alias that it gives: in
//
//	.[2:5] | .actor_id:k | .k:v | .v | .v
//
// the last projection reads the v of the second, as the third does.
func (c *planChunk) replacesAll(seg *ast.SegmentNode) bool {
	return c.replacedBy(seg) && !refersToAny(seg, c.chainAliases)
}

// chain updates chainAliases for the projection seg, which is about to join
// c. If seg reads the rows of c's most recent projection, that one's aliases
// join them. If it replaces that projection, and refers to none of the
// aliases, it replaces the earlier projections too, and none are left.
func (c *planChunk) chain(seg *ast.SegmentNode) {
	switch {
	case !c.has[segProject]:
	case !c.replacedBy(seg):
		// c.beforeRange can hold a copy of c, which shares its maps.
		aliases := make(map[string][]string, len(c.chainAliases)+len(c.projOwnAliases))
		for _, m := range []map[string][]string{c.chainAliases, c.projOwnAliases} {
			for key, names := range m {
				aliases[key] = append(slices.Clone(aliases[key]), names...)
			}
		}
		c.chainAliases = aliases
	case !refersToAny(seg, c.chainAliases):
		c.chainAliases = nil
	}
}

// onlyProjections returns true if c holds projections, and no other segment.
func (c *planChunk) onlyProjections() bool {
	return len(c.segs) > 0 && !slices.ContainsFunc(c.segs, func(seg *ast.SegmentNode) bool {
		return classifySegment(seg) != segProject
	})
}

// misreadsRanged returns true if the projection seg, which follows c's row
// range, would read other columns than the range's rows have, if it shared
// c's SELECT. The range took its rows with the columns of the projection
// before it, which seg would replace. That projection could have aliases or
// expressions that seg refers to. A projection of plain columns can also hold
// a table's column under the name of another column that the chunk reads (see
// renames), which seg would read instead, whether it follows the range
// directly, or another projection after the range. And seg would read a
// column that the projection doesn't select from the chunk's input, where the
// range's rows don't have it. A projection that follows the range, and that
// seg follows, is none of that: seg replaces it, as it would without the
// range.
func (c *planChunk) misreadsRanged(seg *ast.SegmentNode) bool {
	ranged := c.beforeRange
	return ranged != nil && ranged.has[segProject] &&
		(!ranged.projPlain || !ranged.keeps(seg) || refersToAny(seg, ranged.projAliases))
}

// dropProjectionsAfterRange restores the chunk to its state at the row
// range if seg replaces every projection since then. In
//
//	join(.customer, .customer_id) | .customer.store_id, .payment.payment_id | .[0:3] | .payment_id | .store_id
//
// the last projection reads the range's store_id, the customer's.
func (c *planChunk) dropProjectionsAfterRange(seg *ast.SegmentNode) {
	if c.beforeRange == nil {
		return
	}

	at := len(c.beforeRange.segs) // The index of the row range.
	if len(c.segs) < at+2 || !c.replacesAll(seg) {
		return
	}
	for _, prev := range c.segs[at+1:] {
		if classifySegment(prev) != segProject {
			return
		}
	}

	rng, before := c.segs[at], *c.beforeRange
	*c = before
	c.add(rng, segRange)
}

// readsManyRows returns true if node, a projection or one of its columns,
// contains an aggregate or window function.
func readsManyRows(node ast.Node) bool {
	return ast.HasFunc(node, func(fn *ast.FuncNode) bool {
		return fn.Class() != ast.FuncScalar
	})
}

// sortsOnBound returns true if c's order_by, which follows c's projection,
// sorts on a name that only that projection gives its meaning (see
// projBinds), as z is in each of
//
//	.x, .y:z | order_by(.z) | .x, .l:z
//	.x, .y:z | order_by(.z) | .x
//	.x, .y:z | order_by(.z) | .x, .y:z
//
// A later projection that shared the chunk's SELECT would replace the
// chunk's projection, and the ORDER BY would then sort on the later
// projection's z, or on no column. So a later projection never takes that
// projection's place: it reads the chunk as a subquery, even where it gives
// the name to the same column, as the last one does.
func (c *planChunk) sortsOnBound() bool {
	return len(c.orderBinds) > 0
}

// joinReadsOrdered returns true if a join that follows c's order_by reads c's
// SELECT as a subquery, where next is the projection after the join, or nil.
// If the order_by sorts on a name that only c's projection defines, next
// doesn't take that projection's place: see sortsOnBound. It reads c's SELECT
// as a subquery, which doesn't select the columns of a table that the SELECT
// joins. So the join shares next's SELECT instead, as in
//
//	.actor.actor_id:k | order_by(.k-) | join(.customer, .actor.actor_id == .customer.customer_id)
//	  | .actor.actor_id:k, .customer.first_name
//
// With no projection after it, the join shares c's SELECT, as it always has.
// So it does if a unique stands between it and the projection: the unique
// applies to the columns of c's projection, and not to every column of the
// join. See projectionAfterJoin.
func (c *planChunk) joinReadsOrdered(next *ast.SegmentNode) bool {
	return next != nil && c.readsSubquery && c.sortsOnBound()
}

// displacesOrder returns true if the aggregate projection seg, whose group_by
// is written before it, and after c's order_by, would change the column that
// the order_by sorts on, if the two shared c's SELECT: see sortsOnBound,
// rebindsOrderKey and shadowsOrderKey. Where the columns that the chunk reads
// aren't known, a
// group_by and its projection share the order_by's SELECT, as they always
// have.
func (c *planChunk) displacesOrder(seg *ast.SegmentNode) bool {
	if c.sortsOnBound() || c.rebindsOrderKey(seg) {
		return true
	}
	return c.inputNames != nil && !c.has[segJoin] && c.shadowsOrderKey(seg)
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
//
// An alias that's the name of the column that it selects shadows nothing: see
// selfAlias.
func (c *planChunk) shadowsOrderKey(seg *ast.SegmentNode) bool {
	for _, child := range seg.Children() {
		col, ok := child.(ast.ResultColumn)
		if !ok || col.Alias() == "" || c.selfAlias(col) {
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

// selfAlias returns true if col's alias is the name of the column that it
// selects, which gives the name no other meaning: ".actor_id:actor_id", or
// ".actor.actor_id:actor_id" where the chunk's input holds the table's column
// under that name (see renames).
func (c *planChunk) selfAlias(col ast.ResultColumn) bool {
	switch sel := col.(type) {
	case *ast.ColSelectorNode:
		return sel.ColName() == col.Alias()
	case *ast.TblColSelectorNode:
		return sel.ColName() == col.Alias() && !c.renames(sel.ColName())
	default:
		return false
	}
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

	for i := 0; i < len(segs); i++ {
		seg := segs[i]
		kind := classifySegment(seg)
		cur := chunks[len(chunks)-1]
		if aligned, moved := moveAggregateOrder(chunks, segs, i, kind); moved {
			chunks = aligned
			i--
			continue
		}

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
					cur.displacesOrder(nextProjection(segs, i))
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
			// It's at the start of the query: see ast's verifySegments.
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

		for kind == segProject && len(chunks) > 1 && cur.onlyProjections() && cur.replacesAll(seg) {
			// The projection replaces the ones that it directly follows,
			// which are all that cur holds: it's placed as it is without
			// them, in the chunk before cur if it can share that one's
			// SELECT.
			chunks = chunks[:len(chunks)-1]
			cur = chunks[len(chunks)-1]
		}

		// Drop superseded projections even when seg fits in the same SELECT.
		// Otherwise checkJoin would validate columns the query never reads.
		if kind == segProject {
			cur.dropProjectionsAfterRange(seg)
		}
		if !cur.accepts(seg, kind) || (kind == segJoin && cur.joinReadsOrdered(projectionAfterJoin(segs, i))) {
			cur = newPlanChunk(chunks)
			chunks = append(chunks, cur)
		}

		if kind == segProject {
			cur.chain(seg)
		}
		cur.add(seg, kind)
		if kind == segProject {
			projChunk = len(chunks) - 1
		}
	}

	asts := make([]*ast.AST, 0, len(chunks))
	for i, c := range chunks {
		if len(c.segs) == 0 {
			continue
		}

		var readers []*ast.SegmentNode
		if i < len(chunks)-1 {
			readers = chunks[i+1].segs
		}
		if err := c.checkJoin(readers); err != nil {
			return nil, err
		}
		asts = append(asts, a.WithSegments(c.segs))
	}
	return asts, nil
}

// moveAggregateOrder places an order_by on a later aggregate alias after that
// projection, if the order_by reads the rows of a unique or a row range. It then
// sorts the groups. Where it's written, it would sort the rows of a subquery that
// the aggregate reads, and be dropped, because a subquery that has no row range
// doesn't render its order_by: see pipeline.renderModel.
//
// It moves the order_by if the columns of those rows aren't known, or if a plain
// projection selects them, and doesn't expose the alias.
func moveAggregateOrder(chunks []*planChunk, segs []*ast.SegmentNode, i int, kind segKind) ([]*planChunk, bool) {
	if kind != segOrderBy {
		return chunks, false
	}
	c := chunks[len(chunks)-1]
	// In a join after a unique or a row range, checkJoin decides if the name is
	// ambiguous.
	joinsSubquery := c.readsSubquery && c.has[segJoin]
	unknownCols := (c.narrowed() || c.readsSubquery) && c.projSeg == nil && c.inputNames == nil && !joinsSubquery
	plainProjection := c.readsSubquery && c.projPlain && !c.narrowed() && !c.has[segGroup] && !c.has[segJoin]
	if !unknownCols && !plainProjection {
		return chunks, false
	}
	order := segs[i]
	bareUnique := c.has[segUnique] && !c.has[segRange] && !c.has[segJoin]
	next := aggregateOrderProjection(order, segs[i+1:], c.projNames, unknownCols, unknownCols && !bareUnique)
	if next < 0 {
		return chunks, false
	}
	proj := i + 1 + next
	copy(segs[i:proj], segs[i+1:proj+1])
	segs[proj] = order
	if plainProjection {
		// The earlier projection still supplies the aggregate's inputs.
		chunks = append(chunks, newPlanChunk(chunks))
	}
	return chunks, true
}

// aggregateOrderProjection returns the index in following of the next projection,
// if order names an aggregate alias of it that isn't in names, or -1.
//
// If the columns of the rows aren't known, that is if unknownCols is true, it also
// looks past a join, and past the row range ".[]", which does nothing.
//
// If keysFirst is true, or if it looks past one of those, it ignores an alias that's
// also the name of a column that the query groups by: see readsKey. The order_by then
// names that column, as in
//
//	.x | unique | order_by(.a) | join(.y, .k) | .x.a:b, count:a | group_by(.x.a)
func aggregateOrderProjection(order *ast.SegmentNode, following []*ast.SegmentNode, names map[string]bool,
	unknownCols, keysFirst bool,
) int {
	ob := order.Children()[0].(*ast.OrderByNode)
	for i, seg := range following {
		switch classifySegment(seg) {
		case segWhere, segGroup:
			continue
		case segJoin, segOther:
			// segOther is the row range ".[]".
			if !unknownCols {
				return -1
			}
			keysFirst = true
		case segProject:
			for _, term := range ob.Terms() {
				if sel, ok := term.Selector().(*ast.ColSelectorNode); ok && !names[strings.ToLower(sel.ColName())] &&
					(!keysFirst || !readsKey(seg, following, sel.ColName())) &&
					slices.ContainsFunc(seg.Children(), func(node ast.Node) bool {
						col, ok := node.(ast.ResultColumn)
						return ok && col.Alias() == sel.ColName() && aggregates(col)
					}) {
					return i
				}
			}
			return -1
		case segSource, segUnique, segOrderBy, segRange:
			return -1
		}
	}
	return -1
}

// readsKey returns true if a group_by in segs, or a result column of proj that has no
// aggregate, reads a column named name. The query then groups by that column, or by
// an expression that reads it. The group_by can name it by its alias in proj, and can
// follow a unique or a row range that's after proj.
func readsKey(proj *ast.SegmentNode, segs []*ast.SegmentNode, name string) bool {
	reads := func(node ast.Node) bool {
		return slices.ContainsFunc(ast.FindNodes[*ast.ColSelectorNode](node), func(sel *ast.ColSelectorNode) bool {
			return strings.EqualFold(sel.ColName(), name)
		}) || slices.ContainsFunc(ast.FindNodes[*ast.TblColSelectorNode](node), func(sel *ast.TblColSelectorNode) bool {
			return strings.EqualFold(sel.ColName(), name)
		})
	}
	for _, seg := range segs {
		// Not a having, which can name the aggregate's alias.
		if len(ast.FindNodes[*ast.GroupByNode](seg)) > 0 && reads(seg) {
			return true
		}
	}
	return slices.ContainsFunc(proj.Children(), func(node ast.Node) bool {
		col, ok := node.(ast.ResultColumn)
		return ok && !aggregates(col) && reads(col)
	})
}

// checkJoin returns an error if c joins a table to the subquery that it
// reads, and a column selector of c doesn't say which of the two has its
// column. sq doesn't look up a table's columns, so it can't tell whether the
// joined table has a column of a name that the subquery has, or which of the
// two a name means that the subquery isn't known to have. So in a join that
// follows a unique or a row range:
//
//   - A selector without a table, such as ".amount", is a column of the
//     subquery: of the rows before the join. It's an error if the subquery
//     isn't known to select a column of that name, as it's written. A
//     subquery that selects every column of a table isn't known to select
//     any.
//   - A column of the joined table names its table: ".customer.first_name".
//   - In an order_by, group_by or having, a selector without a table can also
//     be an alias of c's projection. It's an error if the name could be more
//     than one column: the subquery's, an alias, or a column that a selector
//     in c names with its table. See joinNames.
//
// The one column of a join such as "join(.film_actor, .actor_id)" is a column
// of both.
//
// The segments of readers, if any, read c as a subquery: c then has to select
// its columns, before the unique or row range that ends it. A join's columns
// can share their names, and a query that reads them all can't tell them
// apart. A where that reads c's columns so is held to the rule of an
// order_by: see checkJoinReader.
func (c *planChunk) checkJoin(readers []*ast.SegmentNode) error {
	if !c.readsSubquery || !c.has[segJoin] {
		return nil
	}

	var reader *ast.SegmentNode
	if len(readers) > 0 {
		reader = readers[0]
	}
	if reader != nil && !c.has[segProject] {
		if sel := c.shadowedOrderSel(reader); sel != nil {
			return errz.Errorf("invalid query: column {%s} is ambiguous, in a join after unique or a row range",
				sel.Text())
		}

		// The unique or row range that ends c's SELECT, if it has one.
		for _, seg := range c.segs {
			if kind := classifySegment(seg); kind == segUnique || kind == segRange {
				reader = seg
				break
			}
		}
		return errz.Errorf("invalid query: a join after unique or a row range selects no columns before {%s}",
			reader.Text())
	}

	for _, seg := range c.segs {
		kind := classifySegment(seg)
		if err := c.checkJoinCols(seg, kind == segOrderBy || kind == segGroup, false); err != nil {
			return err
		}
	}

	if c.narrowedAfterProjection() {
		// A where that follows reads the rows of the unique or row range,
		// which have the projection's columns only.
		return nil
	}
	if len(readers) > 0 && classifySegment(readers[0]) == segWhere {
		return c.checkJoinReader(readers[0])
	}
	return nil
}

// narrowedAfterProjection returns true if a unique or a row range follows c's
// projection.
func (c *planChunk) narrowedAfterProjection() bool {
	at := slices.Index(c.segs, c.projSeg)
	return slices.ContainsFunc(c.segs[at+1:], func(seg *ast.SegmentNode) bool {
		kind := classifySegment(seg)
		return kind == segUnique || kind == segRange
	})
}

// checkJoinReader implements checkJoin for a where that directly follows c's
// projection, and that reads its columns as a subquery. A selector without a
// table is then a result column of c. It's an error if the name is also a
// column of the subquery that c reads, and c's projection gives it to another
// column, or names a column of that name with its table: a where that shares
// c's SELECT reads the subquery's column, and the name is as ambiguous as it
// is in an order_by. See joinNames.
func (c *planChunk) checkJoinReader(where *ast.SegmentNode) error {
	return ast.NewWalker(where).AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
		sel := n.(*ast.ColSelectorNode)
		_, aliased, qualified := c.joinNames(sel.ColName(), false, true)
		if c.inputNames[strings.ToLower(sel.ColName())] && (aliased || qualified) {
			return errz.Errorf("invalid query: column {%s} is ambiguous, in a join after unique or a row range",
				sel.Text())
		}
		return nil
	}).Walk()
}

// shadowedOrderSel returns the selector of c's order_by, without a table,
// whose name the projection seg gives to a result column, or nil. The
// order_by precedes the projection, so it could name a column of the join, or
// that result column: see shadowsOrderKey.
func (c *planChunk) shadowedOrderSel(seg *ast.SegmentNode) *ast.ColSelectorNode {
	if classifySegment(seg) != segProject || !c.shadowsOrderKey(seg) {
		return nil
	}

	var found *ast.ColSelectorNode
	for _, ob := range c.segs {
		if classifySegment(ob) != segOrderBy {
			continue
		}

		_ = ast.NewWalker(ob).AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
			sel := n.(*ast.ColSelectorNode)
			for _, child := range seg.Children() {
				col, ok := child.(ast.ResultColumn)
				if ok && found == nil && strings.EqualFold(col.Alias(), sel.ColName()) && !c.selfAlias(col) {
					found = sel
				}
			}
			return nil
		}).Walk()
	}
	return found
}

// checkJoinCols implements checkJoin for the column selectors in node. If
// byAlias is true, a selector can name an alias of c's projection: a
// function's arguments read the rows' columns, so a selector in them can't.
// If groupKey is true, node is in a group_by: see joinNames.
func (c *planChunk) checkJoinCols(node ast.Node, byAlias, groupKey bool) error {
	switch node := node.(type) {
	case *ast.GroupByNode:
		groupKey = true
	case *ast.JoinNode:
		if pred := node.Predicate(); pred != nil && len(pred.Children()) == 1 {
			if _, ok := pred.Children()[0].(*ast.ColSelectorNode); ok {
				// The column is the subquery's and the joined table's.
				return nil
			}
		}
	case *ast.FuncNode:
		byAlias = false
	case *ast.ColSelectorNode:
		return c.checkJoinCol(node, byAlias, groupKey)
	}

	for _, child := range node.Children() {
		if err := c.checkJoinCols(child, byAlias, groupKey); err != nil {
			return err
		}
	}
	return nil
}

// checkJoinCol implements checkJoin for sel, a selector without a table.
func (c *planChunk) checkJoinCol(sel *ast.ColSelectorNode, byAlias, groupKey bool) error {
	name := sel.ColName()
	if byAlias {
		// What the name could be: a column of the subquery, an alias of a
		// projection, or a column that a selector names with its table.
		isAlias, aliased, qualified := c.joinNames(name, groupKey, false)
		inSubquery := c.inputNames[strings.ToLower(name)]
		switch {
		case inSubquery && (aliased || qualified), aliased && qualified:
			return errz.Errorf("invalid query: column {%s} is ambiguous, in a join after unique or a row range",
				sel.Text())
		case isAlias && !inSubquery:
			return nil
		}
	}

	if !c.inputExact[name] {
		return errz.Errorf("invalid query: column {%s} doesn't name its table, in a join after unique or a row range",
			sel.Text())
	}
	return nil
}

// joinNames returns what name, the name of a selector without a table, could
// be in c, other than a column of the subquery:
//
//   - isAlias is true if it's an alias of c's projection, as it's written.
//   - aliased is true if it's an alias of a projection in c, in any case,
//     other than the alias of the subquery's column of that name, as in
//     ".amount:amount". Databases such as SQLite match names
//     case-insensitively. A projection that a later one replaced counts: an
//     order_by that follows it could name its column.
//   - qualified is true if a selector of a projection, group_by or having in
//     c names a column of that name with its table, in any case, as in
//     ".customer.store_id".
//
// If groupKey is true, the name is a group_by's: it's never the alias of an
// aggregate or of rownum(), which can't be a group key. If reader is true,
// the name is one of a segment that reads c's result columns: a selector
// that selects the subquery's column of that name (see selectsOwn) doesn't
// count, with or without that name as its alias, since the result column is
// that column.
func (c *planChunk) joinNames(name string, groupKey, reader bool) (isAlias, aliased, qualified bool) {
	for _, seg := range c.segs {
		kind := classifySegment(seg)
		if kind != segProject && kind != segGroup {
			continue
		}

		_ = ast.NewWalker(seg).AddVisitor(reflect.TypeFor[*ast.TblColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
			sel := n.(*ast.TblColSelectorNode)
			if reader && sel.ColName() == name && c.selectsOwn(sel) {
				return nil
			}
			qualified = qualified || strings.EqualFold(sel.ColName(), name)
			return nil
		}).Walk()
		if kind != segProject {
			continue
		}

		for _, child := range seg.Children() {
			col, ok := child.(ast.ResultColumn)
			if !ok || col.Alias() == "" || (groupKey && readsManyRows(col)) {
				continue
			}

			isAlias = isAlias || (seg == c.projSeg && col.Alias() == name)
			if bare, isBare := child.(*ast.ColSelectorNode); isBare && col.Alias() == bare.ColName() {
				continue
			}
			if sel, ok := child.(*ast.TblColSelectorNode); ok && reader && col.Alias() == sel.ColName() && c.selectsOwn(sel) {
				continue
			}
			aliased = aliased || strings.EqualFold(col.Alias(), name)
		}
	}
	return isAlias, aliased, qualified
}

// selectsOwn returns true if sel, a selector that names its table, is known
// to select the subquery's column of its name: the subquery reads one table,
// whose column of that name it holds under that name, and c doesn't join
// the table that sel names. An earlier aliased copy of the same column
// has the same value, so it doesn't make a filter ambiguous.
func (c *planChunk) selectsOwn(sel *ast.TblColSelectorNode) bool {
	return !c.innerJoins && c.inputSelf[sel.ColName()] != "" && !c.joinsTable(sel.TblName())
}

// joinsTable returns true if a join in c joins a table of the name tbl, or
// under that alias, in any case.
func (c *planChunk) joinsTable(tbl string) bool {
	return slices.ContainsFunc(c.segs, func(seg *ast.SegmentNode) bool {
		if classifySegment(seg) != segJoin {
			return false
		}
		join, ok := seg.Children()[0].(*ast.JoinNode)
		return ok && join.Table() != nil && strings.EqualFold(join.Table().TblAliasOrName(), tbl)
	})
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

// projectionAfterJoin returns the next projection after the join segs[i],
// or nil if there's none, or if a unique precedes it.
func projectionAfterJoin(segs []*ast.SegmentNode, i int) *ast.SegmentNode {
	for _, seg := range segs[i+1:] {
		switch classifySegment(seg) {
		case segProject:
			return seg
		case segSource, segUnique:
			return nil
		case segOther, segJoin, segWhere, segGroup, segOrderBy, segRange:
		}
	}
	return nil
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
