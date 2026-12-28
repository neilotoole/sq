package sqlserver

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
)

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
