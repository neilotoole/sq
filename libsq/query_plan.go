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

	// projAgg is true if the chunk's projection may aggregate, e.g. "count":
	// see ast.MayAggregate.
	projAgg bool

	// projPlain is true if the chunk's projection holds only column
	// selectors without aliases, e.g. ".first_name, .last_name".
	projPlain bool
}

func (c *planChunk) add(seg *ast.SegmentNode, kind segKind) {
	c.segs = append(c.segs, seg)
	c.has[kind] = true

	if kind == segProject {
		c.projAgg = ast.MayAggregate(seg)
		c.projPlain = isPlainProjection(seg)
	}
}

// onlyHas returns true if every kind in c is one of kinds.
func (c *planChunk) onlyHas(kinds ...segKind) bool {
	for k, has := range c.has {
		if !has {
			continue
		}
		found := false
		for _, kind := range kinds {
			if segKind(k) == kind {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// accepts returns true if a segment of kind, which may aggregate if agg is
// true (see ast.MayAggregate), can be added to c without changing the query's result. SQL evaluates
// a SELECT's clauses in a fixed order (FROM and JOIN, WHERE, GROUP BY,
// HAVING, the projection, DISTINCT, ORDER BY, LIMIT), whereas SLQ applies
// its segments in pipeline order. A segment can join the current SELECT if
// its clause comes after the clauses c already has, or if moving it before
// them doesn't change the result.
func (c *planChunk) accepts(kind segKind, agg bool) bool {
	switch kind {
	case segJoin:
		// Joining before filtering gives the same rows, for the where
		// clauses that precede a join in practice.
		return c.onlyHas(segSource, segJoin, segWhere)
	case segWhere:
		// Filtering before a projection, a unique or an ordering gives the
		// same rows. Filtering before aggregation or a row range doesn't.
		return !c.has[segWhere] && !c.has[segRange] && (!c.has[segProject] || !c.projAgg)
	case segProject:
		if c.has[segUnique] {
			// DISTINCT applies to the projected columns.
			return false
		}
		if c.has[segProject] && !c.projPlain {
			// The new projection could refer to the aliases or
			// expressions of the existing one.
			return false
		}
		if agg {
			// An aggregate must read the rows that a row range selects.
			// After an ordering, the ordering can't affect the aggregate,
			// but some databases reject ORDER BY on a column that the
			// aggregate doesn't group.
			return !c.has[segRange] && !c.has[segOrderBy]
		}
		// Projecting before a row range or an ordering selects the same
		// rows, in the same order.
		return true
	case segUnique:
		return !c.has[segRange]
	case segOrderBy:
		return !c.has[segOrderBy] && !c.has[segRange]
	case segRange:
		return !c.has[segRange]
	case segOther, segSource, segGroup:
		// planQuery places these without asking.
		return true
	default:
		return true
	}
}

// planQuery splits a's segments into chunks, each of which renders as one
// SELECT. Each chunk after the first reads from the one before it, as a
// subquery. A chunk ends where the next segment must apply after the
// chunk's clauses, but SQL would apply it before them. For example:
//
//	.actor | .first_name | unique | count
//
// has two chunks: ".actor | .first_name | unique" and "count". SQL applies
// an aggregate before DISTINCT, so the count reads from a subquery.
//
// The group_by and having segments are an exception: they modify the most
// recent projection, wherever it is, so that the usual form
// ".customer_id, count | group_by(.customer_id)" is one query.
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
			target := cur
			if projChunk >= 0 {
				target = chunks[projChunk]
			}
			target.add(seg, kind)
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

		if !cur.accepts(kind, ast.MayAggregate(seg)) {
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
