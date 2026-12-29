package databricks

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/lg"
)

// renderFunc parses slq, which must contain a function call, and renders
// its first function node with the Databricks renderer.
func renderFunc(t *testing.T, slq string) string {
	t.Helper()
	d := &driveri{}
	r := d.Renderer()
	rc := &render.Context{Renderer: r, Dialect: d.Dialect(), Fragments: &render.Fragments{}}

	a, err := ast.Parse(lg.Discard(), slq)
	require.NoError(t, err)
	fn := ast.FindFirstNode[*ast.FuncNode](a)
	require.NotNil(t, fn)

	got, err := r.Function(rc, fn)
	require.NoError(t, err)
	return got
}

// TestRenderFuncSum checks that sum() casts its result to a decimal, as on
// the other cast-based drivers (#839): Databricks' sum() over an integer
// column returns BIGINT, and over a floating-point column, DOUBLE.
func TestRenderFuncSum(t *testing.T) {
	got := renderFunc(t, ".actor | sum(.actor_id)")
	require.Equal(t, "CAST(sum(`actor_id`) AS DECIMAL(38, 6))", got)
}

// TestRenderFuncAvg checks that projections widen portable averages in SQL
// and that expressions and the proprietary escape use native AVG (#1934).
func TestRenderFuncAvg(t *testing.T) {
	const projected = "coalesce(avg(`amount`), avg(`amount`) * CAST(NULL AS DOUBLE))"
	testCases := []struct {
		name string
		col  string
		sql  string
	}{
		{"direct", "avg(.amount):mean", projected + " AS `mean`"},
		{"parenthesized", "((avg(.amount))):mean", "((" + projected + ")) AS `mean`"},
		{"arithmetic", "(avg(.amount) + 1):mean", "(avg(`amount`)+1) AS `mean`"},
		{"proprietary", "_avg(.amount):mean", "avg(`amount`) AS `mean`"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRenderer()
			rc := &render.Context{Renderer: r, Dialect: (&driveri{}).Dialect()}
			a, err := ast.Parse(lg.Discard(), ".payment | "+tc.col)
			require.NoError(t, err)
			col, ok := a.Segments()[1].Children()[0].(ast.ResultColumn)
			require.True(t, ok)

			got, err := r.SelectCols(rc, []ast.ResultColumn{col})
			require.NoError(t, err)
			require.Equal(t, tc.sql, got)
		})
	}
}

// TestRenderStringLiteral checks that a string literal escapes a single
// quote and a backslash with a backslash (see quoteString).
func TestRenderStringLiteral(t *testing.T) {
	testCases := []struct {
		slq  string
		want string
	}{
		{
			slq:  `.actor | where(contains(.last_name, "O'B"))`,
			want: "`last_name` LIKE '%O\\'B%' ESCAPE '|'",
		},
		{
			slq:  `.actor | where(contains(.last_name, "a\\b"))`,
			want: "`last_name` LIKE '%a\\\\b%' ESCAPE '|'",
		},
		{
			slq:  `.actor | where(like(.last_name, "O'B%"))`,
			want: "`last_name` LIKE 'O\\'B%'",
		},
		{
			slq:  `.actor | where(icontains(.last_name, "o'b"))`,
			want: "LOWER(`last_name`) LIKE LOWER('%o\\'b%') ESCAPE '|'",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.slq, func(t *testing.T) {
			require.Equal(t, tc.want, renderFunc(t, tc.slq))
		})
	}
}

// TestRenderMatchOperand checks that a function that renders as LIKE is in
// parentheses on either side of a comparison. Databricks rejects a LIKE b = c.
func TestRenderMatchOperand(t *testing.T) {
	d := &driveri{}
	r := d.Renderer()
	for slq, want := range map[string]string{
		`.actor | where(true == contains(.a, "x"))`: "WHERE true = (`a` LIKE '%x%' ESCAPE '|')",
		`.actor | where(like(.a, "x%") != true)`:    "WHERE (`a` LIKE 'x%') != true",
	} {
		t.Run(slq, func(t *testing.T) {
			a, err := ast.Parse(lg.Discard(), slq)
			require.NoError(t, err)
			where := ast.FindFirstNode[*ast.WhereNode](a)
			require.NotNil(t, where)
			rc := &render.Context{Renderer: r, Dialect: d.Dialect(), Fragments: &render.Fragments{}}
			got, err := r.Where(rc, where)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

// TestRenderLiteralAndArg checks the backslash escaping of a string literal
// and of an --arg value, outside a function call.
func TestRenderLiteralAndArg(t *testing.T) {
	d := &driveri{}
	r := d.Renderer()

	a, err := ast.Parse(lg.Discard(), `.actor | where(.last_name == "O'B")`)
	require.NoError(t, err)
	lit := ast.FindFirstNode[*ast.LiteralNode](a)
	require.NotNil(t, lit)
	rc := &render.Context{Renderer: r, Dialect: d.Dialect(), Fragments: &render.Fragments{}}
	got, err := r.Literal(rc, lit)
	require.NoError(t, err)
	require.Equal(t, `'O\'B'`, got)

	a, err = ast.Parse(lg.Discard(), `.actor | where(.last_name == $name)`)
	require.NoError(t, err)
	expr := ast.FindFirstNode[*ast.ExprNode](a)
	require.NotNil(t, expr)
	rc = &render.Context{
		Renderer:  r,
		Dialect:   d.Dialect(),
		Fragments: &render.Fragments{},
		Args:      map[string]any{"name": `O'B\`},
	}
	got, err = r.Expr(rc, expr)
	require.NoError(t, err)
	require.Equal(t, "`last_name` = 'O\\'B\\\\'", got)
}

func TestQuoteString(t *testing.T) {
	testCases := []struct {
		in, want string
	}{
		{in: ``, want: `''`},
		{in: `abc`, want: `'abc'`},
		{in: `O'B`, want: `'O\'B'`},
		{in: `a\b`, want: `'a\\b'`},
		{in: `\'`, want: `'\\\''`},
		{in: `say "hi"`, want: `'say "hi"'`},
		{in: "a\nb", want: "'a\nb'"},
	}
	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, quoteString(tc.in))
		})
	}
}

func TestRender_rowRange(t *testing.T) {
	testCases := []struct {
		name string
		rr   *ast.RowRangeNode
		want string
	}{
		{name: "none"},
		{name: "rows", rr: &ast.RowRangeNode{Offset: 2, Limit: 3}, want: "LIMIT 3 OFFSET 2"},
		{name: "empty", rr: &ast.RowRangeNode{Offset: 5}, want: "LIMIT 0 OFFSET 5"},
		// Databricks rejects a LIMIT that's more than an int32.
		{name: "no_end", rr: &ast.RowRangeNode{Offset: 2, Limit: -1}, want: "OFFSET 2"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := newRenderer().Range(nil, tc.rr)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
