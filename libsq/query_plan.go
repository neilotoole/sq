package libsq

import (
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
	segs []*ast.SegmentNode

	// projPos is the index in segs of the chunk's most recent projection,
	// or -1.
	projPos int

	// has records which kinds of segment the chunk holds.
	has [segRange + 1]bool

	// projPlain is true if the chunk's most recent projection holds only
	// column selectors without aliases.
	projPlain bool

	// projAfterNarrow is true if the chunk's most recent projection was
	// added after a unique or a row range.
	projAfterNarrow bool

	// projAgg is true if the chunk's most recent projection aggregates, or
	// numbers the rows: it reads more than one row.
	projAgg bool

	// projGroups is true if the chunk's most recent projection holds an
	// aggregate function, which a group_by can group.
	projGroups bool

	// rangeOffset is the offset of the chunk's row range, if any.
	rangeOffset int
}

func newPlanChunk(segs ...*ast.SegmentNode) *planChunk {
	c := &planChunk{projPos: -1}
	for _, seg := range segs {
		c.add(seg, classifySegment(seg))
	}
	return c
}

func (c *planChunk) add(seg *ast.SegmentNode, kind segKind) {
	switch kind {
	case segProject:
		c.projPos = len(c.segs)
		c.projPlain = isPlainProjection(seg)
		c.projAfterNarrow = c.narrowed()
		c.projGroups = ast.HasFunc(seg, (*ast.FuncNode).IsAggregate)
		c.projAgg = ast.HasFunc(seg, func(fn *ast.FuncNode) bool {
			return fn.IsAggregate() || fn.FuncName() == ast.FuncNameRowNum
		})
	case segRange:
		if rr, ok := seg.Children()[0].(*ast.RowRangeNode); ok {
			c.rangeOffset = rr.Offset
		}
	case segOther, segSource, segJoin, segWhere, segGroup, segUnique, segOrderBy:
	}
	c.segs = append(c.segs, seg)
	c.has[kind] = true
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
	if !c.narrowed() {
		return true
	}

	switch kind {
	case segWhere:
		// Filtering before a unique keeps the same distinct rows, but
		// filtering before an aggregation, or rownum(), doesn't.
		return !c.has[segRange] && !c.has[segGroup] && !c.projAgg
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
// The group_by and having segments modify a projection rather than apply
// at their position: the previous projection, if it aggregates; else the
// next projection, if it aggregates; else the previous projection. So
// ".customer_id, count | group_by(.customer_id)" and
// "group_by(.customer_id) | .customer_id, count" are both one query. If
// there's no projection, they apply at their position.
func planQuery(a *ast.AST) ([]*ast.AST, error) {
	segs := a.Segments()
	chunks := []*planChunk{newPlanChunk()}
	projChunk := -1 // Index of the chunk with the most recent projection.

	// pending holds group_by and having segments that wait for the next
	// projection.
	var pending []*ast.SegmentNode

	for i, seg := range segs {
		kind := classifySegment(seg)
		cur := chunks[len(chunks)-1]

		switch kind {
		case segOther:
			cur.add(seg, kind)
			continue
		case segGroup:
			switch {
			case len(pending) == 0 && (projChunk < 0 || !chunks[projChunk].projGroups) &&
				nextProjectionAggregates(segs, i):
				pending = append(pending, seg)
			case len(pending) > 0:
				// A having after a pending group_by.
				pending = append(pending, seg)
			case projChunk >= 0:
				c := chunks[projChunk]
				if c.projAfterNarrow {
					// The projection applies after the chunk's unique or
					// row range, and so must its grouping: move the
					// projection, and the segments after it, to a new
					// chunk.
					moved := newPlanChunk(c.segs[c.projPos:]...)
					c.segs = c.segs[:c.projPos]
					chunks[projChunk] = newPlanChunk(c.segs...)
					chunks = append(chunks[:projChunk+1],
						append([]*planChunk{moved}, chunks[projChunk+1:]...)...)
					projChunk++
				}
				chunks[projChunk].add(seg, kind)
			case cur.narrowed():
				// Grouping applies to the rows that the unique or row
				// range produce.
				cur = newPlanChunk()
				chunks = append(chunks, cur)
				cur.add(seg, kind)
			default:
				cur.add(seg, kind)
			}
			continue
		case segSource:
			if len(chunks) > 1 {
				return nil, errz.Errorf("invalid query: table selector {%s} can't follow a subquery",
					seg.Text())
			}
			cur.add(seg, kind)
			continue
		case segJoin, segWhere, segProject, segUnique, segOrderBy, segRange:
		}

		if !cur.accepts(seg, kind) {
			cur = newPlanChunk()
			chunks = append(chunks, cur)
		}

		cur.add(seg, kind)
		if kind == segProject {
			projChunk = len(chunks) - 1
			for _, g := range pending {
				cur.add(g, segGroup)
			}
			pending = nil
		}
	}

	for _, g := range pending {
		// Not expected: nextProjectionAggregates found a projection.
		chunks[len(chunks)-1].add(g, segGroup)
	}

	asts := make([]*ast.AST, 0, len(chunks))
	for _, c := range chunks {
		if len(c.segs) > 0 {
			asts = append(asts, a.WithSegments(c.segs))
		}
	}
	return asts, nil
}

// nextProjectionAggregates returns true if, after segs[i], the next
// projection aggregates, and no unique, row range or join comes before it.
func nextProjectionAggregates(segs []*ast.SegmentNode, i int) bool {
	for _, seg := range segs[i+1:] {
		switch classifySegment(seg) {
		case segProject:
			return ast.HasFunc(seg, (*ast.FuncNode).IsAggregate)
		case segUnique, segRange, segJoin, segSource:
			return false
		case segOther, segWhere, segGroup, segOrderBy:
		}
	}
	return false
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
