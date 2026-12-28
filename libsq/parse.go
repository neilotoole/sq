package libsq

import (
	"context"
	"encoding/json"
	"math"
	"strconv"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
)

// parseQuery parses the SLQ query, and sets the bounds of its row ranges from
// the query variables in qc.Args. The query plan depends on those bounds.
func parseQuery(ctx context.Context, qc *QueryContext, query string) (*ast.AST, error) {
	a, err := ast.Parse(lg.FromContext(ctx), query)
	if err != nil {
		return nil, err
	}

	for _, rr := range ast.FindNodes[*ast.RowRangeNode](a) {
		if err = rr.Resolve(func(arg *ast.ArgNode) (int, error) {
			return rowRangeArg(qc.Args, rr, arg)
		}); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// rowRangeArg returns the value in args of arg, a query variable in rr. It must
// be a whole number of zero or more, in any JSON form: 100, 100.0 and 1e2 are
// the same. The error doesn't include the value, which can be sensitive.
func rowRangeArg(args map[string]any, rr *ast.RowRangeNode, arg *ast.ArgNode) (int, error) {
	val, err := render.ArgValue(args, arg)
	if err != nil {
		return 0, err
	}

	var got string
	switch val := val.(type) {
	case json.Number:
		if num, ok := wholeNumber(string(val)); ok {
			return num, nil
		}
	case string:
		got = ", but is a string"
	case bool:
		got = ", but is a boolean"
	default:
		got = ", but is null"
	}
	return 0, errz.Errorf("query variable %s in row range %s must be a whole number of zero or more%s",
		arg.Text(), rr.Text(), got)
}

// wholeNumber returns the value of s, a JSON number, if it's a whole number of
// zero or more. If it's larger than an int, wholeNumber returns the largest
// int, as for a number that's typed into a row range.
func wholeNumber(s string) (num int, ok bool) {
	if num, err := strconv.Atoi(s); err == nil {
		return num, num >= 0
	}
	// The error is that s is out of range. Then f is infinite.
	f, _ := strconv.ParseFloat(s, 64)
	switch {
	case f < 0 || f != math.Trunc(f):
		return 0, false
	case f >= math.MaxInt:
		return math.MaxInt, true
	default:
		return int(f), true
	}
}
