package sl3shared

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModuleColumns(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name string
		tbl  string
		ddl  string
		want []string
	}{
		{
			name: "fts5_with_options",
			tbl:  "docs",
			ddl:  `CREATE VIRTUAL TABLE docs USING fts5(body, title UNINDEXED, tokenize = 'porter ascii', prefix='2 3')`,
			want: []string{"body", "title", "docs", "rank"},
		},
		{
			name: "fts4_if_not_exists_schema_quoted",
			tbl:  "Docs",
			ddl:  `CREATE VIRTUAL TABLE IF NOT EXISTS main.Docs USING FTS4(a TEXT, "b, c", tokenize=porter, notindexed=a)`,
			want: []string{"a", "b, c", "Docs", "docid"},
		},
		{
			name: "rtree_auxiliary_column",
			tbl:  "geo",
			ddl:  `CREATE VIRTUAL TABLE geo USING rtree(id, minx, maxx, +label)`,
			want: []string{"id", "minx", "maxx", "label"},
		},
		{
			name: "quoting",
			tbl:  "t",
			ddl:  "CREATE VIRTUAL TABLE t USING m([x y], `z`, \"q\"\"r\", 'w')",
			want: []string{"x y", "z", `q"r`, "w"},
		},
		{
			name: "nested_parentheses",
			tbl:  "t",
			ddl:  `CREATE VIRTUAL TABLE t USING m(a, opt=(1, 2), b)`,
			want: []string{"a", "b"},
		},
		{
			name: "comments",
			tbl:  "t",
			ddl:  "CREATE VIRTUAL TABLE t USING m(a /* , fake */, b -- c\n)",
			want: []string{"a", "b"},
		},
		{
			name: "duplicate",
			tbl:  "t",
			ddl:  `CREATE VIRTUAL TABLE t USING m(a, A)`,
			want: []string{"a"},
		},
		{
			name: "only_options",
			tbl:  "t",
			ddl:  `CREATE VIRTUAL TABLE t USING m(opt=1)`,
			want: nil,
		},
		{
			name: "no_arguments",
			tbl:  "t",
			ddl:  `CREATE VIRTUAL TABLE t USING m`,
			want: nil,
		},
		{
			name: "unterminated",
			tbl:  "t",
			ddl:  `CREATE VIRTUAL TABLE t USING m(a, b`,
			want: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, moduleColumns(tc.tbl, tc.ddl))
		})
	}
}
