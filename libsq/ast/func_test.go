package ast

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
)

func TestFuncNode_Class(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		expr string
		want FuncClass
	}{
		{"count", FuncAggregate},
		{"count_unique(.first_name)", FuncAggregate},
		{"sum(.actor_id)", FuncAggregate},
		{"avg(.actor_id)", FuncAggregate},
		{"min(.actor_id)", FuncAggregate},
		{"max(.actor_id)", FuncAggregate},
		{"rownum()", FuncWindow},
		{"schema()", FuncScalar},
		{"catalog()", FuncScalar},
		{`contains(.first_name, "A")`, FuncScalar},
		{"_unknown(.actor_id)", FuncScalar},
	} {
		a, err := Parse(lg.Discard(), ".actor | "+tc.expr)
		require.NoError(t, err, tc.expr)
		fns := FindNodes[*FuncNode](a)
		require.Len(t, fns, 1, tc.expr)
		require.Equal(t, tc.want, fns[0].Class(), tc.expr)
		require.Equal(t, tc.want == FuncAggregate, fns[0].IsAggregate(), tc.expr)
	}
}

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
