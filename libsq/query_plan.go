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

	// has records which kinds of segment the chunk holds.
	has [segRange + 1]bool
}

func (c *planChunk) add(seg *ast.SegmentNode, kind segKind) {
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
		// Filtering before a unique keeps the same distinct rows.
		return !c.has[segRange]
	case segProject:
		if c.has[segUnique] {
			// DISTINCT applies to the projected columns.
			return false
		}
		// Projecting before a row range selects the same rows, unless the
		// projection aggregates, or numbers the rows.
		return !ast.HasFunc(seg, func(fn *ast.FuncNode) bool {
			return fn.IsAggregate() || fn.FuncName() == ast.FuncNameRowNum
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
// The group_by and having segments modify the most recent projection,
// wherever it is, so that ".customer_id, count | group_by(.customer_id)"
// is one query. Without a preceding projection, they apply at their
// position.
func planQuery(a *ast.AST) ([]*ast.AST, error) {
	chunks := []*planChunk{{}}
	projChunk := -1 // Index of the chunk with the most recent projection.

	for _, seg := range a.Segments() {
		kind := classifySegment(seg)
		cur := chunks[len(chunks)-1]

		switch kind {
		case segOther:
			cur.add(seg, kind)
			continue
		case segGroup:
			switch {
			case projChunk >= 0:
				chunks[projChunk].add(seg, kind)
			case cur.narrowed():
				// Grouping applies to the rows that the unique or row
				// range produce, and the projection that follows is
				// grouped.
				cur = &planChunk{}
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
			cur = &planChunk{}
			chunks = append(chunks, cur)
		}

		cur.add(seg, kind)
		if kind == segProject {
			projChunk = len(chunks) - 1
		}
	}

	asts := make([]*ast.AST, len(chunks))
	for i, c := range chunks {
		asts[i] = a.WithSegments(c.segs)
	}
	return asts, nil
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
