package ast

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
)

// TestParse_LogicalOperatorPrecedence verifies that the AST groups the logical
// operators as SQL does: '&&' binds tighter than '||', and both bind looser
// than comparisons. The renderer emits an expression flat, so the database
// groups the rendered SQL by its own precedence, but the renderer's == null
// rewrite reads the AST: see TestQuery_where's where_null_or.
func TestParse_LogicalOperatorPrecedence(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: `.a`, want: `.a`},
		{in: `.t.a`, want: `.t.a`},
		{in: `.a == 1 || .b == 2`, want: `((.a == 1) || (.b == 2))`},
		{in: `.a == 1 || .b == 2 && .c == 3`, want: `((.a == 1) || ((.b == 2) && (.c == 3)))`},
		{in: `.a == 1 && .b == 2 || .c == 3`, want: `(((.a == 1) && (.b == 2)) || (.c == 3))`},
		{in: `.a || .b || .c`, want: `((.a || .b) || .c)`},
		{in: `.a + 1 || .b < 2`, want: `((.a + 1) || (.b < 2))`},
		{in: `(.a || .b) && .c`, want: `((.a || .b) && .c)`},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			a, err := Parse(lg.Discard(), `@q.t | where(`+tc.in+`)`)
			require.NoError(t, err)

			wheres := FindNodes[*WhereNode](a)
			require.Len(t, wheres, 1)
			require.Equal(t, tc.want, groupingString(wheres[0].Expr()))
		})
	}
}

// groupingString returns node's text with each multi-child ExprNode wrapped
// in parentheses, showing how the AST groups an expression's operands. An
// ExprNode with a single child, such as the one a parenthesized expression
// wraps, adds no parentheses of its own.
func groupingString(node Node) string {
	expr, ok := node.(*ExprNode)
	if !ok {
		return node.Text()
	}

	children := expr.Children()
	if len(children) == 1 {
		return groupingString(children[0])
	}

	parts := make([]string, len(children))
	for i, child := range children {
		parts[i] = groupingString(child)
	}
	return "(" + strings.Join(parts, " ") + ")"
}
