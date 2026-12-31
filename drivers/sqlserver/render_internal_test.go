package sqlserver

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/lg"
)

// Each nested comparison doubles the SQL, so nesting must stop at the limit
// that SQL Server has for CASE. See #1679.
func TestRenderPredicateValue_Depth(t *testing.T) {
	nest := func(levels int, left bool) string {
		s := ".a == 1"
		for range levels - 1 {
			if left {
				s = "(" + s + ") == 1"
			} else {
				s = "1 == (" + s + ")"
			}
		}
		return s
	}
	nestContains := func(levels int) string {
		return strings.Replace(nest(levels, true), ".a == 1", `contains(.a, "x")`, 1)
	}

	testCases := []struct {
		name      string
		expr      string
		wantCases int // zero if an error is expected
	}{
		{name: "left/10", expr: nest(10, true), wantCases: 1<<10 - 1},
		{name: "left/11", expr: nest(11, true)},
		{name: "left/60", expr: nest(60, true)},
		{name: "right/10", expr: nest(10, false), wantCases: 1<<10 - 1},
		{name: "right/60", expr: nest(60, false)},
		// contains renders as a comparison, so it's a level too.
		{name: "contains/10", expr: nestContains(10), wantCases: 1<<10 - 1},
		{name: "contains/11", expr: nestContains(11)},
		// The condition of iif isn't converted, but iif itself is a level.
		{name: "iif/10", expr: "_iif(" + nest(10, true) + ", 1, 0)", wantCases: 1<<9 - 1},
		{name: "iif/11", expr: "_iif(" + nest(11, true) + ", 1, 0)"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := ast.Parse(lg.Discard(), ".t | "+tc.expr+":x")
			require.NoError(t, err)

			d := &driveri{}
			r := d.Renderer()
			rc := &render.Context{Renderer: r, Dialect: d.Dialect(), Fragments: &render.Fragments{}}
			var got string
			if expr := ast.FindFirstNode[*ast.ExprElementNode](a); expr != nil {
				got, err = r.Expr(rc, expr.ExprNode())
			} else {
				got, err = r.Function(rc, ast.FindFirstNode[*ast.FuncNode](a))
			}
			if tc.wantCases == 0 {
				require.ErrorContains(t, err, "nested too deeply")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantCases, strings.Count(got, "CASE WHEN"))
		})
	}

	t.Run("where", func(t *testing.T) {
		// The outermost comparison stays a predicate, so 11 comparisons fit.
		for levels, ok := range map[int]bool{11: true, 12: false} {
			a, err := ast.Parse(lg.Discard(), ".t | where("+nest(levels, true)+")")
			require.NoError(t, err)
			where := ast.FindNodes[*ast.WhereNode](a)
			require.Len(t, where, 1)

			d := &driveri{}
			r := d.Renderer()
			rc := &render.Context{Renderer: r, Dialect: d.Dialect(), Fragments: &render.Fragments{}}
			_, err = r.Where(rc, where[0])
			require.Equal(t, ok, err == nil, "%d levels: %v", levels, err)
		}
	})
}

func TestRender_rowRange(t *testing.T) {
	testCases := []struct {
		name     string
		rr       *ast.RowRangeNode
		distinct string
		orderBy  string
		want     string
	}{
		{name: "none", want: `SELECT "a" FROM "t"`},
		{
			name: "rows", rr: &ast.RowRangeNode{Offset: 1, Limit: 2},
			want: `SELECT "a" FROM "t" ORDER BY (SELECT 0) OFFSET 1 ROWS FETCH NEXT 2 ROWS ONLY`,
		},
		{
			name: "no_limit", rr: &ast.RowRangeNode{Offset: 1, Limit: -1}, orderBy: `ORDER BY "a"`,
			want: `SELECT "a" FROM "t" ORDER BY "a" OFFSET 1 ROWS`,
		},
		// SQL Server rejects "FETCH NEXT 0 ROWS".
		{name: "empty", rr: &ast.RowRangeNode{}, want: `SELECT TOP (0) "a" FROM "t"`},
		{
			name: "empty_offset", rr: &ast.RowRangeNode{Offset: 5}, orderBy: `ORDER BY "a"`,
			want: `SELECT TOP (0) "a" FROM "t" ORDER BY "a"`,
		},
		{
			name: "empty_distinct", rr: &ast.RowRangeNode{Offset: 5}, distinct: "DISTINCT",
			want: `SELECT DISTINCT TOP (0) "a" FROM "t"`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rng, err := renderRange(nil, tc.rr)
			require.NoError(t, err)
			f := &render.Fragments{
				Distinct: tc.distinct, Columns: `"a"`, From: `FROM "t"`, OrderBy: tc.orderBy, Range: rng,
			}
			require.NoError(t, preRender(nil, f))
			got, err := render.NewDefaultRenderer().Render(nil, f)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
