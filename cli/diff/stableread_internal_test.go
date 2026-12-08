package diff

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestStableOrderCols(t *testing.T) {
	md := &metadata.Table{Columns: []*metadata.Column{
		{Name: "id", ColumnType: "UInt32"},
		{Name: "v", ColumnType: "Variant(String, UInt8)"},
		{Name: "", ColumnType: "TEXT"},
		{Name: "name", ColumnType: "String"},
	}}
	unsortable := func(colType string) bool { return strings.HasPrefix(colType, "Variant(") }

	testCases := []struct {
		name string
		md   *metadata.Table
		sr   dialect.StableRead
		want []string
	}{
		{name: "zero_value", md: md, sr: dialect.StableRead{}, want: nil},
		{name: "tx_stmts_only", md: md, sr: dialect.StableRead{TxStmts: []string{"SET LOCAL x = 1"}}, want: nil},
		{name: "nil_metadata", md: nil, sr: dialect.StableRead{OrderByColumns: true}, want: nil},
		{
			name: "all_columns",
			md:   md,
			sr:   dialect.StableRead{OrderByColumns: true},
			want: []string{"id", "v", "name"},
		},
		{
			name: "skip_unsortable",
			md:   md,
			sr:   dialect.StableRead{OrderByColumns: true, Unsortable: unsortable},
			want: []string{"id", "name"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, stableOrderCols(tc.md, tc.sr))
		})
	}

	td := source.Table{Handle: "@ch", Name: "t"}
	got := dataQuery(td, stableOrderCols(md, dialect.StableRead{OrderByColumns: true, Unsortable: unsortable}))
	require.Equal(t, `@ch."t" | order_by(."id", ."name")`, got)
}
