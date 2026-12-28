package ast

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
	"github.com/neilotoole/sq/libsq/core/errz"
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

// ChildType returns the expected Type of the segment's elements, based
// on the content of the segment's node's children. The type should be something
// like SelectorNode|FuncNode.
func (s *SegmentNode) ChildType() (reflect.Type, error) {
	if len(s.Children()) == 0 {
		return nil, nil //nolint:nilnil
	}
	_, err := s.uniformChildren()
	if err != nil {
		return nil, err
	}

	return reflect.TypeOf(s.Children()[0]), nil
}

// uniformChildren returns true if all the nodes of the segment
// are of a uniform type.
func (s *SegmentNode) uniformChildren() (bool, error) {
	if len(s.Children()) == 0 {
		return true, nil
	}

	typs := map[string]struct{}{}
	for _, elem := range s.Children() {
		typs[reflect.TypeOf(elem).String()] = struct{}{}
	}

	if len(typs) > 1 {
		// Sorted, so that the message is the same each time.
		return false, errz.Errorf("segment [%d] has more than one element node type: [%s]", s.SegIndex(),
			strings.Join(slices.Sorted(maps.Keys(typs)), ", "))
	}

	return true, nil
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
//     "@src | .tbl", "@src.tbl" or ".tbl", or in a join. Naming the source
//     again, as in "@src | @src.tbl", is harmless, and is allowed.
//
// It must run before the narrow functions, which need valid segments.
func verifySegments(a *AST) error {
	for i, seg := range a.segs {
		elems := seg.Children()
		if len(elems) == 0 {
			continue
		}

		// A selector is a table in the first segment, or in the one after a
		// handle: see narrowTblSel.
		var handle string
		if first := a.segs[0].Children(); i == 1 && len(first) > 0 {
			if node, ok := first[0].(*HandleNode); ok {
				handle = node.Handle()
			}
		}
		selKind := elemColumn
		if i == 0 || handle != "" {
			selKind = elemTable
		}

		var firstKind segmentElemKind
		for j, elem := range elems {
			var kind segmentElemKind
			switch elem := elem.(type) {
			case *HandleNode:
				if i > 0 {
					return errorf("invalid query: {%s} isn't at the start of the query", segmentElemText(elem))
				}
			case *TblSelectorNode:
				if i > 0 && elem.Handle() != handle {
					return errorf("invalid query: {%s} isn't at the start of the query", segmentElemText(elem))
				}
				kind = elemTable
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
				return errorf("invalid query: {%s} can't share a segment with {%s}",
					segmentElemText(elem), segmentElemText(elems[0]))
			}
		}
	}
	return nil
}

// segmentElemText returns the text of an element of a segment.
func segmentElemText(elem Node) string {
	if tbl, ok := elem.(*TblSelectorNode); ok {
		return tbl.Handle() + tbl.Text()
	}
	return elem.Text()
}
