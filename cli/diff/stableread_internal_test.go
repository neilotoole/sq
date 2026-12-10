package diff

import (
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

// columns returns a column for each of specs: a name and a type, separated by
// a space, such as "id UInt32". A leading "-" makes the column one that
// SELECT * doesn't return (metadata.Column.Invisible).
func columns(specs ...string) []*metadata.Column {
	cols := make([]*metadata.Column, len(specs))
	for i, spec := range specs {
		spec, invisible := strings.CutPrefix(spec, "-")
		name, colType, _ := strings.Cut(spec, " ")
		cols[i] = &metadata.Column{Name: name, ColumnType: colType, Invisible: invisible}
	}
	return cols
}

// mergeTree returns a table of the test's stored-order table type, with
// columns per specs (see columns).
func mergeTree(layout *metadata.Layout, specs ...string) *metadata.Table {
	return &metadata.Table{DBTableType: "MergeTree", Layout: layout, Columns: columns(specs...)}
}

// view is like mergeTree, but returns a table of a type that has no stored
// order.
func view(specs ...string) *metadata.Table {
	return &metadata.Table{DBTableType: "View", Columns: columns(specs...)}
}

// variantUnsortable is a dialect.StableRead.Unsortable that reports the
// Variant types.
func variantUnsortable(colType string) bool {
	return strings.HasPrefix(colType, "Variant(")
}

// partPosition is a dialect.StableRead.StoredOrder: a table of type
// "MergeTree" stores its rows in order of the columns _pi and _po.
func partPosition(dbTableType string) []string {
	if dbTableType == "MergeTree" {
		return []string{"_pi", "_po"}
	}
	return nil
}

func TestComparedColumns(t *testing.T) {
	cols := columns("a UInt32", "-m String", "b String", "-e UInt8")
	md := &metadata.Table{Columns: []*metadata.Column{cols[0], nil, cols[1], cols[2], cols[3]}}
	require.Equal(t, []*metadata.Column{cols[0], cols[2]}, comparedColumns(md))
	require.Empty(t, comparedColumns(&metadata.Table{}))
}

func TestSortPrefix(t *testing.T) {
	testCases := []struct {
		name   string
		layout *metadata.Layout
		want   []keyTerm
	}{
		{name: "no_layout", layout: nil, want: nil},
		{name: "no_sort_order", layout: &metadata.Layout{}, want: nil},
		{
			// The positions are among the columns that SELECT * returns: b
			// is the second of them, though it's the table's third column.
			name:   "columns",
			layout: sortOrder("b", "a desc"),
			want:   []keyTerm{{pos: 1}, {pos: 0, desc: true}},
		},
		{
			name:   "stops_at_expr",
			layout: sortOrder("a", "expr:toDate(ts)", "b"),
			want:   []keyTerm{{pos: 0}},
		},
		{name: "expr_first", layout: sortOrder("expr:toDate(ts)", "a"), want: nil},
		{
			name:   "stops_at_invisible",
			layout: sortOrder("a", "m", "b"),
			want:   []keyTerm{{pos: 0}},
		},
		{name: "invisible_first", layout: sortOrder("m", "a"), want: nil},
		{
			name:   "stops_at_unknown_column",
			layout: sortOrder("a", "nope", "b"),
			want:   []keyTerm{{pos: 0}},
		},
		{
			name:   "stops_at_unsortable",
			layout: sortOrder("a", "v", "b"),
			want:   []keyTerm{{pos: 0}},
		},
		{
			name:   "stops_at_repeated_column",
			layout: sortOrder("b", "a", "b", "v"),
			want:   []keyTerm{{pos: 1}, {pos: 0}},
		},
	}

	sr := dialect.StableRead{OrderByColumns: true, Unsortable: variantUnsortable}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			md := &metadata.Table{
				Layout:  tc.layout,
				Columns: columns("a UInt32", "-m UInt32", "b UInt32", "v Variant(String, UInt8)"),
			}
			require.Equal(t, tc.want, sortPrefix(md, sr, comparedColumns(md)))
		})
	}
}

// TestSideOrder tests the order of a read whose other side isn't ordered.
func TestSideOrder(t *testing.T) {
	// The columns include one with an empty name, as SQLite permits, and pa,
	// an ALIAS column that a source setting makes SELECT * return.
	specs := []string{
		"id UInt32", "v Variant(String, UInt8)", " TEXT", "-m String", "name String", "pa UInt32",
		"-e UInt8", "-al UInt64",
	}
	ordered := dialect.StableRead{OrderByColumns: true}
	unsortable := dialect.StableRead{OrderByColumns: true, Unsortable: variantUnsortable}
	stored := dialect.StableRead{OrderByColumns: true, Unsortable: variantUnsortable, StoredOrder: partPosition}

	testCases := []struct {
		name string
		md   *metadata.Table
		sr   dialect.StableRead
		want []orderTerm
	}{
		{
			// The column with no name can't be ordered by, and the columns
			// that SELECT * doesn't return aren't.
			name: "compared_columns",
			md:   mergeTree(nil, specs...),
			sr:   ordered,
			want: []orderTerm{{col: "id"}, {col: "v"}, {col: "name"}, {col: "pa"}},
		},
		{
			name: "skip_unsortable",
			md:   mergeTree(nil, specs...),
			sr:   unsortable,
			want: []orderTerm{{col: "id"}, {col: "name"}, {col: "pa"}},
		},
		{
			name: "sort_order_first",
			md:   mergeTree(sortOrder("name desc", "id"), specs...),
			sr:   unsortable,
			want: []orderTerm{{col: "name", desc: true}, {col: "id"}, {col: "pa"}},
		},
		{
			name: "sort_order_ends_at_invisible",
			md:   mergeTree(sortOrder("m", "name"), specs...),
			sr:   unsortable,
			want: []orderTerm{{col: "id"}, {col: "name"}, {col: "pa"}},
		},
		{
			// The order leaves out v and the column with no name, so the
			// table's stored order comes last.
			name: "stored_order_last",
			md:   mergeTree(sortOrder("name"), specs...),
			sr:   stored,
			want: []orderTerm{{col: "name"}, {col: "id"}, {col: "pa"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			// Every compared column is ordered by, so rows that tie are the
			// same row to the diff.
			name: "no_stored_order_when_no_column_left_out",
			md:   mergeTree(nil, "id UInt32", "-m String", "name String"),
			sr:   stored,
			want: []orderTerm{{col: "id"}, {col: "name"}},
		},
		{
			name: "table_type_has_no_stored_order",
			md:   view("id UInt32", "v Variant(String, UInt8)"),
			sr:   stored,
			want: []orderTerm{{col: "id"}},
		},
		{
			// The table has its own _po column, so ordering by _po wouldn't
			// give the stored order.
			name: "stored_order_column_shadowed",
			md:   mergeTree(nil, "id UInt32", "v Variant(String, UInt8)", "-_po UInt64"),
			sr:   stored,
			want: []orderTerm{{col: "id"}},
		},
		{
			name: "stored_order_alone",
			md:   mergeTree(nil, "v Variant(String, UInt8)"),
			sr:   stored,
			want: []orderTerm{{col: "_pi"}, {col: "_po"}},
		},
		{
			name: "nothing_to_order_by",
			md:   view("v Variant(String, UInt8)"),
			sr:   stored,
			want: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sideOrder(tc.md, tc.sr))

			// stableOrders gives the same order to the one side that's
			// ordered, whichever side it is.
			other := view("id UInt32")
			got1, got2, sameOrder := stableOrders(tc.md, other, tc.sr, dialect.StableRead{})
			require.Equal(t, tc.want, got1)
			require.Nil(t, got2)
			require.False(t, sameOrder)

			got1, got2, sameOrder = stableOrders(other, tc.md, dialect.StableRead{}, tc.sr)
			require.Nil(t, got1)
			require.Equal(t, tc.want, got2)
			require.False(t, sameOrder)
		})
	}
}

func TestStableOrders(t *testing.T) {
	// table returns a table with columns a, b and c.
	table := func(layout *metadata.Layout) *metadata.Table {
		return mergeTree(layout, "a UInt32", "b UInt32", "c String")
	}
	// retyped returns a table like table(layout), but with column name of type
	// colType.
	retyped := func(layout *metadata.Layout, name, colType string) *metadata.Table {
		md := table(layout)
		md.Column(name).ColumnType = colType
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
	chUnsortable := dialect.StableRead{OrderByColumns: true, Unsortable: variantUnsortable}
	// chStored has a stored order for the tables that mergeTree returns, but
	// not for those that view returns.
	chStored := dialect.StableRead{OrderByColumns: true, Unsortable: variantUnsortable, StoredOrder: partPosition}

	const enum = "Enum8('b' = 1, 'a' = 2)"

	testCases := []struct {
		name         string
		md1, md2     *metadata.Table
		sr1, sr2     dialect.StableRead
		want1, want2 []orderTerm
		// wantSameOrder is whether both reads are ordered alike by every
		// column the diff compares.
		wantSameOrder bool
	}{
		{
			name: "same_key",
			md1:  table(sortOrder("b", "a")), md2: table(sortOrder("b", "a")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "shared_start",
			md1:  table(sortOrder("b", "a")), md2: table(sortOrder("b", "c")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "different_keys",
			md1:  table(sortOrder("b")), md2: table(sortOrder("c")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "different_directions",
			md1:  table(sortOrder("b desc")), md2: table(sortOrder("b")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "same_desc_key",
			md1:  table(sortOrder("b desc")), md2: table(sortOrder("b desc")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "one_side_no_key",
			md1:  table(sortOrder("b")), md2: table(nil),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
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
			name: "neither_side_ordered",
			md1:  table(sortOrder("b")), md2: table(sortOrder("b")),
			sr1: pg, sr2: dialect.StableRead{},
		},
		{
			name: "other_side_no_metadata",
			md1:  table(sortOrder("b")), md2: nil,
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: nil,
		},
		{name: "no_metadata", md1: nil, md2: nil, sr1: ch, sr2: ch},
		{
			// The columns are paired by position, so each side orders by its
			// own names, and the two sort orders share their first position.
			name: "renamed_columns",
			md1:  table(sortOrder("b")),
			md2:  mergeTree(sortOrder("y"), "x UInt32", "y UInt32", "z String"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "y"}, {col: "x"}, {col: "z"}},
			wantSameOrder: true,
		},
		{
			// Each a is compared with the other table's b, not its a.
			name: "swapped_names",
			md1:  mergeTree(nil, "a String", "b UInt8"),
			md2:  mergeTree(nil, "b String", "a UInt8"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}},
			want2:         []orderTerm{{col: "b"}, {col: "a"}},
			wantSameOrder: true,
		},
		{
			// Both sort orders are (a), but a is at a different position in
			// each table, so they share no position.
			name: "key_column_at_other_position",
			md1:  mergeTree(sortOrder("a"), "b UInt32", "a UInt32"),
			md2:  mergeTree(sortOrder("a"), "a UInt32", "b UInt32"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}},
			wantSameOrder: true,
		},
		{
			// A column that SELECT * doesn't return isn't paired with the
			// other table's column of the same name.
			name: "hidden_column_shares_name",
			md1:  mergeTree(nil, "a UInt8", "id UInt8", "-b String"),
			md2:  mergeTree(nil, "b UInt8", "id UInt8", "-a UInt16"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "id"}},
			want2:         []orderTerm{{col: "b"}, {col: "id"}},
			wantSameOrder: true,
		},
		{
			name: "hidden_unsortable_column_shares_name",
			md1:  mergeTree(nil, "a String"),
			md2:  mergeTree(nil, "b String", "-a Variant(String, UInt8)"),
			sr1:  chUnsortable, sr2: chUnsortable,
			want1:         []orderTerm{{col: "a"}},
			want2:         []orderTerm{{col: "b"}},
			wantSameOrder: true,
		},
		{
			// A column whose types sort differently is left out of both
			// orders.
			name: "type_differs",
			md1:  table(nil), md2: retyped(nil, "a", enum),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			name: "type_differs_renamed",
			md1:  mergeTree(nil, "status "+enum, "id UInt32"),
			md2:  mergeTree(nil, "state String", "id UInt32"),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "id"}},
			want2: []orderTerm{{col: "id"}},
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
			name: "same_sort_type",
			md1:  table(sortOrder("a")), md2: retyped(sortOrder("a"), "a", "Nullable(UInt32)"),
			sr1: chSortType, sr2: chSortType,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			// A column that one side can't order by is left out of both.
			name: "unsortable_on_one_side",
			md1:  retyped(nil, "a", "Variant(String, UInt8)"), md2: table(nil),
			sr1: chUnsortable, sr2: chUnsortable,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			// Neither table has a stored order, and no other column is left
			// to order by, so both sides are ordered by the columns whose
			// types differ.
			name: "every_type_differs",
			md1:  table(sortOrder("b")),
			md2:  mergeTree(sortOrder("y"), "x UUID", "y Int8", "z Int8"),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "x"}, {col: "y"}, {col: "z"}},
		},
		{
			// As every_type_differs, but one side can't order by its first
			// column, so neither does.
			name: "every_type_differs_one_unsortable",
			md1:  mergeTree(nil, "a Variant(String, UInt8)", "b String", "c UInt8"),
			md2:  table(nil),
			sr1:  chUnsortable, sr2: chUnsortable,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			// The second table's b and c have no counterpart, and are ordered
			// by after the columns that do.
			name: "more_columns_on_one_side",
			md1:  mergeTree(nil, "a UInt32"),
			md2:  table(sortOrder("b")),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "a"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			name: "more_columns_on_one_side_type_differs",
			md1:  mergeTree(nil, "a String"),
			md2:  table(nil),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "a"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			// The orders leave out a, so each table's stored order comes
			// last: rows that tie on b and c come back in the order the
			// table stores them.
			name: "stored_order_last",
			md1:  table(sortOrder("b")), md2: retyped(sortOrder("b"), "a", enum),
			sr1: chStored, sr2: chStored,
			want1: []orderTerm{{col: "b"}, {col: "c"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			name: "stored_order_for_unsortable",
			md1:  mergeTree(nil, "a UInt32", "v Variant(String, UInt8)"),
			md2:  mergeTree(nil, "a UInt32", "v Variant(String, UInt8)"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "a"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "a"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			name: "stored_order_on_one_side",
			md1:  mergeTree(nil, "a "+enum, "b UInt32"),
			md2:  view("a String", "b UInt32"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "b"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "b"}},
		},
		{
			// Every column is ordered by, so no stored order is needed.
			name: "no_stored_order_when_no_column_left_out",
			md1:  table(sortOrder("b")), md2: table(nil),
			sr1: chStored, sr2: chStored,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			// No column is left to order by, so both tables are read in
			// their stored order.
			name: "stored_order_alone",
			md1:  mergeTree(nil, "a "+enum, "b UInt8"),
			md2:  mergeTree(nil, "a String", "b String"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "_pi"}, {col: "_po"}},
		},
		{
			// As stored_order_alone, but the second table has no stored
			// order, so both sides are ordered by the columns whose types
			// differ.
			name: "every_type_differs_one_stored_order",
			md1:  mergeTree(nil, "a "+enum, "b UInt8"),
			md2:  view("a String", "b String"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "a"}, {col: "b"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}},
		},
		{
			// As every_type_differs_one_stored_order, but neither side
			// orders by v, so the first table's stored order comes last.
			name: "every_type_differs_then_stored_order",
			md1:  mergeTree(nil, "a "+enum, "v Variant(String, UInt8)"),
			md2:  view("a String", "v Variant(String, UInt8)"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "a"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "a"}},
		},
		{
			// The tables have their own _po column, so neither has a stored
			// order.
			name: "stored_order_column_shadowed",
			md1:  mergeTree(nil, "a "+enum, "_po UInt64"),
			md2:  mergeTree(nil, "a String", "_po UInt64"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "_po"}},
			want2: []orderTerm{{col: "_po"}},
		},
		{
			name: "type_differs_other_side_unordered",
			md1:  retyped(sortOrder("c"), "c", enum), md2: table(nil),
			sr1: ch, sr2: pg,
			want1: []orderTerm{{col: "c"}, {col: "a"}, {col: "b"}},
			want2: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got1, got2, sameOrder := stableOrders(tc.md1, tc.md2, tc.sr1, tc.sr2)
			require.Equal(t, tc.want1, got1)
			require.Equal(t, tc.want2, got2)
			require.Equal(t, tc.wantSameOrder, sameOrder)

			// The two sides are treated alike.
			got2, got1, sameOrder = stableOrders(tc.md2, tc.md1, tc.sr2, tc.sr1)
			require.Equal(t, tc.want1, got1)
			require.Equal(t, tc.want2, got2)
			require.Equal(t, tc.wantSameOrder, sameOrder)
		})
	}
}

func TestOrderedDataQuery(t *testing.T) {
	td := source.Table{Handle: "@ch", Name: "t"}
	require.Equal(t, `@ch."t"`, orderedDataQuery(td, nil))

	terms := []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "my-col", desc: true}}
	require.Equal(t, `@ch."t" | order_by(."b"-, ."a", ."my-col"-)`, orderedDataQuery(td, terms))
}
