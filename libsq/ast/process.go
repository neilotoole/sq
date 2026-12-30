package ast

import "strings"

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
// If the column names the table that's being joined, the table name says
// nothing more, so this:
//
//	.customer | join(.address, .address.address_id)
//
// becomes:
//
//	.customer | join(.address, .address_id)
//
// Otherwise, it names an earlier table, not always the one just before the join.
// The condition becomes a comparison with the joined table's column, so this:
//
//	.customer | join(.rental, .customer_id) | join(.address, .customer.address_id)
//
// becomes:
//
//	.customer | join(.rental, .customer_id) | join(.address, .customer.address_id == .address.address_id)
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

	tblName := join.Table().TblAliasOrName()
	if strings.EqualFold(sel.TblName(), tblName) {
		// The SelectorNode's names are the table and then the column.
		colSel := *sel.SelectorNode
		colSel.name0, colSel.name1 = sel.ColName(), ""
		return nodeReplace(sel, &ColSelectorNode{SelectorNode: &colSel, colName: sel.ColName()})
	}

	joinedSel := *sel.SelectorNode
	joinedSel.name0 = tblName
	joined, err := newTblColSelectorNode(&joinedSel)
	if err != nil {
		return err
	}
	op := &OperatorNode{baseNode: baseNode{parent: pred, text: "=="}}
	return pred.SetChildren([]Node{sel, op, joined})
}
