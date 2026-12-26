package libsq

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestSelectAliasShadowing1635(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		projection string
		want       string
	}{
		{
			name:       "shadowed",
			projection: ".actor_id:first_name, .first_name:fn",
			want:       "`actor_id` AS `first_name`, `actor`.`first_name` AS `fn`",
		},
		{
			name:       "function-argument",
			projection: ".actor_id:first_name, _upper(.first_name):fn",
			want:       "`actor_id` AS `first_name`, upper(`actor`.`first_name`) AS `fn`",
		},
		{
			name:       "unrelated",
			projection: ".actor_id:id, .first_name:fn",
			want:       "`actor_id` AS `id`, `first_name` AS `fn`",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, err := ast.Parse(nil, ".actor | "+tc.projection)
			require.NoError(t, err)
			tables := ast.FindNodes[*ast.TblSelectorNode](a)
			require.Len(t, tables, 1)
			seg, err := ast.NewInspector(a).FindColExprSegment()
			require.NoError(t, err)
			require.NotNil(t, seg)
			var cols []ast.ResultColumn
			for _, child := range seg.Children() {
				col, ok := child.(ast.ResultColumn)
				require.True(t, ok)
				cols = append(cols, col)
			}

			rndr := render.NewDefaultRenderer()
			rndr.SelectAliasesFirst = true
			p := &pipeline{rc: &render.Context{
				Renderer: rndr,
				Dialect:  dialect.Dialect{Enquote: stringz.BacktickQuote},
			}}
			got, err := p.selectCols(&queryModel{Table: tables[0], Cols: cols})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
