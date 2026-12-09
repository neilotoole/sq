package libsq

import (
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

	// segGroup is group_by or having. These modify the projection that
	// precedes them, rather than act on the pipeline at their position:
	// see planQuery.
	segGroup

	// segUnique is unique.
	segUnique

	// segOrderBy is order_by.
	segOrderBy

	// segRange is a row range, e.g. ".[0:5]".
	segRange
)

// planChunk is a run of segments that renders as one SELECT.
type planChunk struct {
	// orderKeys holds the column names that the chunk's order_by sorts on.
	orderKeys map[string]bool

	// projAliases holds the aliases of the chunk's most recent projection.
	projAliases map[string]bool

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

	// groupWaiting is true if the chunk's group_by waits for the aggregate
	// projection after it: the grouping hasn't applied yet. See planQuery.
	groupWaiting bool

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
		c.projPlain = isPlainProjection(seg)
		c.projAliases = map[string]bool{}
		for _, child := range seg.Children() {
			if col, ok := child.(ast.ResultColumn); ok && col.Alias() != "" {
				c.projAliases[strings.ToLower(col.Alias())] = true
				continue
			}
			if col, ok := child.(*ast.TblColSelectorNode); ok && (c.innerJoins || c.has[segJoin]) {
				// The subquery can hold more than one column of that name,
				// under distinct names: the result column may be another
				// subquery column than the one that the name selects.
				c.projAliases[strings.ToLower(col.ColName())] = true
			}
		}
		c.projGroups = ast.HasFunc(seg, (*ast.FuncNode).IsAggregate)
		c.projAgg = ast.HasFunc(seg, func(fn *ast.FuncNode) bool {
			return fn.IsAggregate() || fn.FuncName() == ast.FuncNameRowNum
		})
	case segRange:
		if rr, ok := seg.Children()[0].(*ast.RowRangeNode); ok {
			c.rangeOffset = rr.Offset
		}
	case segOrderBy:
		if ob, ok := seg.Children()[0].(*ast.OrderByNode); ok {
			c.orderKeys = map[string]bool{}
			for _, term := range ob.Terms() {
				if name := selectorColName(term.Selector()); name != "" {
					// Databases such as SQLite match names
					// case-insensitively.
					c.orderKeys[strings.ToLower(name)] = true
				}
			}
		}
	case segOther, segSource, segJoin, segWhere, segGroup, segUnique:
	}
	c.segs = append(c.segs, seg)
	c.has[kind] = true
}

// splitAt returns a copy of c that holds only c's segments before seg, and
// the segments from seg on.
func (c *planChunk) splitAt(seg *ast.SegmentNode) (*planChunk, []*ast.SegmentNode) {
	i := slices.Index(c.segs, seg)
	kept := &planChunk{readsSubquery: c.readsSubquery, innerJoins: c.innerJoins}
	for _, s := range c.segs[:i] {
		kept.add(s, classifySegment(s))
	}
	return kept, slices.Clone(c.segs[i:])
}

// grouped returns true if c's rows are grouped: it holds a group_by whose
// grouping has applied.
func (c *planChunk) grouped() bool {
	return c.has[segGroup] && !c.groupWaiting
}

// narrowed returns true if c holds a unique or a row range.
func (c *planChunk) narrowed() bool {
	return c.has[segUnique] || c.has[segRange]
}

// accepts returns true if seg, of kind, can be added to c without changing
// the query's result. SQL evaluates a SELECT's clauses in a fixed order
// (FROM and JOIN, WHERE, GROUP BY, HAVING, the projection, DISTINCT, ORDER
// BY, LIMIT), whereas SLQ applies its segments in pipeline order. Only
// unique and a row range are planned for: a segment after them that SQL
// would apply before them starts a new chunk. Otherwise, segments are
// combined into one SELECT, as they always were.
func (c *planChunk) accepts(seg *ast.SegmentNode, kind segKind) bool {
	if kind == segProject && (c.narrowed() || c.readsSubquery) && aliasesAny(seg, c.orderKeys) {
		// The chunk's order_by, which precedes the projection, sorts on a
		// column that the projection's alias would shadow in ORDER BY.
		return false
	}

	if c.groupWaiting {
		// The chunk's group_by waits for the aggregate projection after it,
		// and forms one SELECT with it and the segments between them, as
		// they always have: SQL filters and joins the rows before grouping,
		// and applies DISTINCT, ORDER BY and LIMIT to the groups. A where
		// that refers to an alias of the projection before the group_by
		// can't share that SELECT.
		switch kind {
		case segWhere:
			return !refersToAny(seg, c.projAliases)
		case segUnique, segOrderBy, segRange:
			return !c.has[segRange]
		case segOther, segSource, segJoin, segProject, segGroup:
			return true
		}
		return true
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
			return !c.grouped() && !c.projAgg && !refersToAny(seg, c.projAliases)
		case segJoin:
			return !c.grouped() && !c.projAgg
		case segOther, segSource, segProject, segGroup, segUnique, segOrderBy, segRange:
			return true
		}
		return true
	}

	switch kind {
	case segWhere:
		// Filtering before a unique keeps the same distinct rows, but
		// filtering before an aggregation, or rownum(), doesn't. Nor can
		// a where that refers to an alias of the projection filter before
		// it.
		return !c.has[segRange] && !c.grouped() && !c.projAgg && !c.has[segWhere] &&
			!refersToAny(seg, c.projAliases)
	case segProject:
		if c.has[segUnique] {
			// DISTINCT applies to the projected columns.
			return false
		}
		if c.has[segProject] && !c.projPlain {
			// The projection could refer to the aliases or expressions of
			// the chunk's projection, which it would replace.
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
	case segUnique, segOrderBy, segRange:
		// SQL applies DISTINCT, then ORDER BY, then LIMIT.
		return !c.has[segRange]
	case segJoin:
		return false
	case segOther, segSource, segGroup:
		// planQuery places these without asking.
		return true
	default:
		return true
	}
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
// The group_by and having segments group an aggregate projection: the
// previous projection, if it aggregates, or else the next projection, if it
// aggregates. The grouping applies at the earlier of the two, so
// ".customer_id, count | group_by(.customer_id)" and
// "group_by(.customer_id) | .customer_id, count" are both one query, and
// so is "group_by(.customer_id) | order_by(.customer_id) | .[0:3] |
// .customer_id, count". Without an aggregate projection, a group_by
// applies at its position.
func planQuery(a *ast.AST) ([]*ast.AST, error) {
	segs := a.Segments()
	chunks := []*planChunk{newPlanChunk(nil)}
	projChunk := -1 // Index of the chunk with the most recent projection.

	// groupChunk is the index of the chunk that holds a group_by that waits
	// for the aggregate projection after it, or -1. groupSegs holds the
	// group_by, and any having.
	groupChunk := -1
	var groupSegs []*ast.SegmentNode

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
				// A having after a waiting group_by.
				chunks[groupChunk].add(seg, kind)
				groupSegs = append(groupSegs, seg)
			case projChunk >= 0 && chunks[projChunk].projGroups:
				// The grouping applies with the aggregate projection.
				chunks[projChunk].add(seg, kind)
			default:
				// The grouping applies here: with the aggregate projection
				// after it, if there is one.
				if cur.narrowed() {
					cur = newPlanChunk(chunks)
					chunks = append(chunks, cur)
				}
				cur.add(seg, kind)
				if nextProjectionAggregates(segs, i) {
					groupChunk = len(chunks) - 1
					groupSegs = []*ast.SegmentNode{seg}
					cur.groupWaiting = true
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
				// The aggregate projection that a group_by before it waits
				// for: it applies with the group_by. If a segment after a
				// range or unique started a chunk since, such as an order_by
				// after a range, that chunk reads the groups.
				chunks[groupChunk].add(seg, kind)
				chunks[groupChunk].groupWaiting = false
				projChunk, groupChunk = groupChunk, -1
				continue
			}
		case segJoin, segWhere, segUnique, segOrderBy, segRange:
		}

		if !cur.accepts(seg, kind) {
			if groupChunk == len(chunks)-1 && kind == segWhere {
				// A where between a waiting group_by and its aggregate
				// projection reads the chunk's projection before the
				// group_by. The group_by, and the segments after it, move to
				// the new chunk, so that the where still filters the rows
				// before grouping, and the segments after the group_by still
				// apply to the groups.
				kept, moved := cur.splitAt(groupSegs[0])
				chunks[len(chunks)-1] = kept
				cur = newPlanChunk(chunks)
				for _, s := range moved {
					cur.add(s, classifySegment(s))
				}
				cur.groupWaiting = true
				chunks = append(chunks, cur)
				groupChunk = len(chunks) - 1
			} else {
				cur = newPlanChunk(chunks)
				chunks = append(chunks, cur)
			}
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

// nextProjectionAggregates returns true if the next projection after
// segs[i] aggregates.
func nextProjectionAggregates(segs []*ast.SegmentNode, i int) bool {
	for _, seg := range segs[i+1:] {
		switch classifySegment(seg) {
		case segProject:
			return ast.HasFunc(seg, (*ast.FuncNode).IsAggregate)
		case segSource:
			return false
		case segOther, segJoin, segWhere, segGroup, segOrderBy, segUnique, segRange:
		}
	}
	return false
}

// refersToAny returns true if seg holds a column selector, at any depth,
// whose column name, lowercased, is in names.
func refersToAny(seg *ast.SegmentNode, names map[string]bool) bool {
	if len(names) == 0 {
		return false
	}
	var found bool
	_ = ast.NewWalker(seg).AddVisitor(reflect.TypeFor[*ast.ColSelectorNode](), func(_ *ast.Walker, n ast.Node) error {
		if col, ok := n.(*ast.ColSelectorNode); ok && names[strings.ToLower(col.ColName())] {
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

// aliasesAny returns true if seg's projection has a column alias in names.
func aliasesAny(seg *ast.SegmentNode, names map[string]bool) bool {
	for _, child := range seg.Children() {
		if col, ok := child.(ast.ResultColumn); ok && col.Alias() != "" && names[strings.ToLower(col.Alias())] {
			return true
		}
	}
	return false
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
