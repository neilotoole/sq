package ast

import (
	"fmt"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

// VisitSegment implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitSegment(ctx *slq.SegmentContext) any {
	seg := newSegmentNode(v.ast, ctx)
	v.ast.AddSegment(seg)
	v.cur = seg

	return v.VisitChildren(ctx)
}

func newSegmentNode(ast *AST, ctx *slq.SegmentContext) *SegmentNode {
	seg := &SegmentNode{}
	seg.bn.ctx = ctx
	seg.bn.parent = ast
	seg.bn.text = ctx.GetText()
	return seg
}

var _ Node = (*SegmentNode)(nil)

// SegmentNode models a segment of a query (the elements separated by pipes).
// For example, ".user | .uid, .username" is two segments: ".user",
// and ".uid, .username".
type SegmentNode struct {
	bn baseNode
}

// ast implements ast.Node.
func (s *SegmentNode) ast() *AST {
	if s == nil {
		return nil
	}
	return s.bn.ast()
}

// Parent implements ast.Node.
func (s *SegmentNode) Parent() Node {
	return s.bn.Parent()
}

// SetParent implements ast.Node.
func (s *SegmentNode) SetParent(parent Node) error {
	ast, ok := parent.(*AST)
	if !ok {
		return errorf("%T requires parent of type %s", s, typeAST)
	}
	return s.bn.SetParent(ast)
}

// Children implements ast.Node.
func (s *SegmentNode) Children() []Node {
	return s.bn.Children()
}

// AddChild implements ast.Node.
func (s *SegmentNode) AddChild(child Node) error {
	s.bn.addChild(child)
	return child.SetParent(s)
}

// SetChildren implements ast.Node.
func (s *SegmentNode) SetChildren(children []Node) error {
	s.bn.doSetChildren(children)
	return nil
}

// context implements ast.Node.
func (s *SegmentNode) context() antlr.ParseTree {
	return s.bn.context()
}

// setContext implements ast.Node.
func (s *SegmentNode) setContext(ctx antlr.ParseTree) error {
	segCtx, ok := ctx.(*slq.SegmentContext)
	if !ok {
		return errorf("expected *parser.SegmentContext, but got %T", ctx)
	}
	return s.bn.setContext(segCtx)
}

// SegIndex returns the index of this segment.
func (s *SegmentNode) SegIndex() int {
	for i, seg := range s.bn.parent.Children() {
		if s == seg {
			return i
		}
	}

	return -1
}

// String returns a log/debug-friendly representation.
func (s *SegmentNode) String() string {
	if len(s.Children()) == 1 {
		return fmt.Sprintf("segment[%d]: [1 element]", s.SegIndex())
	}

	return fmt.Sprintf("segment[%d]: [%d elements]", s.SegIndex(), len(s.Children()))
}

// Text implements ast.Node.
func (s *SegmentNode) Text() string {
	return s.bn.context().GetText()
}

// Prev returns the previous segment, or nil if this is
// the first segment.
func (s *SegmentNode) Prev() *SegmentNode {
	parent := s.Parent()
	children := parent.Children()
	index := -1

	for i, child := range children {
		childSeg, ok := child.(*SegmentNode)
		if !ok {
			// should never happen
			panic("sibling is not *ast.SegmentNode")
		}

		if childSeg == s {
			index = i
			break
		}
	}

	if index == -1 {
		// Should never happen
		panic(fmt.Sprintf("did not find index for this segment: %s", s))
	}

	if index == 0 {
		return nil
	}

	return children[index-1].(*SegmentNode)
}

// Next returns the next segment, or nil if this is the last segment.
func (s *SegmentNode) Next() *SegmentNode {
	for i, seg := range s.bn.parent.Children() {
		if seg == s {
			if i >= len(s.bn.parent.Children())-1 {
				return nil
			}

			return s.bn.parent.Children()[i+1].(*SegmentNode)
		}
	}

	return nil
}

// segmentElemKind is the kind of an element of a segment.
type segmentElemKind int

const (
	// elemClause is an element that must be its segment's only one, such as a
	// handle, where() or a row range.
	elemClause segmentElemKind = iota
	elemTable
	elemColumn
)

// verifySegments returns an error if an element of a is where a query would
// ignore it:
//
//   - A comma can only separate tables, as in ".a, .b | join(.b, .id)", or
//     columns. Any other element must be its segment's only one.
//   - A source or table can only be named at the start of the query, as in
//     "@src | .tbl", "@src.tbl" or ".tbl", or in a join. The source can be
//     named again, as in "@src | @src.tbl". Only libsq can tell if two handles
//     name the same source, so it rejects "@src | @other.tbl".
//   - A having() must be directly after a group_by().
//
// It must run before the narrow functions, which need valid segments.
func verifySegments(a *AST) error {
	var prev Node // The first element of the previous segment.
	for i, seg := range a.segs {
		if err := verifyAllRows(seg); err != nil {
			return err
		}
		elems := seg.Children()
		if len(elems) == 0 {
			prev = nil
			continue
		}

		// A selector is a table in the first segment, or in the one after a
		// handle: see narrowTblSel.
		_, afterHandle := prev.(*HandleNode)
		tblSeg := i == 0 || afterHandle
		selKind := elemColumn
		if tblSeg {
			selKind = elemTable
		}

		var firstKind segmentElemKind
		for j, elem := range elems {
			var kind segmentElemKind
			switch elem := elem.(type) {
			case *HandleNode:
				if i > 0 {
					return errorf(msgNotAtStart, ElementText(elem))
				}
			case *TblSelectorNode:
				if !tblSeg {
					return errorf(msgNotAtStart, ElementText(elem))
				}
				kind = elemTable
			case *HavingNode:
				if _, ok := prev.(*GroupByNode); j == 0 && !ok {
					return errorf("invalid query: {%s} isn't directly after group_by()", ElementText(elem))
				}
			case *SelectorNode:
				kind = selKind
			case ResultColumn:
				kind = elemColumn
			default:
			}

			if j == 0 {
				firstKind = kind
				continue
			}
			if kind != firstKind || kind == elemClause {
				return errorf(msgSharedSegment, ElementText(elem), ElementText(elems[0]))
			}
		}
		prev = elems[0]
	}
	return nil
}

// verifyAllRows returns an error if seg has the row range ".[]" and another
// element. That range means all rows, so it has no node: see VisitRowRange.
func verifyAllRows(seg *SegmentNode) error {
	ctx, ok := seg.context().(*slq.SegmentContext)
	if !ok {
		return nil
	}
	elems := ctx.AllElement()
	if len(elems) < 2 {
		return nil
	}
	for i, elem := range elems {
		if rr := elem.RowRange(); rr == nil || rr.COLON() != nil || len(rr.AllRowRangeBound()) > 0 {
			continue
		}
		// Name the first element last, as verifySegments does.
		return errorf(msgSharedSegment, elems[max(i, 1)].GetText(), elems[0].GetText())
	}
	return nil
}

// msgSharedSegment is the error for two elements that can't be in one segment.
const msgSharedSegment = "invalid query: {%s} can't share a segment with {%s}"

// msgNotAtStart is the error for a source or table that's named after the start
// of the query, and not in a join.
const msgNotAtStart = "invalid query: {%s} isn't at the start of the query"

// ElementText returns the query's text for elem, an element of a segment, without
// whitespace. Unlike elem.Text, it includes the handle and alias of a table, and
// the alias of a column.
func ElementText(elem Node) string {
	for ctx := antlr.Tree(elem.context()); ctx != nil; ctx = ctx.GetParent() {
		if ec, ok := ctx.(*slq.ElementContext); ok {
			return ec.GetText()
		}
	}
	return elem.Text()
}
