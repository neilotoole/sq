package oracle

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
)

func TestGroupAliasAt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		sql  string
		want bool
	}{
		{`GROUP BY "K", abs(@"K")`, false},
		{`GROUP BY abs("K"), @"K"`, true},
		{`GROUP BY coalesce("C", @"K", 0)`, false},
		{`GROUP BY "T".@"K"`, false},
		{`HAVING @"K"."MISSING" > 0`, false},
		{`HAVING @"K""OTHER" > 0`, false},
		{`HAVING sum(@"K") > 2 AND "K" > 0`, false},
		{`HAVING sum("K") > 2 AND @"K" > 0`, true},
		{`HAVING stddev(abs(@"K")) > 0`, false},
		{`HAVING unknown_fn(@"K") > 0`, false},
		{`HAVING 'a''b sum("K"' IS NOT NULL AND (abs(@"K") > 0)`, true},
		{`HAVING "A""SUM(" > 0 AND @"K" > 0`, true},
	} {
		before, after, found := strings.Cut(tc.sql, "@")
		require.True(t, found)
		clause := render.GroupClause{
			Name:    "HAVING",
			Aliases: map[string]ast.ResultColumn{`"K"`: &ast.ExprElementNode{}},
		}
		if strings.HasPrefix(before, "GROUP BY") {
			clause.Name = "GROUP BY"
		}
		require.Equal(t, tc.want, groupAliasAt(before+after, len(before), clause), tc.sql)
	}
}
