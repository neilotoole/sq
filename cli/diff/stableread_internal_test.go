package diff

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// sortOrder returns a metadata.Layout whose sort order is parts: each is a
// column name, or, if it starts with "expr:", an expression. A trailing " desc"
// makes the position descending.
func sortOrder(parts ...string) *metadata.Layout {
	layout := &metadata.Layout{}
	for _, p := range parts {
		part := &metadata.SortKeyPart{Direction: metadata.SortAsc}
		if name, ok := strings.CutSuffix(p, " desc"); ok {
			p, part.Direction = name, metadata.SortDesc
		}
		if expr, ok := strings.CutPrefix(p, "expr:"); ok {
			part.Expr = expr
		} else {
			part.Column = p
		}
		layout.SortOrder = append(layout.SortOrder, part)
	}
	return layout
}

func TestStableOrderTerms(t *testing.T) {
	md := &metadata.Table{Columns: []*metadata.Column{
		{Name: "id", ColumnType: "UInt32"},
		{Name: "v", ColumnType: "Variant(String, UInt8)"},
		{Name: "", ColumnType: "TEXT"},
		{Name: "m", ColumnType: "String", Invisible: true},
		{Name: "name", ColumnType: "String"},
		// An ALIAS column that a source setting makes SELECT * return.
		{Name: "pa", ColumnType: "UInt32"},
		{Name: "e", ColumnType: "UInt8", Invisible: true},
		{Name: "al", ColumnType: "UInt64", Invisible: true},
	}}
	unsortable := func(colType string) bool { return strings.HasPrefix(colType, "Variant(") }

	testCases := []struct {
		name   string
		md     *metadata.Table
		sr     dialect.StableRead
		prefix []orderTerm
		// mismatched are the columns whose types sort differently in the
		// other table.
		mismatched map[string]bool
		want       []orderTerm
	}{
		{name: "zero_value", md: md, sr: dialect.StableRead{}, want: nil},
		{
			name: "tx_stmts_only", md: md,
			sr: dialect.StableRead{TxStmts: []string{"SET LOCAL x = 1"}}, want: nil,
		},
		{name: "nil_metadata", md: nil, sr: dialect.StableRead{OrderByColumns: true}, want: nil},
		{
			name: "all_visible_columns",
			md:   md,
			sr:   dialect.StableRead{OrderByColumns: true},
			want: []orderTerm{{col: "id"}, {col: "v"}, {col: "name"}, {col: "pa"}},
		},
		{
			name: "skip_unsortable",
			md:   md,
			sr:   dialect.StableRead{OrderByColumns: true, Unsortable: unsortable},
			want: []orderTerm{{col: "id"}, {col: "name"}, {col: "pa"}},
		},
		{
			name:   "prefix_first",
			md:     md,
			sr:     dialect.StableRead{OrderByColumns: true, Unsortable: unsortable},
			prefix: []orderTerm{{col: "name", desc: true}},
			want:   []orderTerm{{col: "name", desc: true}, {col: "id"}, {col: "pa"}},
		},
		{
			name:   "skip_invisible_with_prefix",
			md:     md,
			sr:     dialect.StableRead{OrderByColumns: true},
			prefix: []orderTerm{{col: "v"}},
			want:   []orderTerm{{col: "v"}, {col: "id"}, {col: "name"}, {col: "pa"}},
		},
		{
			name:       "skip_mismatched",
			md:         md,
			sr:         dialect.StableRead{OrderByColumns: true},
			mismatched: map[string]bool{"id": true, "name": true, "nope": true},
			want:       []orderTerm{{col: "v"}, {col: "pa"}},
		},
		{
			name:       "skip_mismatched_in_prefix_order",
			md:         md,
			sr:         dialect.StableRead{OrderByColumns: true},
			prefix:     []orderTerm{{col: "pa", desc: true}},
			mismatched: map[string]bool{"id": true},
			want:       []orderTerm{{col: "pa", desc: true}, {col: "v"}, {col: "name"}},
		},
		{
			name:   "prefix_unused_without_order_by_columns",
			md:     md,
			sr:     dialect.StableRead{},
			prefix: []orderTerm{{col: "name"}},
			want:   nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, stableOrderTerms(tc.md, tc.sr, tc.prefix, tc.mismatched))
		})
	}
}

func TestSortPrefix(t *testing.T) {
	testCases := []struct {
		name   string
		layout *metadata.Layout
		want   []orderTerm
	}{
		{name: "no_layout", layout: nil, want: nil},
		{name: "no_sort_order", layout: &metadata.Layout{}, want: nil},
		{
			name:   "columns",
			layout: sortOrder("a", "b desc"),
			want:   []orderTerm{{col: "a"}, {col: "b", desc: true}},
		},
		{
			name:   "stops_at_expr",
			layout: sortOrder("a", "expr:toDate(ts)", "b"),
			want:   []orderTerm{{col: "a"}},
		},
		{name: "expr_first", layout: sortOrder("expr:toDate(ts)", "a"), want: nil},
		{
			name:   "stops_at_invisible",
			layout: sortOrder("a", "m", "b"),
			want:   []orderTerm{{col: "a"}},
		},
		{name: "invisible_first", layout: sortOrder("m", "a"), want: nil},
		{
			name:   "stops_at_unknown_column",
			layout: sortOrder("a", "nope", "b"),
			want:   []orderTerm{{col: "a"}},
		},
	}

	cols := []*metadata.Column{
		{Name: "a", ColumnType: "UInt32"},
		{Name: "b", ColumnType: "UInt32"},
		{Name: "m", ColumnType: "UInt32", Invisible: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sortPrefix(&metadata.Table{Columns: cols, Layout: tc.layout}))
		})
	}

	require.Nil(t, sortPrefix(nil))
}

func TestStableOrders(t *testing.T) {
	cols := []*metadata.Column{
		{Name: "a", ColumnType: "UInt32"},
		{Name: "b", ColumnType: "UInt32"},
		{Name: "c", ColumnType: "String"},
	}
	table := func(layout *metadata.Layout) *metadata.Table {
		return &metadata.Table{Columns: cols, Layout: layout}
	}
	// retyped returns a table like table(layout), but with column name of type
	// colType.
	retyped := func(layout *metadata.Layout, name, colType string) *metadata.Table {
		md := table(layout)
		md.Columns = slices.Clone(md.Columns)
		for i, col := range md.Columns {
			if col.Name == name {
				md.Columns[i] = &metadata.Column{Name: name, ColumnType: colType}
			}
		}
		return md
	}
	ch := dialect.StableRead{OrderByColumns: true}
	pg := dialect.StableRead{TxStmts: []string{"SET LOCAL x = 1"}}
	// chSortType sorts a Nullable type like the type it wraps.
	chSortType := dialect.StableRead{OrderByColumns: true, SortType: func(colType string) string {
		if inner, ok := strings.CutPrefix(colType, "Nullable("); ok {
			return strings.TrimSuffix(inner, ")")
		}
		return colType
	}}
	chUnsortable := dialect.StableRead{OrderByColumns: true, Unsortable: func(colType string) bool {
		return strings.HasPrefix(colType, "Variant(")
	}}

	testCases := []struct {
		name         string
		md1, md2     *metadata.Table
		sr1, sr2     dialect.StableRead
		want1, want2 []orderTerm
	}{
		{
			name: "same_key",
			md1:  table(sortOrder("b", "a")), md2: table(sortOrder("b", "a")),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
		},
		{
			name: "shared_start",
			md1:  table(sortOrder("b", "a")), md2: table(sortOrder("b", "c")),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
		},
		{
			name: "different_keys",
			md1:  table(sortOrder("b")), md2: table(sortOrder("c")),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			name: "different_directions",
			md1:  table(sortOrder("b desc")), md2: table(sortOrder("b")),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			name: "same_desc_key",
			md1:  table(sortOrder("b desc")), md2: table(sortOrder("b desc")),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "c"}},
			want2: []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "c"}},
		},
		{
			name: "one_side_no_key",
			md1:  table(sortOrder("b")), md2: table(nil),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			name: "other_side_unordered",
			md1:  table(sortOrder("b")), md2: table(nil),
			sr1: ch, sr2: pg,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: nil,
		},
		{
			name: "first_side_unordered",
			md1:  table(nil), md2: table(sortOrder("c")),
			sr1: pg, sr2: ch,
			want1: nil,
			want2: []orderTerm{{col: "c"}, {col: "a"}, {col: "b"}},
		},
		{
			// A column whose types sort differently is left out of both
			// orders.
			name: "type_differs",
			md1:  table(nil), md2: retyped(nil, "a", "Enum8('b' = 1, 'a' = 2)"),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			// The shared sort order ends before the column, and the key
			// column after it is ordered as any other column.
			name: "type_differs_in_key",
			md1:  table(sortOrder("a", "b", "c")), md2: retyped(sortOrder("a", "b", "c"), "b", "UInt64"),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "c"}},
			want2: []orderTerm{{col: "a"}, {col: "c"}},
		},
		{
			name: "type_differs_first_in_key",
			md1:  retyped(sortOrder("a", "b"), "a", "String"), md2: table(sortOrder("a", "b")),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			// No other column is left to order by, so both sides are ordered
			// by the columns whose types differ, in the first side's column
			// order.
			name: "every_type_differs",
			md1:  table(sortOrder("b")),
			md2: &metadata.Table{Layout: sortOrder("b"), Columns: []*metadata.Column{
				{Name: "c", ColumnType: "UUID"},
				{Name: "a", ColumnType: "Int8"},
				{Name: "b", ColumnType: "Int8"},
			}},
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			// As every_type_differs, but one side can't order by a, so
			// neither does.
			name: "every_type_differs_one_unsortable",
			md1: &metadata.Table{Columns: []*metadata.Column{
				{Name: "a", ColumnType: "Variant(String, UInt8)"},
				{Name: "b", ColumnType: "String"},
				{Name: "c", ColumnType: "UInt8"},
			}},
			md2: table(nil),
			sr1: chUnsortable, sr2: chUnsortable,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			// The first side has no other column to order by, so both sides
			// are also ordered by the column whose types differ.
			name: "one_side_has_no_other_column",
			md1:  &metadata.Table{Columns: []*metadata.Column{{Name: "a", ColumnType: "String"}}},
			md2:  table(nil),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "a"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}, {col: "a"}},
		},
		{
			name: "same_sort_type",
			md1:  table(sortOrder("a")), md2: retyped(sortOrder("a"), "a", "Nullable(UInt32)"),
			sr1: chSortType, sr2: chSortType,
			want1: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			// A column that one side can't order by is left out of both.
			name: "type_differs_unsortable",
			md1:  retyped(nil, "a", "Variant(String, UInt8)"), md2: table(nil),
			sr1: chUnsortable, sr2: chUnsortable,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			name: "type_differs_other_side_unordered",
			md1:  retyped(sortOrder("c"), "c", "Enum8('b' = 1, 'a' = 2)"), md2: table(nil),
			sr1: ch, sr2: pg,
			want1: []orderTerm{{col: "c"}, {col: "a"}, {col: "b"}},
			want2: nil,
		},
		{
			name: "other_side_no_metadata",
			md1:  table(sortOrder("b")), md2: nil,
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got1, got2 := stableOrders(tc.md1, tc.md2, tc.sr1, tc.sr2)
			require.Equal(t, tc.want1, got1)
			require.Equal(t, tc.want2, got2)
		})
	}
}

func TestOrderedDataQuery(t *testing.T) {
	td := source.Table{Handle: "@ch", Name: "t"}
	require.Equal(t, `@ch."t"`, orderedDataQuery(td, nil))

	terms := []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "my-col", desc: true}}
	require.Equal(t, `@ch."t" | order_by(."b"-, ."a", ."my-col"-)`, orderedDataQuery(td, terms))
}
