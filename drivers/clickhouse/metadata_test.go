package clickhouse_test

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/clickhouse"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

var _ clickhouse.Provider // Ensure package is imported

// TestBaseTypeFromClickHouseType tests unwrapping of ClickHouse type wrappers.
func TestBaseTypeFromClickHouseType(t *testing.T) {
	testCases := []struct {
		chType   string
		wantBase string
	}{
		// No wrappers.
		{"String", "String"},
		{"Int64", "Int64"},
		{"UInt16", "UInt16"},
		{"DateTime", "DateTime"},
		{"FixedString(10)", "FixedString(10)"},
		{"Decimal(18,4)", "Decimal(18,4)"},
		{"Array(String)", "Array(String)"},

		// Nullable wrapper.
		{"Nullable(UInt16)", "UInt16"},
		{"Nullable(String)", "String"},
		{"Nullable(Int64)", "Int64"},
		{"Nullable(DateTime)", "DateTime"},
		{"Nullable(FixedString(10))", "FixedString(10)"},

		// LowCardinality wrapper.
		{"LowCardinality(String)", "String"},
		{"LowCardinality(Int64)", "Int64"},

		// LowCardinality(Nullable(...)) double wrapper.
		{"LowCardinality(Nullable(String))", "String"},
		{"LowCardinality(Nullable(Int64))", "Int64"},
		{"LowCardinality(Nullable(Float64))", "Float64"},
	}

	for _, tc := range testCases {
		t.Run(tc.chType, func(t *testing.T) {
			got := clickhouse.BaseTypeFromClickHouseType(tc.chType)
			require.Equal(t, tc.wantBase, got, "Type %s", tc.chType)
		})
	}
}

// TestKindFromClickHouseType tests type mapping from ClickHouse to sq kinds.
func TestKindFromClickHouseType(t *testing.T) {
	testCases := []struct {
		chType   string
		wantKind kind.Kind
	}{
		// Integer types
		{"UInt8", kind.Int},
		{"UInt16", kind.Int},
		{"UInt32", kind.Int},
		{"UInt64", kind.Int},
		{"Int8", kind.Int},
		{"Int16", kind.Int},
		{"Int32", kind.Int},
		{"Int64", kind.Int},

		// Float types
		{"Float32", kind.Float},
		{"Float64", kind.Float},

		// String types
		{"String", kind.Text},
		{"FixedString", kind.Text},      // Base type (unlikely in practice)
		{"FixedString(10)", kind.Text},  // ClickHouse returns this format
		{"FixedString(255)", kind.Text}, // Various lengths
		{"FixedString(1)", kind.Text},   // Minimum length

		// Boolean
		{"Bool", kind.Bool},

		// Date/Time types
		{"Date", kind.Date},
		{"Date32", kind.Date},
		{"DateTime", kind.Datetime},
		{"DateTime64", kind.Datetime},
		{"DateTime64(3)", kind.Datetime},       // Millisecond precision
		{"DateTime64(6)", kind.Datetime},       // Microsecond precision
		{"DateTime64(9)", kind.Datetime},       // Nanosecond precision
		{"DateTime64(3,'UTC')", kind.Datetime}, // With timezone
		{"DateTime('UTC')", kind.Datetime},     // DateTime with timezone

		// UUID
		{"UUID", kind.UUID},

		// Decimal
		{"Decimal(18,4)", kind.Decimal},
		{"Decimal(10,2)", kind.Decimal},

		// Array (mapped to text)
		{"Array(String)", kind.Text},
		{"Array(Int32)", kind.Text},

		// Nullable wrapper
		{"Nullable(String)", kind.Text},
		{"Nullable(Int64)", kind.Int},
		{"Nullable(Float64)", kind.Float},
		{"Nullable(DateTime)", kind.Datetime},
		{"Nullable(FixedString(10))", kind.Text}, // FixedString with Nullable

		// LowCardinality wrapper
		{"LowCardinality(String)", kind.Text},
		{"LowCardinality(Nullable(String))", kind.Text},
		{"LowCardinality(FixedString(10))", kind.Text}, // FixedString with LowCardinality

		// Unknown types default to text
		{"SomeUnknownType", kind.Text},
	}

	for _, tc := range testCases {
		t.Run(tc.chType, func(t *testing.T) {
			gotKind := clickhouse.KindFromClickHouseType(tc.chType)
			require.Equal(t, tc.wantKind, gotKind, "Type %s", tc.chType)
		})
	}
}

// TestIsNullableType tests nullable type detection.
func TestIsNullableType(t *testing.T) {
	testCases := []struct {
		typeName string
		want     bool
	}{
		{"String", false},
		{"Int64", false},
		{"Nullable(String)", true},
		{"Nullable(Int64)", true},
		{"Nullable(DateTime)", true},
		{"LowCardinality(String)", false},
		{"LowCardinality(Nullable(String))", false}, // Outer wrapper is not Nullable
		{"", false},
		{"Nullabl", false}, // Too short
	}

	for _, tc := range testCases {
		t.Run(tc.typeName, func(t *testing.T) {
			got := clickhouse.IsNullableType(tc.typeName)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestIsNullableTypeUnwrapped tests nullable detection after stripping wrappers.
// This is critical for LowCardinality(Nullable(T)) types where the outer wrapper
// is not Nullable but the inner type is.
func TestIsNullableTypeUnwrapped(t *testing.T) {
	testCases := []struct {
		typeName string
		want     bool
	}{
		// Non-nullable types
		{"String", false},
		{"Int64", false},
		{"LowCardinality(String)", false},
		{"LowCardinality(Int64)", false},
		{"", false},

		// Nullable types (direct)
		{"Nullable(String)", true},
		{"Nullable(Int64)", true},
		{"Nullable(DateTime)", true},

		// Nullable types wrapped in LowCardinality - the key case this function handles
		{"LowCardinality(Nullable(String))", true},
		{"LowCardinality(Nullable(Int64))", true},
		{"LowCardinality(Nullable(Float64))", true},
		{"LowCardinality(Nullable(DateTime))", true},
	}

	for _, tc := range testCases {
		t.Run(tc.typeName, func(t *testing.T) {
			got := clickhouse.IsNullableTypeUnwrapped(tc.typeName)
			require.Equal(t, tc.want, got,
				"isNullableTypeUnwrapped(%q) = %v, want %v", tc.typeName, got, tc.want)
		})
	}
}

// TestLowCardinalityWrapperStripping specifically tests that LowCardinality
// wrappers are correctly stripped to extract the inner type.
// This test catches the off-by-one bug where chType[:14] was compared against
// "LowCardinality(" (15 chars), which would never match.
func TestLowCardinalityWrapperStripping(t *testing.T) {
	testCases := []struct {
		chType   string
		wantKind kind.Kind
		desc     string
	}{
		// These would return kind.Text with or without the fix (String default)
		{"LowCardinality(String)", kind.Text, "LowCardinality wrapping String"},

		// These REQUIRE correct wrapper stripping to return the right kind
		{"LowCardinality(Int64)", kind.Int, "LowCardinality wrapping Int64"},
		{"LowCardinality(Int32)", kind.Int, "LowCardinality wrapping Int32"},
		{"LowCardinality(UInt64)", kind.Int, "LowCardinality wrapping UInt64"},
		{"LowCardinality(Float64)", kind.Float, "LowCardinality wrapping Float64"},
		{"LowCardinality(Float32)", kind.Float, "LowCardinality wrapping Float32"},
		{"LowCardinality(DateTime)", kind.Datetime, "LowCardinality wrapping DateTime"},
		{"LowCardinality(Date)", kind.Date, "LowCardinality wrapping Date"},

		// Nested wrappers: LowCardinality(Nullable(...))
		{"LowCardinality(Nullable(Int64))", kind.Int, "LowCardinality+Nullable wrapping Int64"},
		{"LowCardinality(Nullable(Float64))", kind.Float, "LowCardinality+Nullable wrapping Float64"},
		{"LowCardinality(Nullable(DateTime))", kind.Datetime, "LowCardinality+Nullable wrapping DateTime"},

		// Edge cases
		{"LowCardinality(UUID)", kind.UUID, "LowCardinality wrapping UUID"},
		{"LowCardinality(Bool)", kind.Bool, "LowCardinality wrapping Bool"},
	}

	for _, tc := range testCases {
		t.Run(tc.chType, func(t *testing.T) {
			gotKind := clickhouse.KindFromClickHouseType(tc.chType)
			require.Equal(t, tc.wantKind, gotKind,
				"%s: expected %s but got %s", tc.desc, tc.wantKind, gotKind)
		})
	}
}

// TestNullableWrapperStripping tests that Nullable wrappers are correctly stripped.
func TestNullableWrapperStripping(t *testing.T) {
	testCases := []struct {
		chType   string
		wantKind kind.Kind
	}{
		{"Nullable(Int64)", kind.Int},
		{"Nullable(Int32)", kind.Int},
		{"Nullable(UInt64)", kind.Int},
		{"Nullable(Float64)", kind.Float},
		{"Nullable(Float32)", kind.Float},
		{"Nullable(String)", kind.Text},
		{"Nullable(DateTime)", kind.Datetime},
		{"Nullable(Date)", kind.Date},
		{"Nullable(Bool)", kind.Bool},
		{"Nullable(UUID)", kind.UUID},
	}

	for _, tc := range testCases {
		t.Run(tc.chType, func(t *testing.T) {
			gotKind := clickhouse.KindFromClickHouseType(tc.chType)
			require.Equal(t, tc.wantKind, gotKind)
		})
	}
}

// TestTableTypeFromEngine tests that ClickHouse engine names are correctly
// mapped to canonical table types (table vs view).
func TestTableTypeFromEngine(t *testing.T) {
	testCases := []struct {
		engine   string
		wantType string
	}{
		// View engines
		{"View", sqlz.TableTypeView},
		{"MaterializedView", sqlz.TableTypeView},

		// Table engines (MergeTree family)
		{"MergeTree", sqlz.TableTypeTable},
		{"ReplacingMergeTree", sqlz.TableTypeTable},
		{"SummingMergeTree", sqlz.TableTypeTable},
		{"AggregatingMergeTree", sqlz.TableTypeTable},
		{"CollapsingMergeTree", sqlz.TableTypeTable},
		{"VersionedCollapsingMergeTree", sqlz.TableTypeTable},

		// Other table engines
		{"Log", sqlz.TableTypeTable},
		{"TinyLog", sqlz.TableTypeTable},
		{"Memory", sqlz.TableTypeTable},
		{"Buffer", sqlz.TableTypeTable},
		{"Distributed", sqlz.TableTypeTable},
		{"Dictionary", sqlz.TableTypeTable},

		// Unknown/future engines should default to table
		{"SomeNewEngine", sqlz.TableTypeTable},
		{"", sqlz.TableTypeTable},
	}

	for _, tc := range testCases {
		t.Run(tc.engine, func(t *testing.T) {
			got := clickhouse.TableTypeFromEngine(tc.engine)
			require.Equal(t, tc.wantType, got,
				"tableTypeFromEngine(%q) = %q, want %q", tc.engine, got, tc.wantType)
		})
	}
}

// TestMetadata_SourceMetadata tests source metadata retrieval.
func TestMetadata_SourceMetadata(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.NotNil(t, md)

	require.Equal(t, sakila.CH, md.Handle)
	require.NotEmpty(t, md.Location)
	require.Equal(t, "sakila", md.Name)
	require.Equal(t, md.Name, md.FQName)
	require.Equal(t, md.Name, md.Schema)

	require.Equal(t, drivertype.ClickHouse, md.Driver)
	require.Equal(t, drivertype.ClickHouse, md.DBDriver)

	// sq only supports ClickHouse v25+.
	parts := strings.SplitN(md.DBVersion, ".", 2)
	require.NotEmpty(t, parts, "expected DBVersion to have major.minor format, got: %s", md.DBVersion)
	major, err := strconv.Atoi(parts[0])
	require.NoError(t, err, "expected DBVersion major to be numeric, got: %s", md.DBVersion)
	require.GreaterOrEqual(t, major, 25,
		"expected DBVersion major >= 25, got: %s", md.DBVersion)
	require.Equal(t, "ClickHouse "+md.DBVersion, md.DBProduct)

	require.Equal(t, "sakila", md.User)
	require.NotNil(t, md.Size)
	require.Greater(t, *md.Size, int64(0))

	require.NotEmpty(t, md.Tables)
	require.Greater(t, md.TableCount, int64(0))
	require.Greater(t, md.ViewCount, int64(0))
	require.Equal(t, int64(len(md.Tables)), md.TableCount+md.ViewCount)

	// Verify Table.FQName and Column.BaseType are populated.
	for _, tbl := range md.Tables {
		require.Equal(t, "sakila."+tbl.Name, tbl.FQName,
			"Table %s: FQName should be database.table", tbl.Name)

		for _, col := range tbl.Columns {
			require.NotEmpty(t, col.BaseType,
				"Table %s, Column %s: BaseType should not be empty", tbl.Name, col.Name)
		}
	}
}

// TestMetadata_TableMetadata tests table metadata retrieval.
func TestMetadata_TableMetadata(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)

	tblName := stringz.UniqTableName("test_table_meta")

	// Create a test table with a default expression.
	th.ExecSQL(src, `CREATE TABLE IF NOT EXISTS `+tblName+` (
		id Int64,
		name String DEFAULT 'unknown'
	) ENGINE = MergeTree() ORDER BY id`)
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblName) })

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.NotNil(t, md)
	require.NotEmpty(t, md.Tables, "Expected at least one table")

	// Find the test table.
	var tbl *metadata.Table
	for _, t2 := range md.Tables {
		if t2.Name == tblName {
			tbl = t2
			break
		}
	}
	require.NotNil(t, tbl, "%s not found in metadata", tblName)

	// Verify FQName.
	require.Equal(t, "sakila."+tblName, tbl.FQName)

	// Verify columns.
	require.Len(t, tbl.Columns, 2)

	idCol := tbl.Columns[0]
	require.Equal(t, "id", idCol.Name)
	require.Equal(t, "Int64", idCol.BaseType)
	require.Empty(t, idCol.DefaultValue)

	nameCol := tbl.Columns[1]
	require.Equal(t, "name", nameCol.Name)
	require.Equal(t, "String", nameCol.BaseType)
	require.Equal(t, "'unknown'", nameCol.DefaultValue)

	t.Logf("Table: %s (FQName: %s)", tbl.Name, tbl.FQName)
	for _, col := range tbl.Columns {
		t.Logf("  - %s: %s (base: %s, kind: %s, default: %q)",
			col.Name, col.ColumnType, col.BaseType, col.Kind, col.DefaultValue)
	}
}

// TestMetadata_Catalogs tests catalog/database listing.
func TestMetadata_Catalogs(t *testing.T) {
	tu.SkipShort(t, true)

	th, _, drvr, _, db := testh.NewWith(t, sakila.CH)

	catalogs, err := drvr.ListCatalogs(th.Context, db)
	require.NoError(t, err)
	require.NotEmpty(t, catalogs)
	t.Logf("Catalogs: %v", catalogs)

	// Test catalog exists.
	currentCatalog, err := drvr.CurrentCatalog(th.Context, db)
	require.NoError(t, err)
	require.NotEmpty(t, currentCatalog)
	t.Logf("Current catalog: %s", currentCatalog)

	exists, err := drvr.CatalogExists(th.Context, db, currentCatalog)
	require.NoError(t, err)
	require.True(t, exists)

	// Test non-existent catalog.
	exists, err = drvr.CatalogExists(th.Context, db, "nonexistent_db_12345")
	require.NoError(t, err)
	require.False(t, exists)
}

// TestMetadata_Schemas tests schema listing.
func TestMetadata_Schemas(t *testing.T) {
	tu.SkipShort(t, true)

	th, _, drvr, _, db := testh.NewWith(t, sakila.CH)

	schemas, err := drvr.ListSchemas(th.Context, db)
	require.NoError(t, err)
	require.NotEmpty(t, schemas)
	t.Logf("Schemas: %v", schemas)

	// Test schema exists.
	currentSchema, err := drvr.CurrentSchema(th.Context, db)
	require.NoError(t, err)
	require.NotEmpty(t, currentSchema)
	t.Logf("Current schema: %s", currentSchema)

	exists, err := drvr.SchemaExists(th.Context, db, currentSchema)
	require.NoError(t, err)
	require.True(t, exists)
}

// TestMetadata_TableNames tests table name listing.
func TestMetadata_TableNames(t *testing.T) {
	tu.SkipShort(t, true)

	th, _, drvr, _, db := testh.NewWith(t, sakila.CH)

	// List all tables.
	tables, err := drvr.ListTableNames(th.Context, db, "", true, false)
	require.NoError(t, err)
	t.Logf("Tables: %v", tables)

	// List all views.
	views, err := drvr.ListTableNames(th.Context, db, "", false, true)
	require.NoError(t, err)
	t.Logf("Views: %v", views)

	// List both tables and views.
	all, err := drvr.ListTableNames(th.Context, db, "", true, true)
	require.NoError(t, err)
	t.Logf("All objects: %v", all)
	require.GreaterOrEqual(t, len(all), len(tables))
	require.GreaterOrEqual(t, len(all), len(views))
}

// TestMetadata_UnusualColumnTypes tests that metadata retrieval handles
// ClickHouse-specific types that don't have direct sq kind equivalents.
// Types like Enum8, Array, Map, and Tuple should be assigned a Kind (falling
// back to kind.Text) and have a non-empty BaseType.
//
// This test requires a live ClickHouse instance and is skipped in short mode.
func TestMetadata_UnusualColumnTypes(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)

	const tblName = "test_unusual_col_types"

	th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblName)
	th.ExecSQL(src, `CREATE TABLE `+tblName+` (
		col_enum    Enum8('a' = 1, 'b' = 2, 'c' = 3),
		col_array   Array(Int32),
		col_map     Map(String, String),
		col_tuple   Tuple(String, Int64)
	) ENGINE = MergeTree() ORDER BY col_enum`)
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblName) })

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.NotNil(t, md)

	// Find the test table in source metadata.
	var tbl *metadata.Table
	for _, t2 := range md.Tables {
		if t2.Name == tblName {
			tbl = t2
			break
		}
	}
	require.NotNil(t, tbl, "table %s not found in metadata", tblName)
	require.Len(t, tbl.Columns, 4)

	for _, col := range tbl.Columns {
		require.NotEmpty(t, col.BaseType,
			"column %s: BaseType should not be empty", col.Name)
		require.NotEmpty(t, col.Kind.String(),
			"column %s: Kind should be assigned", col.Name)

		t.Logf("  %s: kind=%s base_type=%s column_type=%s",
			col.Name, col.Kind, col.BaseType, col.ColumnType)
	}
}

// TestResolveQualifiedColNames verifies that the ClickHouse driver strips a
// table qualifier from a result-column name only when doing so resolves a
// collision with another column, mirroring ClickHouse's own behavior of
// qualifying a name only to disambiguate duplicates. Aliases and expressions
// that merely happen to contain a dot are preserved verbatim. See #834.
func TestResolveQualifiedColNames(t *testing.T) {
	testCases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			// Default function alias (SLQ source text) contains a dot; it
			// collides with nothing, so it must be preserved verbatim.
			name: "default_func_alias_preserved",
			in:   []string{"avg(.actor_id)"},
			want: []string{"avg(.actor_id)"},
		},
		{
			// Leading-dot alias collides with nothing; preserved verbatim.
			name: "leading_dot_alias_preserved",
			in:   []string{".lead"},
			want: []string{".lead"},
		},
		{
			// User-supplied dotted alias collides with nothing; preserved.
			name: "user_dotted_alias_preserved",
			in:   []string{"a.b"},
			want: []string{"a.b"},
		},
		{
			// Duplicate-column join: ClickHouse qualifies the colliding
			// columns (film_actor.actor_id, film_actor.last_update). The
			// qualifier must be stripped so downstream dedup can rename them
			// to actor_id_1 / last_update_1.
			name: "duplicate_join_qualifier_stripped",
			in: []string{
				"actor_id", "first_name", "last_name", "last_update",
				"film_actor.actor_id", "film_id", "film_actor.last_update",
			},
			want: []string{
				"actor_id", "first_name", "last_name", "last_update",
				"actor_id", "film_id", "last_update",
			},
		},
		{
			// Parenthesized alias without a dot is untouched.
			name: "parens_no_dot_preserved",
			in:   []string{"x(y)"},
			want: []string{"x(y)"},
		},
		{
			// Collision detection is case-insensitive, matching the
			// downstream dedup mechanism (MungeResultColNames uses EqualFold).
			name: "collision_case_insensitive",
			in:   []string{"Actor_ID", "film_actor.actor_id"},
			want: []string{"Actor_ID", "actor_id"},
		},
		{
			// When two qualified columns collide on their trailing segment,
			// both are reduced to the bare name; the distinguishing qualifiers
			// are intentionally dropped to match the other drivers (the bare
			// duplicates are then deduped downstream to "amount", "amount_1").
			name: "both_qualified_collide",
			in:   []string{"sales.amount", "returns.amount"},
			want: []string{"amount", "amount"},
		},
		{
			// A user alias whose trailing segment collides with a real column
			// is treated as a qualifier and stripped. This degrades the alias,
			// but the case is pathological (deliberately aliasing "x.actor_id"
			// alongside a real "actor_id") and acceptable.
			name: "alias_collides_with_bare",
			in:   []string{"x.actor_id", "actor_id"},
			want: []string{"actor_id", "actor_id"},
		},
		{
			// Degenerate trailing-dot names (which ClickHouse never emits)
			// reduce to an empty trailing segment that collides; current
			// behavior strips both to "". Documents the edge, not a guarantee.
			name: "trailing_dot_degenerate",
			in:   []string{"actor.", "film."},
			want: []string{"", ""},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := clickhouse.ResolveQualifiedColNames(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestClickHouse_ViewDefinition verifies that view definitions are populated via
// both the per-table and source-wide metadata paths on ClickHouse.
func TestClickHouse_ViewDefinition(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("vdef_base")
	view := stringz.UniqTableName("vdef_view")

	th.ExecSQL(src, `CREATE TABLE `+tbl+` (id Int64, label String) ENGINE = MergeTree() ORDER BY id`)
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tbl) })

	th.ExecSQL(src, `CREATE VIEW `+view+` AS SELECT id, label FROM `+tbl+` WHERE id > 0`)
	// Use DROP VIEW (not th.DropTable, which issues DROP TABLE and does NOT drop
	// a ClickHouse view). Registered after the base-table cleanup so LIFO ordering
	// drops the view first, avoiding a dangling view on the base table.
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, "DROP VIEW IF EXISTS "+view)
	})

	// Per-table path.
	md, err := th.Open(src).TableMetadata(th.Context, view)
	require.NoError(t, err)
	require.NotEmpty(t, md.ViewDefinition, "ViewDefinition must be set for a view")
	require.Contains(t, md.ViewDefinition, "SELECT")

	// Source-wide path.
	srcMd, err := th.Open(src).SourceMetadata(th.Context, false)
	require.NoError(t, err)
	var srcView *metadata.Table
	for _, t2 := range srcMd.Tables {
		if t2.Name == view {
			srcView = t2
			break
		}
	}
	require.NotNil(t, srcView)
	require.NotEmpty(t, srcView.ViewDefinition, "ViewDefinition must be set in source-wide metadata")
	require.Contains(t, srcView.ViewDefinition, "SELECT")
}

// TestClickHouse_CheckConstraints verifies that named CHECK constraints are
// returned by the per-table and source-wide metadata paths on ClickHouse.
func TestClickHouse_CheckConstraints(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("chk_constr")
	_, err := db.ExecContext(th.Context, `CREATE TABLE `+tbl+` (
		id    Int64,
		price Decimal(10,2),
		CONSTRAINT chk_price_pos CHECK (price > 0)
	) ENGINE = MergeTree() ORDER BY id`)
	require.NoError(t, err)
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tbl) })

	// Per-table path.
	md, err := th.Open(src).TableMetadata(th.Context, tbl)
	require.NoError(t, err)
	require.NotEmpty(t, md.CheckConstraints, "expected at least one CHECK constraint")

	var found *metadata.CheckConstraint
	for _, cc := range md.CheckConstraints {
		if cc.Name == "chk_price_pos" {
			found = cc
			break
		}
	}
	require.NotNil(t, found, "chk_price_pos should be present in per-table metadata")
	require.Equal(t, tbl, found.Table)
	require.NotEmpty(t, found.Clause)
	require.Contains(t, found.Clause, "price")

	// Source-wide path.
	srcMd, err := th.Open(src).SourceMetadata(th.Context, false)
	require.NoError(t, err)
	var srcTbl *metadata.Table
	for _, t2 := range srcMd.Tables {
		if t2.Name == tbl {
			srcTbl = t2
			break
		}
	}
	require.NotNil(t, srcTbl)
	var found2 *metadata.CheckConstraint
	for _, cc := range srcTbl.CheckConstraints {
		if cc.Name == "chk_price_pos" {
			found2 = cc
			break
		}
	}
	require.NotNil(t, found2, "chk_price_pos should appear in source-wide metadata")
}

// TestClickHouse_Layout verifies that a table's sort order and partitioning
// are reported in its layout, by the per-table and source-wide metadata
// paths.
func TestClickHouse_Layout(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)

	tblKeys := stringz.UniqTableName("layout_keys")
	tblNoKey := stringz.UniqTableName("layout_nokey")
	tblMem := stringz.UniqTableName("layout_mem")
	tblNested := stringz.UniqTableName("layout_nested")
	tblTuple := stringz.UniqTableName("layout_tuple")
	tblVersioned := stringz.UniqTableName("layout_versioned")
	tblKeyword := stringz.UniqTableName("layout_keyword")
	tblDescExpr := stringz.UniqTableName("layout_desc_expr")
	tblDescExprDesc := stringz.UniqTableName("layout_desc_expr_desc")
	tblDirCols := stringz.UniqTableName("layout_dir_cols")
	tblVersionedDesc := stringz.UniqTableName("layout_versioned_desc")
	tblParens := stringz.UniqTableName("layout_parens")
	tblEmptyParens := stringz.UniqTableName("layout_empty_parens")

	// A descending key position needs allow_experimental_reverse_key, which
	// every ClickHouse version that sq tests against supports.
	th.ExecSQL(src, "CREATE TABLE "+tblKeys+" (ts DateTime, user_id UInt64, `my col` String, v Int32)"+
		" ENGINE = MergeTree PARTITION BY toYYYYMM(ts)"+
		" ORDER BY (user_id, toDate(ts) DESC, `my col`)"+
		" SETTINGS allow_experimental_reverse_key = 1")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblKeys) })

	th.ExecSQL(src, "CREATE TABLE "+tblNoKey+" (d Date, s String)"+
		" ENGINE = MergeTree PARTITION BY (toYear(d), s) ORDER BY tuple()")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblNoKey) })

	th.ExecSQL(src, "CREATE TABLE "+tblMem+" (a Int32) ENGINE = Memory")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblMem) })

	// A Nested column's field is a column of its own, data.a.
	th.ExecSQL(src, "CREATE TABLE "+tblNested+" (data Nested(a UInt32, b UInt32))"+
		" ENGINE = MergeTree PARTITION BY data.a ORDER BY data.a")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblNested) })

	// A tuple-valued sorting key is a single key position.
	th.ExecSQL(src, "CREATE TABLE "+tblTuple+" (a UInt32, b UInt32, c UInt32)"+
		" ENGINE = MergeTree ORDER BY ((a, b) DESC, c)"+
		" SETTINGS allow_experimental_reverse_key = 1")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblTuple) })

	// VersionedCollapsingMergeTree appends its version column to the sorting
	// key, but not to the ORDER BY clause.
	th.ExecSQL(src, "CREATE TABLE "+tblVersioned+" (a UInt32, b UInt32, sign Int8, ver UInt32)"+
		" ENGINE = VersionedCollapsingMergeTree(sign, ver) ORDER BY (a, b DESC)"+
		" SETTINGS allow_experimental_reverse_key = 1")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblVersioned) })

	// A column named like a keyword, TTL, in a key that ClickHouse writes
	// unwrapped, followed by a real TTL clause.
	th.ExecSQL(src, "CREATE TABLE "+tblKeyword+" (a UInt32, TTL UInt32)"+
		" ENGINE = MergeTree ORDER BY a + TTL DESC TTL toDateTime(a) + toIntervalDay(1)"+
		" SETTINGS allow_experimental_reverse_key = 1")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblKeyword) })

	// Columns named DESC and ASC, which ClickHouse writes unquoted, so that
	// a direction keyword and a column name can look alike.
	th.ExecSQL(src, "CREATE TABLE "+tblDescExpr+" (a UInt32, `DESC` UInt32)"+
		" ENGINE = MergeTree ORDER BY a + `DESC`")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblDescExpr) })

	th.ExecSQL(src, "CREATE TABLE "+tblDescExprDesc+" (a UInt32, `DESC` UInt32)"+
		" ENGINE = MergeTree ORDER BY (a + `DESC`) DESC"+
		" SETTINGS allow_experimental_reverse_key = 1")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblDescExprDesc) })

	th.ExecSQL(src, "CREATE TABLE "+tblDirCols+" (`ASC` UInt32, `DESC` UInt32, a UInt32, b UInt32)"+
		" ENGINE = MergeTree ORDER BY (`ASC` DESC, `DESC`, a - `DESC`, b + `ASC` DESC)"+
		" SETTINGS allow_experimental_reverse_key = 1")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblDirCols) })

	// A VersionedCollapsingMergeTree whose version column, appended to the
	// sorting key, is named DESC.
	th.ExecSQL(src, "CREATE TABLE "+tblVersionedDesc+" (a UInt32, sign Int8, `DESC` UInt32)"+
		" ENGINE = VersionedCollapsingMergeTree(sign, `DESC`) ORDER BY a DESC"+
		" SETTINGS allow_experimental_reverse_key = 1")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblVersionedDesc) })

	// ClickHouse 26.11 keeps redundant parentheses around a key: ((a, b)) is
	// two positions, and (tuple()) is none.
	th.ExecSQL(src, "CREATE TABLE "+tblParens+" (a UInt32, b UInt32)"+
		" ENGINE = MergeTree PARTITION BY ((a, b)) ORDER BY ((a, b))")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblParens) })

	th.ExecSQL(src, "CREATE TABLE "+tblEmptyParens+" (sign Int8, `DESC` UInt32)"+
		" ENGINE = VersionedCollapsingMergeTree(sign, `DESC`) PARTITION BY ((tuple())) ORDER BY ((tuple()))")
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblEmptyParens) })

	want := map[string]*metadata.Layout{
		tblKeys: {
			SortOrder: []*metadata.SortKeyPart{
				{Column: "user_id", Direction: metadata.SortAsc},
				{Expr: "toDate(ts)", Direction: metadata.SortDesc},
				{Column: "my col", Direction: metadata.SortAsc},
			},
			Partitioning: &metadata.Partitioning{
				Method: metadata.PartitionValue,
				Keys:   []*metadata.KeyPart{{Expr: "toYYYYMM(ts)"}},
			},
		},
		tblNoKey: {
			Partitioning: &metadata.Partitioning{
				Method: metadata.PartitionValue,
				Keys:   []*metadata.KeyPart{{Expr: "toYear(d)"}, {Column: "s"}},
			},
		},
		tblMem: nil,
		tblNested: {
			SortOrder: []*metadata.SortKeyPart{{Column: "data.a", Direction: metadata.SortAsc}},
			Partitioning: &metadata.Partitioning{
				Method: metadata.PartitionValue,
				Keys:   []*metadata.KeyPart{{Column: "data.a"}},
			},
		},
		tblTuple: {
			SortOrder: []*metadata.SortKeyPart{
				{Expr: "(a, b)", Direction: metadata.SortDesc},
				{Column: "c", Direction: metadata.SortAsc},
			},
		},
		tblKeyword: {
			SortOrder: []*metadata.SortKeyPart{{Expr: "a + TTL", Direction: metadata.SortDesc}},
		},
		tblDescExpr: {
			SortOrder: []*metadata.SortKeyPart{{Expr: "a + DESC", Direction: metadata.SortAsc}},
		},
		tblDescExprDesc: {
			SortOrder: []*metadata.SortKeyPart{{Expr: "a + DESC", Direction: metadata.SortDesc}},
		},
		tblDirCols: {
			SortOrder: []*metadata.SortKeyPart{
				{Column: "ASC", Direction: metadata.SortDesc},
				{Column: "DESC", Direction: metadata.SortAsc},
				{Expr: "a - DESC", Direction: metadata.SortAsc},
				{Expr: "b + ASC", Direction: metadata.SortDesc},
			},
		},
		tblVersionedDesc: {
			SortOrder: []*metadata.SortKeyPart{
				{Column: "a", Direction: metadata.SortDesc},
				{Column: "DESC", Direction: metadata.SortAsc},
			},
		},
		tblParens: {
			SortOrder: []*metadata.SortKeyPart{
				{Column: "a", Direction: metadata.SortAsc},
				{Column: "b", Direction: metadata.SortAsc},
			},
			Partitioning: &metadata.Partitioning{
				Method: metadata.PartitionValue,
				Keys:   []*metadata.KeyPart{{Column: "a"}, {Column: "b"}},
			},
		},
		tblEmptyParens: {
			SortOrder: []*metadata.SortKeyPart{{Column: "DESC", Direction: metadata.SortAsc}},
		},
		tblVersioned: {
			SortOrder: []*metadata.SortKeyPart{
				{Column: "a", Direction: metadata.SortAsc},
				{Column: "b", Direction: metadata.SortDesc},
				{Column: "ver", Direction: metadata.SortAsc},
			},
		},
	}

	grip := th.Open(src)
	srcMd, err := grip.SourceMetadata(th.Context, false)
	require.NoError(t, err)

	for tbl, wantLayout := range want {
		// Per-table path.
		md, err := grip.TableMetadata(th.Context, tbl)
		require.NoError(t, err)
		require.Equal(t, wantLayout, md.Layout, tbl)

		// Source-wide path.
		srcTbl := srcMd.Table(tbl)
		require.NotNil(t, srcTbl, tbl)
		require.Equal(t, wantLayout, srcTbl.Layout, tbl)
	}

	// A sakila table, created with ORDER BY its id column.
	md, err := grip.TableMetadata(th.Context, sakila.TblActor)
	require.NoError(t, err)
	require.Equal(t, &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
		{Column: "actor_id", Direction: metadata.SortAsc},
	}}, md.Layout)
}

// columnsHookDB wraps a sqlz.DB. It passes the args of each query of
// system.columns to hook, and runs the query with the args that hook returns.
type columnsHookDB struct {
	sqlz.DB
	hook func(ctx context.Context, args []any) []any
}

// QueryContext implements sqlz.DB.
func (d columnsHookDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "FROM system.columns") {
		args = d.hook(ctx, args)
	}
	return d.DB.QueryContext(ctx, query, args...)
}

// TestMetadata_TableVanished tests the metadata of a table that's dropped
// during a metadata scan, after the scan found the table in system.tables,
// but before it read the table's columns from system.columns. The source's
// tables omit it, and a lookup of the table itself reports that it doesn't
// exist. Neither returns the table with no columns.
//
// A table that still exists, but whose columns system.columns doesn't show,
// is kept, with no columns: that's what a user sees who can see the table
// but none of its columns.
func TestMetadata_TableVanished(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH)
	db := th.OpenDB(src)
	const dbName = "sakila"

	// newTable creates a table, and returns its name.
	newTable := func(t *testing.T) string {
		t.Helper()
		tblName := stringz.UniqTableName("test_vanished")
		th.ExecSQL(src, "CREATE TABLE "+tblName+" (id Int64) ENGINE = MergeTree ORDER BY id")
		t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tblName) })
		return tblName
	}

	// dropper returns a DB that drops table tblName just before the first
	// query for the table's columns, and reports whether it has.
	dropper := func(t *testing.T, tblName string) (hookDB sqlz.DB, dropped func() bool) {
		t.Helper()
		var done bool
		return columnsHookDB{DB: db, hook: func(ctx context.Context, args []any) []any {
			if !done && slices.Contains(args, any(tblName)) {
				done = true
				_, err := db.ExecContext(ctx, "DROP TABLE "+tblName)
				require.NoError(t, err)
			}
			return args
		}}, func() bool { return done }
	}

	// hider returns a DB whose queries for the columns of table tblName
	// find none, and reports whether there was such a query.
	hider := func(tblName string) (hookDB sqlz.DB, hidden func() bool) {
		var done bool
		return columnsHookDB{DB: db, hook: func(_ context.Context, args []any) []any {
			if i := slices.Index(args, any(tblName)); i >= 0 {
				done = true
				args = slices.Clone(args)
				args[i] = tblName + "_no_such_table"
			}
			return args
		}}, func() bool { return done }
	}

	tableNames := func(tbls []*metadata.Table) []string {
		names := make([]string, len(tbls))
		for i, tbl := range tbls {
			names[i] = tbl.Name
		}
		return names
	}

	t.Run("source/dropped", func(t *testing.T) {
		tblName := newTable(t)
		hookDB, dropped := dropper(t, tblName)

		tbls, err := clickhouse.GetTablesMetadata(th.Context, hookDB, dbName)
		require.NoError(t, err)
		require.True(t, dropped(), "the scan should have listed the table, and asked for its columns")
		require.NotContains(t, tableNames(tbls), tblName)
		require.Contains(t, tableNames(tbls), sakila.TblActor)
	})

	t.Run("table/dropped", func(t *testing.T) {
		tblName := newTable(t)
		hookDB, dropped := dropper(t, tblName)

		md, err := clickhouse.GetTableMetadata(th.Context, hookDB, dbName, tblName)
		require.Error(t, err)
		require.True(t, dropped(), "the lookup should have found the table, and asked for its columns")
		require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
		require.Nil(t, md)
	})

	t.Run("source/columns_hidden", func(t *testing.T) {
		tblName := newTable(t)
		hookDB, hidden := hider(tblName)

		tbls, err := clickhouse.GetTablesMetadata(th.Context, hookDB, dbName)
		require.NoError(t, err)
		require.True(t, hidden())
		i := slices.Index(tableNames(tbls), tblName)
		require.GreaterOrEqual(t, i, 0, "a table that still exists should be kept")
		require.Empty(t, tbls[i].Columns)
	})

	t.Run("table/columns_hidden", func(t *testing.T) {
		tblName := newTable(t)
		hookDB, hidden := hider(tblName)

		md, err := clickhouse.GetTableMetadata(th.Context, hookDB, dbName, tblName)
		require.NoError(t, err)
		require.True(t, hidden())
		require.Equal(t, tblName, md.Name)
		require.Empty(t, md.Columns)
	})
}
