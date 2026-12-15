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

// TestRenderFuncAvg checks that avg() casts its result to DOUBLE: Databricks'
// avg() over a DECIMAL column returns a DECIMAL (#1934).
func TestRenderFuncAvg(t *testing.T) {
	require.Equal(t, "CAST(avg(`actor_id`) AS DOUBLE)", renderFunc(t, ".actor | avg(.actor_id)"))
	require.Equal(t, "CAST(avg(`amount`) AS DOUBLE)", renderFunc(t, ".payment | avg(.amount)"))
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
		Args:      map[string]string{"name": `O'B\`},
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
