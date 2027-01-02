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

// testTable is a table's metadata, and the names of the columns that a read
// of the table returns, in the order it returns them (see resultColumns).
// The zero value is a table with no metadata.
type testTable struct {
	md    *metadata.Table
	names []string
}

// returning returns a copy of tt whose read returns the columns named names,
// in that order.
func (tt testTable) returning(names ...string) testTable {
	tt.names = append([]string{}, names...)
	return tt
}

// newTestTable returns a table of database table type dbTableType, with a
// column for each of specs: a name and a type, separated by a space, such as
// "id UInt32". A read of the table returns its columns in that order, except
// for those whose spec has a leading "-", which it doesn't return.
func newTestTable(dbTableType string, layout *metadata.Layout, specs ...string) testTable {
	tt := testTable{
		md:    &metadata.Table{DBTableType: dbTableType, Layout: layout},
		names: []string{},
	}
	for _, spec := range specs {
		spec, hidden := strings.CutPrefix(spec, "-")
		name, colType, _ := strings.Cut(spec, " ")
		tt.md.Columns = append(tt.md.Columns, &metadata.Column{Name: name, ColumnType: colType})
		if !hidden {
			tt.names = append(tt.names, name)
		}
	}
	return tt
}

// mergeTree returns a table of the test's stored-order table type, with
// columns per specs (see newTestTable).
func mergeTree(layout *metadata.Layout, specs ...string) testTable {
	return newTestTable("MergeTree", layout, specs...)
}

// view is like mergeTree, but returns a table of a type that has no stored
// order.
func view(specs ...string) testTable {
	return newTestTable("View", nil, specs...)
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
	tt := mergeTree(nil, "al UInt64", "a UInt32", "-m String", "b String", "-e UInt8")
	md := tt.md
	al, a, b := md.Column("al"), md.Column("a"), md.Column("b")
	md.Columns = slices.Insert(md.Columns, 1, nil)

	// The columns are those that the read returns.
	require.Equal(t, []string{"al", "a", "b"}, tt.names)
	require.Equal(t, []*metadata.Column{al, a, b}, comparedColumns(md, tt.names))

	// They're in the order that the read returns them, which isn't always the
	// table's column order.
	require.Equal(t, []*metadata.Column{a, b, al}, comparedColumns(md, []string{"a", "b", "al"}))

	// A name that the metadata has no column for keeps its position, as a
	// column that no read is ordered by.
	got := comparedColumns(md, []string{"a", "nope", "b"})
	require.Equal(t, []*metadata.Column{a, {}, b}, got)
	require.False(t, sortable(dialect.StableRead{OrderByColumns: true}, got[1]))

	require.Empty(t, comparedColumns(md, nil))
	require.Empty(t, comparedColumns(&metadata.Table{}, []string{}))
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
			// The positions are among the columns that the read returns: b
			// is the second of them, though it's the table's third column.
			name:   "columns",
			layout: sortOrder("b", "a desc"),
			want:   []keyTerm{{pos: 1}, {pos: 0, desc: true}},
		},
		{
			// The read returns pa last, though it's the table's first column.
			name:   "column_returned_out_of_table_order",
			layout: sortOrder("pa", "b", "a"),
			want:   []keyTerm{{pos: 3}, {pos: 1}, {pos: 0}},
		},
		{
			name:   "stops_at_expr",
			layout: sortOrder("a", "expr:toDate(ts)", "b"),
			want:   []keyTerm{{pos: 0}},
		},
		{name: "expr_first", layout: sortOrder("expr:toDate(ts)", "a"), want: nil},
		{
			name:   "stops_at_column_not_returned",
			layout: sortOrder("a", "m", "b"),
			want:   []keyTerm{{pos: 0}},
		},
		{name: "column_not_returned_first", layout: sortOrder("m", "a"), want: nil},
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
			// pa is an ALIAS column that a source setting makes the read
			// return, after the table's ordinary columns.
			tt := mergeTree(tc.layout, "pa UInt32", "a UInt32", "-m UInt32", "b UInt32", "v Variant(String, UInt8)").
				returning("a", "b", "v", "pa")
			require.Equal(t, tc.want, sortPrefix(tt.md, sr, comparedColumns(tt.md, tt.names)))
		})
	}
}

// TestSideOrder tests the order of a read whose other side isn't ordered.
func TestSideOrder(t *testing.T) {
	// The columns include one with an empty name, as SQLite permits, and pa,
	// an ALIAS column that a source setting makes the read return.
	specs := []string{
		"id UInt32", "v Variant(String, UInt8)", " TEXT", "-m String", "name String", "pa UInt32",
		"-e UInt8", "-al UInt64",
	}
	ordered := dialect.StableRead{OrderByColumns: true}
	unsortable := dialect.StableRead{OrderByColumns: true, Unsortable: variantUnsortable}
	stored := dialect.StableRead{OrderByColumns: true, Unsortable: variantUnsortable, StoredOrder: partPosition}

	testCases := []struct {
		name string
		tbl  testTable
		sr   dialect.StableRead
		want []orderTerm
	}{
		{
			// The column with no name can't be ordered by, and the columns
			// that the read doesn't return aren't.
			name: "compared_columns",
			tbl:  mergeTree(nil, specs...),
			sr:   ordered,
			want: []orderTerm{{col: "id"}, {col: "v"}, {col: "name"}, {col: "pa"}},
		},
		{
			// The columns are ordered by in the order that the read returns
			// them, which isn't the table's column order.
			name: "result_order",
			tbl:  mergeTree(nil, specs...).returning("pa", "name", "", "id"),
			sr:   ordered,
			want: []orderTerm{{col: "pa"}, {col: "name"}, {col: "id"}},
		},
		{
			// The metadata has no column named new, so it isn't ordered by,
			// and the table's stored order comes last.
			name: "column_without_metadata",
			tbl:  mergeTree(nil, "id UInt32", "name String").returning("id", "new", "name"),
			sr:   stored,
			want: []orderTerm{{col: "id"}, {col: "name"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			name: "skip_unsortable",
			tbl:  mergeTree(nil, specs...),
			sr:   unsortable,
			want: []orderTerm{{col: "id"}, {col: "name"}, {col: "pa"}},
		},
		{
			name: "sort_order_first",
			tbl:  mergeTree(sortOrder("name desc", "id"), specs...),
			sr:   unsortable,
			want: []orderTerm{{col: "name", desc: true}, {col: "id"}, {col: "pa"}},
		},
		{
			name: "sort_order_ends_at_column_not_returned",
			tbl:  mergeTree(sortOrder("m", "name"), specs...),
			sr:   unsortable,
			want: []orderTerm{{col: "id"}, {col: "name"}, {col: "pa"}},
		},
		{
			// The order leaves out v and the column with no name, so the
			// table's stored order comes last.
			name: "stored_order_last",
			tbl:  mergeTree(sortOrder("name"), specs...),
			sr:   stored,
			want: []orderTerm{{col: "name"}, {col: "id"}, {col: "pa"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			// Every compared column is ordered by, so rows that tie are the
			// same row to the diff.
			name: "no_stored_order_when_no_column_left_out",
			tbl:  mergeTree(nil, "id UInt32", "-m String", "name String"),
			sr:   stored,
			want: []orderTerm{{col: "id"}, {col: "name"}},
		},
		{
			name: "table_type_has_no_stored_order",
			tbl:  view("id UInt32", "v Variant(String, UInt8)"),
			sr:   stored,
			want: []orderTerm{{col: "id"}},
		},
		{
			// The table has its own _po column, so ordering by _po wouldn't
			// give the stored order.
			name: "stored_order_column_shadowed",
			tbl:  mergeTree(nil, "id UInt32", "v Variant(String, UInt8)", "-_po UInt64"),
			sr:   stored,
			want: []orderTerm{{col: "id"}},
		},
		{
			name: "stored_order_alone",
			tbl:  mergeTree(nil, "v Variant(String, UInt8)"),
			sr:   stored,
			want: []orderTerm{{col: "_pi"}, {col: "_po"}},
		},
		{
			name: "nothing_to_order_by",
			tbl:  view("v Variant(String, UInt8)"),
			sr:   stored,
			want: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			md, names := tc.tbl.md, tc.tbl.names
			require.Equal(t, tc.want, sideOrder(md, names, tc.sr))

			// stableOrders gives the same order to the one side that's
			// ordered, whichever side it is.
			other := view("id UInt32")
			got1, got2, sameOrder := stableOrders(md, other.md, names, other.names, tc.sr, dialect.StableRead{})
			require.Equal(t, tc.want, got1)
			require.Nil(t, got2)
			require.False(t, sameOrder)

			got1, got2, sameOrder = stableOrders(other.md, md, other.names, names, dialect.StableRead{}, tc.sr)
			require.Nil(t, got1)
			require.Equal(t, tc.want, got2)
			require.False(t, sameOrder)

			// So it does if the other side sorts its read, but has no
			// metadata, or no result columns, to give the order.
			for _, noOrder := range []testTable{{}, {md: other.md}} {
				got1, got2, sameOrder = stableOrders(md, noOrder.md, names, noOrder.names, tc.sr, tc.sr)
				require.Equal(t, tc.want, got1)
				require.Nil(t, got2)
				require.False(t, sameOrder)
			}
		})
	}
}

func TestStableOrders(t *testing.T) {
	// table returns a table with columns a, b and c.
	table := func(layout *metadata.Layout) testTable {
		return mergeTree(layout, "a UInt32", "b UInt32", "c String")
	}
	// retyped returns a table like table(layout), but with column name of type
	// colType.
	retyped := func(layout *metadata.Layout, name, colType string) testTable {
		tt := table(layout)
		tt.md.Column(name).ColumnType = colType
		return tt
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
		t1, t2       testTable
		sr1, sr2     dialect.StableRead
		want1, want2 []orderTerm
		// wantSameOrder is whether both reads are ordered alike by every
		// column the diff compares.
		wantSameOrder bool
	}{
		{
			name: "same_key",
			t1:   table(sortOrder("b", "a")), t2: table(sortOrder("b", "a")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "shared_start",
			t1:   table(sortOrder("b", "a")), t2: table(sortOrder("b", "c")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "different_keys",
			t1:   table(sortOrder("b")), t2: table(sortOrder("c")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "different_directions",
			t1:   table(sortOrder("b desc")), t2: table(sortOrder("b")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "same_desc_key",
			t1:   table(sortOrder("b desc")), t2: table(sortOrder("b desc")),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "b", desc: true}, {col: "a"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "one_side_no_key",
			t1:   table(sortOrder("b")), t2: table(nil),
			sr1: ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			name: "other_side_unordered",
			t1:   table(sortOrder("b")), t2: table(nil),
			sr1: ch, sr2: pg,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: nil,
		},
		{
			name: "first_side_unordered",
			t1:   table(nil), t2: table(sortOrder("c")),
			sr1: pg, sr2: ch,
			want1: nil,
			want2: []orderTerm{{col: "c"}, {col: "a"}, {col: "b"}},
		},
		{
			name: "neither_side_ordered",
			t1:   table(sortOrder("b")), t2: table(sortOrder("b")),
			sr1: pg, sr2: dialect.StableRead{},
		},
		{
			name: "other_side_no_metadata",
			t1:   table(sortOrder("b")), t2: testTable{},
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: nil,
		},
		{name: "no_metadata", t1: testTable{}, t2: testTable{}, sr1: ch, sr2: ch},
		{
			// The columns are paired by position, so each side orders by its
			// own names, and the two sort orders share their first position.
			name: "renamed_columns",
			t1:   table(sortOrder("b")),
			t2:   mergeTree(sortOrder("y"), "x UInt32", "y UInt32", "z String"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2:         []orderTerm{{col: "y"}, {col: "x"}, {col: "z"}},
			wantSameOrder: true,
		},
		{
			// Each a is compared with the other table's b, not its a.
			name: "swapped_names",
			t1:   mergeTree(nil, "a String", "b UInt8"),
			t2:   mergeTree(nil, "b String", "a UInt8"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "b"}},
			want2:         []orderTerm{{col: "b"}, {col: "a"}},
			wantSameOrder: true,
		},
		{
			// Both sort orders are (a), but a is at a different position in
			// each table, so they share no position.
			name: "key_column_at_other_position",
			t1:   mergeTree(sortOrder("a"), "b UInt32", "a UInt32"),
			t2:   mergeTree(sortOrder("a"), "a UInt32", "b UInt32"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}},
			wantSameOrder: true,
		},
		{
			// A column that SELECT * doesn't return isn't paired with the
			// other table's column of the same name.
			name: "hidden_column_shares_name",
			t1:   mergeTree(nil, "a UInt8", "id UInt8", "-b String"),
			t2:   mergeTree(nil, "b UInt8", "id UInt8", "-a UInt16"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "a"}, {col: "id"}},
			want2:         []orderTerm{{col: "b"}, {col: "id"}},
			wantSameOrder: true,
		},
		{
			name: "hidden_unsortable_column_shares_name",
			t1:   mergeTree(nil, "a String"),
			t2:   mergeTree(nil, "b String", "-a Variant(String, UInt8)"),
			sr1:  chUnsortable, sr2: chUnsortable,
			want1:         []orderTerm{{col: "a"}},
			want2:         []orderTerm{{col: "b"}},
			wantSameOrder: true,
		},
		{
			// A column whose types sort differently is left out of both
			// orders.
			name: "type_differs",
			t1:   table(nil), t2: retyped(nil, "a", enum),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			name: "type_differs_renamed",
			t1:   mergeTree(nil, "status "+enum, "id UInt32"),
			t2:   mergeTree(nil, "state String", "id UInt32"),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "id"}},
			want2: []orderTerm{{col: "id"}},
		},
		{
			// The shared sort order ends before the column, and the key
			// column after it is ordered as any other column.
			name: "type_differs_in_key",
			t1:   table(sortOrder("a", "b", "c")), t2: retyped(sortOrder("a", "b", "c"), "b", "UInt64"),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "c"}},
			want2: []orderTerm{{col: "a"}, {col: "c"}},
		},
		{
			name: "type_differs_first_in_key",
			t1:   retyped(sortOrder("a", "b"), "a", "String"), t2: table(sortOrder("a", "b")),
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			name: "same_sort_type",
			t1:   table(sortOrder("a")), t2: retyped(sortOrder("a"), "a", "Nullable(UInt32)"),
			sr1: chSortType, sr2: chSortType,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			// A column that one side can't order by is left out of both.
			name: "unsortable_on_one_side",
			t1:   retyped(nil, "a", "Variant(String, UInt8)"), t2: table(nil),
			sr1: chUnsortable, sr2: chUnsortable,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			// Neither table has a stored order, and no other column is left
			// to order by, so both sides are ordered by the columns whose
			// types differ.
			name: "every_type_differs",
			t1:   table(sortOrder("b")),
			t2:   mergeTree(sortOrder("y"), "x UUID", "y Int8", "z Int8"),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "x"}, {col: "y"}, {col: "z"}},
		},
		{
			// As every_type_differs, but one side can't order by its first
			// column, so neither does.
			name: "every_type_differs_one_unsortable",
			t1:   mergeTree(nil, "a Variant(String, UInt8)", "b String", "c UInt8"),
			t2:   table(nil),
			sr1:  chUnsortable, sr2: chUnsortable,
			want1: []orderTerm{{col: "b"}, {col: "c"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}},
		},
		{
			// The second table's b and c have no counterpart, and are ordered
			// by after the columns that do.
			name: "more_columns_on_one_side",
			t1:   mergeTree(nil, "a UInt32"),
			t2:   table(sortOrder("b")),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "a"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			name: "more_columns_on_one_side_type_differs",
			t1:   mergeTree(nil, "a String"),
			t2:   table(nil),
			sr1:  ch, sr2: ch,
			want1: []orderTerm{{col: "a"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
		},
		{
			// The orders leave out a, so each table's stored order comes
			// last: rows that tie on b and c come back in the order the
			// table stores them.
			name: "stored_order_last",
			t1:   table(sortOrder("b")), t2: retyped(sortOrder("b"), "a", enum),
			sr1: chStored, sr2: chStored,
			want1: []orderTerm{{col: "b"}, {col: "c"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "b"}, {col: "c"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			name: "stored_order_for_unsortable",
			t1:   mergeTree(nil, "a UInt32", "v Variant(String, UInt8)"),
			t2:   mergeTree(nil, "a UInt32", "v Variant(String, UInt8)"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "a"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "a"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			name: "stored_order_on_one_side",
			t1:   mergeTree(nil, "a "+enum, "b UInt32"),
			t2:   view("a String", "b UInt32"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "b"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "b"}},
		},
		{
			// Every column is ordered by, so no stored order is needed.
			name: "no_stored_order_when_no_column_left_out",
			t1:   table(sortOrder("b")), t2: table(nil),
			sr1: chStored, sr2: chStored,
			want1:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			want2:         []orderTerm{{col: "a"}, {col: "b"}, {col: "c"}},
			wantSameOrder: true,
		},
		{
			// No column is left to order by, so both tables are read in
			// their stored order.
			name: "stored_order_alone",
			t1:   mergeTree(nil, "a "+enum, "b UInt8"),
			t2:   mergeTree(nil, "a String", "b String"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "_pi"}, {col: "_po"}},
		},
		{
			// As stored_order_alone, but the second table has no stored
			// order, so both sides are ordered by the columns whose types
			// differ.
			name: "every_type_differs_one_stored_order",
			t1:   mergeTree(nil, "a "+enum, "b UInt8"),
			t2:   view("a String", "b String"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "a"}, {col: "b"}},
			want2: []orderTerm{{col: "a"}, {col: "b"}},
		},
		{
			// As every_type_differs_one_stored_order, but neither side
			// orders by v, so the first table's stored order comes last.
			name: "every_type_differs_then_stored_order",
			t1:   mergeTree(nil, "a "+enum, "v Variant(String, UInt8)"),
			t2:   view("a String", "v Variant(String, UInt8)"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "a"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "a"}},
		},
		{
			// The tables have their own _po column, so neither has a stored
			// order.
			name: "stored_order_column_shadowed",
			t1:   mergeTree(nil, "a "+enum, "_po UInt64"),
			t2:   mergeTree(nil, "a String", "_po UInt64"),
			sr1:  chStored, sr2: chStored,
			want1: []orderTerm{{col: "_po"}},
			want2: []orderTerm{{col: "_po"}},
		},
		{
			name: "type_differs_other_side_unordered",
			t1:   retyped(sortOrder("c"), "c", enum), t2: table(nil),
			sr1: ch, sr2: pg,
			want1: []orderTerm{{col: "c"}, {col: "a"}, {col: "b"}},
			want2: nil,
		},
		{
			// The first table declares its ALIAS column a before b, but its
			// read returns a after b, as ClickHouse does when a source
			// setting includes the column. So the diff compares each table's
			// b with the other's, and the two sort orders share their first
			// position.
			name: "result_order_differs_from_table_order",
			t1:   mergeTree(sortOrder("b"), "a UInt8", "b String").returning("b", "a"),
			t2:   mergeTree(sortOrder("b"), "b String", "a UInt8"),
			sr1:  ch, sr2: ch,
			want1:         []orderTerm{{col: "b"}, {col: "a"}},
			want2:         []orderTerm{{col: "b"}, {col: "a"}},
			wantSameOrder: true,
		},
		{
			// The second table has metadata, but its read's columns aren't
			// known, so it has no order, and the first table is ordered by
			// its own columns.
			name: "other_side_no_result_columns",
			t1:   table(sortOrder("b")), t2: testTable{md: table(nil).md},
			sr1: ch, sr2: ch,
			want1: []orderTerm{{col: "b"}, {col: "a"}, {col: "c"}},
			want2: nil,
		},
		{
			// The second table's metadata has no column named new, as when
			// the column was added after the metadata was fetched, so
			// neither side is ordered by that position.
			name: "column_without_metadata",
			t1:   table(nil), t2: table(nil).returning("a", "new", "c"),
			sr1: chStored, sr2: chStored,
			want1: []orderTerm{{col: "a"}, {col: "c"}, {col: "_pi"}, {col: "_po"}},
			want2: []orderTerm{{col: "a"}, {col: "c"}, {col: "_pi"}, {col: "_po"}},
		},
		{
			// With no column to compare, no order lines the rows up.
			name: "no_compared_columns",
			t1:   mergeTree(nil), t2: mergeTree(nil),
			sr1: chStored, sr2: chStored,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got1, got2, sameOrder := stableOrders(tc.t1.md, tc.t2.md, tc.t1.names, tc.t2.names, tc.sr1, tc.sr2)
			require.Equal(t, tc.want1, got1)
			require.Equal(t, tc.want2, got2)
			require.Equal(t, tc.wantSameOrder, sameOrder)

			// The two sides are treated alike.
			got2, got1, sameOrder = stableOrders(tc.t2.md, tc.t1.md, tc.t2.names, tc.t1.names, tc.sr2, tc.sr1)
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

// TestOrderPair verifies when a side's read is ordered, per its
// dialect.StableRead.OrderPair.
func TestOrderPair(t *testing.T) {
	table, view := &metadata.Table{DBTableType: "TABLE"}, &metadata.Table{DBTableType: "VIEW"}
	always := dialect.StableRead{OrderByColumns: true}
	withView := dialect.StableRead{
		OrderByColumns: true,
		OrderPair:      func(a, b string) bool { return a == "VIEW" || b == "VIEW" },
	}

	testCases := []struct {
		name     string
		sr       dialect.StableRead
		sameType bool
		md1, md2 *metadata.Table
		want     bool
	}{
		{"not_ordered", dialect.StableRead{OrderPair: withView.OrderPair}, true, view, view, false},
		{"no_order_pair", always, false, table, nil, true},
		{"two_tables", withView, true, table, table, false},
		{"view_and_table", withView, true, table, view, true},
		{"other_database_type", withView, false, view, view, false},
		{"no_metadata", withView, true, view, nil, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, orderPair(tc.sr, tc.sameType, tc.md1, tc.md2))
		})
	}
}

// TestSortClauses verifies that an ascending term has the SQL that
// dialect.StableRead.SortClause gives for its column's type, and that a
// descending term has none.
func TestSortClauses(t *testing.T) {
	require.Nil(t, sortClauses(ascTerms([]string{"a"})))

	sr := dialect.StableRead{SortClause: func(colType string) string { return "ASC /* " + colType + " */" }}
	terms := []orderTerm{
		newOrderTerm(sr, "a", "INT", false),
		newOrderTerm(sr, "b", "INT", true),
		newOrderTerm(sr, "rowid", "", false),
	}
	require.Equal(t, map[string]string{"a": "ASC /* INT */", "rowid": "ASC /*  */"}, sortClauses(terms))
}
