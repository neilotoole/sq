package ast

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
)

func TestFuncNode_IsDirectProjection(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name  string
		query string
		want  bool
	}{
		{"standalone", `.payment | avg(.amount)`, true},
		{"alias", `.payment | avg(.amount):mean`, true},
		{"parenthesized_alias", `.payment | ((avg(.amount))):mean`, true},
		{"ordered_alias", `.payment | avg(.amount):mean | order_by(.mean)`, true},
		{"function_argument", `.payment | _round(avg(.amount)):mean`, false},
		{"unary_expression", `.payment | -avg(.amount):mean`, false},
		{"having", `.payment | .customer_id | group_by(.customer_id) | having(avg(.amount) > 1)`, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, err := Parse(lg.Discard(), tc.query)
			require.NoError(t, err)
			fns := FindNodes[*FuncNode](a)
			i := slices.IndexFunc(fns, func(fn *FuncNode) bool { return fn.FuncName() == FuncNameAvg })
			require.NotEqual(t, -1, i, "query must contain avg()")
			require.Equal(t, tc.want, fns[i].IsDirectProjection())
		})
	}
}
