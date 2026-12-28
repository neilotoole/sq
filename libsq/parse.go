package libsq

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"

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
// int, as for a number that's typed into a row range. It works on the digits: a
// float64 would round 1.00000000000000001 to a whole number.
func wholeNumber(s string) (num int, ok bool) {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(s), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	whole, negative := strings.CutPrefix(whole, "-")

	// The value is digits, with the decimal point after the first point digits.
	// Outer zeros are dropped, so point can be negative, or more than len(digits).
	digits := strings.TrimLeft(whole+fraction, "0")
	point := len(digits) - len(fraction)
	digits = strings.TrimRight(digits, "0")
	if digits == "" {
		return 0, true
	}
	if exponent != "" {
		// Atoi returns the nearest int if the exponent is out of range. The
		// smaller limit keeps the sum from overflowing.
		const limit = math.MaxInt32 / 2
		exp, _ := strconv.Atoi(exponent)
		point += min(max(exp, -limit), limit)
	}
	if negative || point < len(digits) {
		return 0, false
	}

	const maxDigits = 19 // The largest int has 19 digits.
	if point > maxDigits {
		return math.MaxInt, true
	}
	val, err := strconv.Atoi(digits + strings.Repeat("0", point-len(digits)))
	if err != nil {
		return math.MaxInt, true
	}
	return val, true
}
