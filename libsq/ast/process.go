package ast

import (
	"slices"
	"strings"
)

// narrowTblSel takes a generic selector, and if appropriate, converts it
// to an *ast.TblSelectorNode.
func narrowTblSel(_ *Walker, node Node) error {
	// node is guaranteed to be a selector node
	sel, ok := node.(*SelectorNode)
	if !ok {
		return errorf("expected %T but got %T", sel, node)
	}

	seg, ok := sel.Parent().(*SegmentNode)
	if !ok {
		return nil
	}

	var (
		tblSel *TblSelectorNode
		err    error
	)

	if seg.SegIndex() == 0 {
		// If this is the first segment, then the selector MUST refer
		// to a table. E.g.
		//
		//  $ sq '.data'
		//
		// ".data" must be a table.
		if tblSel, err = newTblSelector(sel); err != nil {
			return err
		}

		return nodeReplace(sel, tblSel)
	}

	// A handle is always its segment's only element: see verifySegments.
	prev := seg.Prev().Children()
	if len(prev) == 0 {
		return nil // The previous segment is ".[]".
	}
	if handleNode, ok := prev[0].(*HandleNode); ok {
		// this means that this selector must be a table selector
		if tblSel, err = newTblSelector(sel); err != nil {
			return err
		}
		tblSel.handle = handleNode.Text()
		return nodeReplace(sel, tblSel)
	}

	return nil
}

// narrowTblColSel takes a generic selector, and if appropriate, replaces it
// with a TblColSelectorNode.
func narrowTblColSel(w *Walker, node Node) error {
	// node is guaranteed to be type SelectorNode
	sel, ok := node.(*SelectorNode)
	if !ok {
		return errorf("expected %T but got %T", sel, node)
	}

	parent := sel.Parent()
	switch parent := parent.(type) {
	case *FuncNode, *OrderByTermNode, *GroupByNode, *ExprNode:
		if sel.name1 == "" {
			return nil
		}

		tblColSelNode, err := newTblColSelectorNode(sel)
		if err != nil {
			return err
		}
		return nodeReplace(sel, tblColSelNode)
	case *SegmentNode:
		// if the parent is a segment, this is a "top-level" selector.
		// Only top-level selectors after the final table seg are
		// converted to TblColSelectorNode.
		tblSeg, err := NewInspector(w.root.(*AST)).FindFinalTableSegment()
		if err != nil {
			return err
		}

		if parent.SegIndex() <= tblSeg.SegIndex() {
			// Skipping this selector because it's not after the final selectable segment
			return nil
		}

		if sel.name1 == "" {
			// It's only a TblColSelectorNode if name1 is set.
			// So, it's either a ColSelectorNode or a TblSelectorNode.
			return nil
		}

		tblColSelNode, err := newTblColSelectorNode(sel)
		if err != nil {
			return err
		}
		return nodeReplace(sel, tblColSelNode)

	default:
	}

	return nil
}

// narrowColSel takes a generic selector, and if appropriate, converts it to a ColSel.
func narrowColSel(w *Walker, node Node) error {
	// node is guaranteed to be type SelectorNode
	sel, ok := node.(*SelectorNode)
	if !ok {
		return errorf("expected %T but got %T", sel, node)
	}

	parent := sel.Parent()

	switch parent := parent.(type) {
	case *FuncNode, *OrderByTermNode, *GroupByNode, *ExprNode:
		colSel, err := newColSelectorNode(sel)
		if err != nil {
			return err
		}
		return nodeReplace(sel, colSel)
	case *SegmentNode:
		// if the parent is a segment, this is a "top-level" selector.
		// Only top-level selectors after the final table seg are
		// convert to colSels.
		tblSeg, err := NewInspector(w.root.(*AST)).FindFinalTableSegment()
		if err != nil {
			return err
		}

		if parent.SegIndex() <= tblSeg.SegIndex() {
			// Skipping this selector because it's not after the final selectable segment
			return nil
		}

		colSel, err := newColSelectorNode(sel)
		if err != nil {
			return err
		}
		return nodeReplace(sel, colSel)

	default:
		// Skipping this selector, as parent is not of a relevant type
	}

	return nil
}

// expandJoinCol handles a join whose condition is only a column with its table
// name. Like a column alone, as in "join(.address, .address_id)", it means that
// the column is equal in two tables. Without this, the column's value itself
// would be the condition, which is true for nearly every pair of rows.
//
// If the column names an earlier table, not always the one just before the
// join, the condition becomes a comparison with the joined table's column. So
// this:
//
//	.customer | join(.rental, .customer_id) | join(.address, .customer.address_id)
//
// becomes:
//
//	.customer | join(.rental, .customer_id) | join(.address, .customer.address_id == .address.address_id)
//
// If it names the table that's being joined, the table name says nothing more,
// so this:
//
//	.customer | join(.address, .address.address_id)
//
// becomes:
//
//	.customer | join(.address, .address_id)
//
// A name can be both, as in "@a.actor | join(@b.actor, .actor.actor_id)". Then
// it's the earlier table, as it is elsewhere in the query. If the earlier table
// is inside a subquery, it's the joined one instead, but that isn't known until
// the query is planned: see JoinNode.BindSharedName.
func expandJoinCol(_ *Walker, node Node) error {
	join, ok := node.(*JoinNode)
	if !ok {
		return errorf("expected %T but got %T", join, node)
	}
	if join.Predicate() == nil || join.Table() == nil {
		return nil
	}

	// If the column is in more than one pair of parentheses, remove the inner
	// ones: the renderer looks for a column only at the top.
	pred := join.Predicate()
	expr := pred
	for len(expr.Children()) == 1 {
		inner, isExpr := expr.Children()[0].(*ExprNode)
		if !isExpr {
			break
		}
		expr = inner
	}
	if len(expr.Children()) != 1 {
		return nil
	}
	child := expr.Children()[0]
	switch child.(type) {
	case *ColSelectorNode, *TblColSelectorNode:
	default:
		return nil
	}
	if expr != pred {
		if err := pred.SetChildren([]Node{child}); err != nil {
			return err
		}
		if err := child.SetParent(pred); err != nil {
			return err
		}
	}

	sel, ok := child.(*TblColSelectorNode)
	if !ok {
		return nil
	}

	if !namesEarlierTable(join, sel.TblName()) {
		return pred.SetChildren([]Node{withoutTable(sel)})
	}

	joinedSel := *sel.SelectorNode
	joinedSel.name0 = join.Table().TblAliasOrName()
	joined, err := newTblColSelectorNode(&joinedSel)
	if err != nil {
		return err
	}
	joined.joinTbl = join.Table()
	op := &OperatorNode{baseNode: baseNode{parent: pred, text: "=="}}
	return pred.SetChildren([]Node{sel, op, joined})
}

// withoutTable returns the selector of sel's column without its table name.
func withoutTable(sel *TblColSelectorNode) *ColSelectorNode {
	// The SelectorNode's names are the table and then the column.
	colSel := *sel.SelectorNode
	colSel.name0, colSel.name1 = sel.ColName(), ""
	return &ColSelectorNode{SelectorNode: &colSel, colName: sel.ColName()}
}

// BindSharedName is for a join in a query that reads from a subquery. There, a
// name that both the joined table and one inside the subquery have refers to the
// joined table. So if the join's condition was only a column with such a table
// name, it becomes the column alone, undoing the comparison that expandJoinCol
// made.
func (n *JoinNode) BindSharedName() error {
	pred := n.Predicate()
	if pred == nil || len(pred.Children()) != 3 {
		return nil
	}
	joined, ok := pred.Children()[2].(*TblColSelectorNode)
	if !ok || joined.JoinTable() == nil {
		return nil
	}
	sel, ok := pred.Children()[0].(*TblColSelectorNode)
	if !ok || sel.TblName() != joined.TblName() {
		return nil
	}
	return pred.SetChildren([]Node{withoutTable(sel)})
}

// namesEarlierTable returns true if name, the table name of a column in join's
// condition, is that of a table before join, and false if it's that of join's
// own table. An exact match comes first, and then one that ignores case, as some
// databases do. If the name is neither, namesEarlierTable returns true: the
// database reports the unknown name.
func namesEarlierTable(join *JoinNode, name string) bool {
	var earlier []string
	for seg := join.Segment().Prev(); seg != nil; seg = seg.Prev() {
		// Only the first table of a segment is the query's left table. Any other
		// is one that a later join reads.
		for _, child := range seg.Children() {
			var tbl *TblSelectorNode
			switch child := child.(type) {
			case *JoinNode:
				tbl = child.Table()
			case *TblSelectorNode:
				tbl = child
			}
			if tbl != nil {
				earlier = append(earlier, tbl.TblAliasOrName())
				break
			}
		}
	}

	joined := join.Table().TblAliasOrName()
	switch {
	case slices.Contains(earlier, name):
		return true
	case joined == name:
		return false
	case slices.ContainsFunc(earlier, func(s string) bool { return strings.EqualFold(s, name) }):
		return true
	default:
		return !strings.EqualFold(joined, name)
	}
}
