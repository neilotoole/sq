package ast

import (
	"strconv"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

// RowRangeNode models a range, effectively {OFFSET,LIMIT}. If the range has a
// query variable, as in ".[0:$n]", then Offset and Limit aren't set until
// Resolve is called.
type RowRangeNode struct {
	// start and end are the range's bounds. A nil start is the first row, and
	// a nil end is the last. For a single row, such as ".[3]", end is nil and
	// single is true.
	start, end *rowRangeBound

	baseNode

	// Offset is the number of rows to skip.
	Offset int

	// Limit is the number of rows to return, or -1 for no limit.
	Limit int

	single bool
}

// rowRangeBound is the start or end of a row range: arg if it's a query
// variable, and otherwise num.
type rowRangeBound struct {
	arg *ArgNode
	num int
}

// Resolve sets Offset and Limit from the bounds of the range. It calls value to
// get the value of each query variable, which must not be negative.
func (rr *RowRangeNode) Resolve(value func(arg *ArgNode) (int, error)) error {
	for _, bound := range []*rowRangeBound{rr.start, rr.end} {
		if bound == nil || bound.arg == nil {
			continue
		}
		num, err := value(bound.arg)
		if err != nil {
			return err
		}
		bound.num = num
	}
	rr.setOffsetLimit()
	return nil
}

// hasArg returns true if a bound of the range is a query variable.
func (rr *RowRangeNode) hasArg() bool {
	return (rr.start != nil && rr.start.arg != nil) || (rr.end != nil && rr.end.arg != nil)
}

func (rr *RowRangeNode) setOffsetLimit() {
	rr.Offset, rr.Limit = 0, -1
	if rr.start != nil {
		rr.Offset = rr.start.num
	}
	switch {
	case rr.single:
		rr.Limit = 1
	case rr.end != nil:
		// A range that ends before it starts, such as [5:2], has no rows.
		rr.Limit = max(rr.end.num-rr.Offset, 0)
	}
}

// String implements ast.Node.
func (rr *RowRangeNode) String() string {
	return rr.Text()
}

// Range returns the offset and limit.
func (rr *RowRangeNode) Range() (offset, limit int) {
	offset = rr.Offset
	limit = rr.Limit
	return offset, limit
}

// SetParent implements ast.Node.
func (rr *RowRangeNode) SetParent(parent Node) error {
	seg, ok := parent.(*SegmentNode)
	if !ok {
		return errorf("%T requires parent of type *%s", rr, typeSegmentNode)
	}
	rr.parent = seg
	return nil
}

// VisitRowRange implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitRowRange(ctx *slq.RowRangeContext) any {
	// []      select all rows (no range)
	// [1]     select row[1]
	// [10:15] select rows 10 thru 14
	// [0:15]  select rows 0 thru 14
	// [:15]   same as above (0 thru 14)
	// [10:]   select all rows from 10 onwards

	bounds := ctx.AllRowRangeBound()
	if ctx.COLON() == nil && len(bounds) == 0 {
		// [] select all rows, aka no range
		return nil
	}

	rr := &RowRangeNode{}
	rr.ctx = ctx
	rr.text = ctx.GetText()

	switch {
	case len(bounds) == 1 && ctx.COLON() == nil:
		rr.start, rr.single = newRowRangeBound(bounds[0]), true
	case len(bounds) == 1 && ctx.COLON().GetSymbol().GetTokenIndex() < bounds[0].GetStart().GetTokenIndex():
		rr.end = newRowRangeBound(bounds[0])
	case len(bounds) == 1:
		rr.start = newRowRangeBound(bounds[0])
	case len(bounds) == 2:
		rr.start, rr.end = newRowRangeBound(bounds[0]), newRowRangeBound(bounds[1])
	default:
		return errorf("row range: expected one or two bounds but got %d", len(bounds))
	}

	if !rr.hasArg() {
		rr.setOffsetLimit()
	}
	return v.cur.AddChild(rr)
}

// VisitRowRangeBound implements slq.SLQVisitor. VisitRowRange handles the bounds.
func (v *parseTreeVisitor) VisitRowRangeBound(_ *slq.RowRangeBoundContext) any {
	return nil
}

func newRowRangeBound(ctx slq.IRowRangeBoundContext) *rowRangeBound {
	if arg, ok := ctx.Arg().(*slq.ArgContext); ok {
		return &rowRangeBound{arg: newArgNode(arg)}
	}
	// A number that's out of range becomes the largest int.
	num, _ := strconv.Atoi(ctx.GetText())
	return &rowRangeBound{num: num}
}

// verifyRowRange validates the RowRangeNode element.
func verifyRowRange(w *Walker, node Node) error {
	rr, ok := node.(*RowRangeNode)
	if !ok {
		return errorf("expected %s but got %T", typeRowRangeNode, node)
	}

	if w.state != nil {
		return errorf("only one row range element permitted")
	}

	w.state = rr
	// TODO: check that the row range is after a selectable
	return nil
}
