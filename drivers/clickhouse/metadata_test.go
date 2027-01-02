package clickhouse_test

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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

func TestClickHouse_DBProperties(t *testing.T) {
	t.Parallel()
	th, _, drvr, _, db := testh.NewWith(t, sakila.CH)
	props, err := drvr.DBProperties(th.Context, db)
	require.NoError(t, err)
	require.Greater(t, len(props), 1000)
	require.IsType(t, "", props["max_threads"])
	require.IsType(t, false, props["join_use_nulls"])
	require.NotContains(t, props, "version")

	var database string
	err = db.QueryRowContext(th.Context,
		"SELECT value FROM system.settings WHERE name = 'database' AND NOT is_obsolete").Scan(&database)
	if err == nil {
		require.Equal(t, database, props["database"])
	} else {
		require.ErrorIs(t, err, sql.ErrNoRows)
		require.NotContains(t, props, "database")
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
		{"uint64", kind.Text},
		{"DateTimeOther(3)", kind.Text},
		{"DecimalOther(10, 2)", kind.Text},
	}

	for _, tc := range testCases {
		t.Run(tc.chType, func(t *testing.T) {
			gotKind := clickhouse.KindFromClickHouseType(tc.chType)
			require.Equal(t, tc.wantKind, gotKind, "Type %s", tc.chType)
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

// TestMetadata_SourceMetadata_SchemaOverride verifies that the source's schema
// override, which names a database, selects the database that is described, and
// not the connection's current database.
func TestMetadata_SourceMetadata_SchemaOverride(t *testing.T) {
	const dbName = "information_schema"
	th := testh.New(t)
	src := th.Source(sakila.CH).Clone()
	src.Handle += "_override"
	src.Schema = dbName
	th.Add(src)

	grip := th.Open(src)
	for _, noSchema := range []bool{true, false} {
		md, err := grip.SourceMetadata(th.Context, noSchema, driver.WithRowCounts)
		require.NoError(t, err)
		require.Equal(t, dbName, md.Schema)
		require.Equal(t, dbName, md.Catalog)
		require.Equal(t, dbName, md.Name)
		require.Equal(t, dbName, md.FQName)
		if noSchema {
			require.Empty(t, md.Tables)
			continue
		}

		require.Contains(t, md.TableNames(), "schemata")
		require.NotContains(t, md.TableNames(), sakila.TblActor)
		for _, tbl := range md.Tables {
			require.Equal(t, dbName+"."+tbl.Name, tbl.FQName)
			if tbl.Name == "schemata" {
				require.NotEmpty(t, tbl.ViewDefinition)
			}
		}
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
	require.NotEmpty(t, md.Location.Reveal())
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
	md, err := th.Open(src).TableMetadata(th.Context, view, driver.WithRowCounts)
	require.NoError(t, err)
	require.NotEmpty(t, md.ViewDefinition, "ViewDefinition must be set for a view")
	require.Contains(t, md.ViewDefinition, "SELECT")

	// Source-wide path.
	srcMd, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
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
	md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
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
	srcMd, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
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

// TestClickHouse_RowCount verifies that a table's row count is nil, unknown, if
// system.tables has no count for it, and that a table that's really empty has a
// count of zero. Both the per-table and source-wide metadata paths are checked.
func TestClickHouse_RowCount(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)

	// The unique part must come last in each name: see
	// stringz.HasUniqTableNameSuffix.
	base := stringz.UniqTableName("row_count_base")
	target := stringz.UniqTableName("row_count_target")
	empty := stringz.UniqTableName("row_count_empty")
	tinyLog := stringz.UniqTableName("row_count_tinylog")
	view := stringz.UniqTableName("row_count_view")
	mvTo := stringz.UniqTableName("row_count_mv_to")

	const mergeTree = " (v Int32) ENGINE = MergeTree ORDER BY v"
	// Each table is created after the tables that it reads.
	tables := []struct {
		name string // subtest name
		tbl  string
		kind string // TABLE or VIEW, for DROP
		ddl  string
		want *int64 // Nil if unknown.
	}{
		{name: "base", tbl: base, kind: "TABLE", ddl: "CREATE TABLE " + base + mergeTree, want: new(int64(2))},
		{name: "target", tbl: target, kind: "TABLE", ddl: "CREATE TABLE " + target + mergeTree, want: new(int64(2))},
		{name: "empty", tbl: empty, kind: "TABLE", ddl: "CREATE TABLE " + empty + mergeTree, want: new(int64(0))},
		{
			// ClickHouse doesn't track the row count of a TinyLog table.
			name: "tinylog", tbl: tinyLog, kind: "TABLE", want: nil,
			ddl: "CREATE TABLE " + tinyLog + " (v Int32) ENGINE = TinyLog",
		},
		{name: "view", tbl: view, kind: "VIEW", ddl: "CREATE VIEW " + view + " AS SELECT v FROM " + base, want: nil},
		{
			// This view's rows are in the target table. A materialized view that
			// stores its own rows isn't tested here. It makes ClickHouse create a
			// table named ".inner_id.<uuid>", which sorts before the Sakila tables,
			// and could fail tests that run at the same time in other packages.
			name: "mv_to", tbl: mvTo, kind: "VIEW", want: nil,
			ddl: "CREATE MATERIALIZED VIEW " + mvTo + " TO " + target + " AS SELECT v FROM " + base,
		},
	}

	for _, tc := range tables {
		th.ExecSQL(src, tc.ddl)
		t.Cleanup(func() { th.ExecSQL(src, "DROP "+tc.kind+" IF EXISTS "+tc.tbl) })
	}
	th.ExecSQL(src, "INSERT INTO "+base+" VALUES (1), (2)")
	th.ExecSQL(src, "INSERT INTO "+tinyLog+" VALUES (1), (2)")

	srcMeta, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)

	for _, tc := range tables {
		t.Run(tc.name, func(t *testing.T) {
			tblMeta, err := th.Open(src).TableMetadata(th.Context, tc.tbl, driver.WithRowCounts)
			require.NoError(t, err)
			require.Equal(t, tc.want, tblMeta.RowCount)

			got := srcMeta.Table(tc.tbl)
			require.NotNil(t, got)
			require.Equal(t, tc.want, got.RowCount)
		})
	}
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
	srcMd, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)

	for tbl, wantLayout := range want {
		// Per-table path.
		md, err := grip.TableMetadata(th.Context, tbl, driver.WithRowCounts)
		require.NoError(t, err)
		require.Equal(t, wantLayout, md.Layout, tbl)

		// Source-wide path.
		srcTbl := srcMd.Table(tbl)
		require.NotNil(t, srcTbl, tbl)
		require.Equal(t, wantLayout, srcTbl.Layout, tbl)
	}

	// A sakila table, created with ORDER BY its id column.
	md, err := grip.TableMetadata(th.Context, sakila.TblActor, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
		{Column: "actor_id", Direction: metadata.SortAsc},
	}}, md.Layout)
}

// hookDB wraps a sqlz.DB. It passes each query, with its args, to hook, and
// runs the query and args that hook returns in its place.
type hookDB struct {
	sqlz.DB
	hook func(query string, args []any) (string, []any)
}

// QueryContext implements sqlz.DB.
func (d hookDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	query, args = d.hook(query, args)
	return d.DB.QueryContext(ctx, query, args...)
}

// QueryRowContext implements sqlz.DB.
func (d hookDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	query, args = d.hook(query, args)
	return d.DB.QueryRowContext(ctx, query, args...)
}

// TestMetadata_TableVanished tests the metadata of a table that's dropped
// during a metadata scan, after the scan found the table in system.tables,
// but before it read the table's columns from system.columns. The scan finds
// no columns, and reads the table again, once.
//
//   - dropped: the table is gone. The source's tables omit it, and a lookup
//     of the table itself reports that it doesn't exist. Neither returns the
//     table with no columns.
//   - recreated: the table is back, under the same name, with another engine
//     and other columns. It's returned as it now is.
//   - columns_hidden: the table still exists, but system.columns doesn't show
//     its columns, as for a user who can see the table but none of its
//     columns. It's kept, with no columns.
//   - second_lookup_fails, second_column_read_fails: an error from either
//     query of the second read is returned. It isn't taken to mean that the
//     table is gone, and the first read's table isn't returned in its place.
//
// Each case runs for the source's tables, and for a lookup of the table
// itself. All of them run on a source with the default settings, and on one
// with empty_result_for_aggregation_by_empty_set, under which an aggregate
// over no rows, such as a count of the rows of system.tables that match a
// dropped table, returns no row.
//
// The tables are in a database other than the source's own, so that the
// reads of a table's row and of its columns have to use the database they're
// given.
func TestMetadata_TableVanished(t *testing.T) {
	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
	ctx := th.Context

	dbName := "test_vanished_" + stringz.Uniq8()
	require.NoError(t, drvr.CreateSchema(ctx, db, dbName))
	t.Cleanup(func() { assert.NoError(t, drvr.DropSchema(ctx, db, dbName)) })

	exec := func(t *testing.T, stmt string) {
		t.Helper()
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	// newTable creates a table in dbName, and returns its name.
	newTable := func(t *testing.T) string {
		t.Helper()
		tblName := stringz.UniqTableName("test_vanished")
		exec(t, "CREATE TABLE "+dbName+"."+tblName+" (id Int64) ENGINE = MergeTree ORDER BY id")
		return tblName
	}

	// other is a table that nothing happens to: every scan of the source's
	// tables returns it.
	other := newTable(t)

	// readsRow reports whether query, with args, reads the row of
	// system.tables for table tblName, as a scan does. Other queries read
	// system.tables by table name too, such as the one for a table's CHECK
	// constraints, and don't count.
	readsRow := func(query string, args []any, tblName string) bool {
		return strings.Contains(query, "SELECT "+clickhouse.TableRowCols+" FROM system.tables") &&
			slices.Contains(args, any(tblName))
	}

	// readsCols reports whether query, with args, reads the columns of table
	// tblName.
	readsCols := func(query string, args []any, tblName string) bool {
		return strings.Contains(query, "FROM system.columns") && slices.Contains(args, any(tblName))
	}

	// scan is what a case's hook saw of a scan.
	type scan struct {
		// colReads is the number of reads of the table's columns, and
		// lookups the number of reads of its row of system.tables.
		colReads, lookups int

		// otherColReads and otherLookups are the same counts for the table
		// other.
		otherColReads, otherLookups int
	}

	// hooked returns a DB for a scan that involves table tblName, and what
	// it saw of the scan. It calls onColRead before each read of the table's
	// columns, and onLookup before each read of its row of system.tables,
	// each with the number of such reads so far. Either can be nil. Each
	// returns the query and args to run.
	type onQuery func(n int, query string, args []any) (string, []any)
	hooked := func(scanDB sqlz.DB, tblName string, onColRead, onLookup onQuery) (sqlz.DB, *scan) {
		seen := &scan{}
		return hookDB{DB: scanDB, hook: func(query string, args []any) (string, []any) {
			switch {
			case readsCols(query, args, tblName):
				seen.colReads++
				if onColRead != nil {
					return onColRead(seen.colReads-1, query, args)
				}
			case readsRow(query, args, tblName):
				seen.lookups++
				if onLookup != nil {
					return onLookup(seen.lookups-1, query, args)
				}
			case readsCols(query, args, other):
				seen.otherColReads++
			case readsRow(query, args, other):
				seen.otherLookups++
			}
			return query, args
		}}, seen
	}

	// dropOnColRead drops table tblName just before the first read of its
	// columns.
	dropOnColRead := func(t *testing.T, tblName string) onQuery {
		t.Helper()
		return func(n int, query string, args []any) (string, []any) {
			if n == 0 {
				exec(t, "DROP TABLE "+dbName+"."+tblName)
			}
			return query, args
		}
	}

	// hideColumns makes each read of the columns of table tblName find none.
	hideColumns := func(tblName string) onQuery {
		return func(_ int, query string, args []any) (string, []any) {
			args = slices.Clone(args)
			args[slices.Index(args, any(tblName))] = tblName + "_no_such_table"
			return query, args
		}
	}

	tableNames := func(tbls []*metadata.Table) []string {
		names := make([]string, len(tbls))
		for i, tbl := range tbls {
			names[i] = tbl.Name
		}
		return names
	}

	colNames := func(tbl *metadata.Table) []string {
		names := make([]string, len(tbl.Columns))
		for i, col := range tbl.Columns {
			names[i] = col.Name
		}
		return names
	}

	testCases := []struct {
		name string

		// dsnParams is added to the source's location.
		dsnParams string
	}{
		{name: "default"},
		{name: "empty_aggregation", dsnParams: "empty_result_for_aggregation_by_empty_set=1"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// scanDB is the DB that the scans run on.
			var scanDB sqlz.DB = db
			if tc.dsnParams != "" {
				scanSrc := src.Clone()
				scanSrc.Handle += "_" + tc.name
				sep := "?"
				if strings.Contains(scanSrc.Location.Reveal(), "?") {
					sep = "&"
				}
				scanSrc.Location = scanSrc.Location.WithText(scanSrc.Location.Reveal() + sep + tc.dsnParams)
				scanDB = th.OpenDB(scanSrc)
			}

			// Under the setting, a count of no rows returns no row.
			var n int
			err := scanDB.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM system.tables WHERE database = 'sq_no_such_database'").Scan(&n)
			if tc.dsnParams == "" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, sql.ErrNoRows, "the setting should be in effect")
			}

			t.Run("source/dropped", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, dropOnColRead(t, tblName), nil)

				tbls, err := clickhouse.GetTablesMetadata(ctx, hookedDB, dbName)
				require.NoError(t, err)
				require.Equal(t, &scan{colReads: 1, lookups: 1, otherColReads: 1}, seen,
					"the scan should have listed the table, read its columns, and looked it up again;"+
						" a table that has columns isn't read again")
				require.NotContains(t, tableNames(tbls), tblName)

				i := slices.Index(tableNames(tbls), other)
				require.GreaterOrEqual(t, i, 0)
				require.Equal(t, []string{"id"}, colNames(tbls[i]))
			})

			t.Run("table/dropped", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, dropOnColRead(t, tblName), nil)

				md, err := clickhouse.GetTableMetadata(ctx, hookedDB, dbName, tblName)
				require.Error(t, err)
				require.Equal(t, &scan{colReads: 1, lookups: 2}, seen,
					"the lookup should have found the table, read its columns, and looked it up again")
				require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
				require.Nil(t, md)
			})

			// recreate re-creates table tblName, which dropOnColRead dropped,
			// just before the next read of its row of system.tables. For a
			// lookup of the table itself, that's the second such read.
			recreate := func(t *testing.T, tblName string, lookup int) onQuery {
				t.Helper()
				return func(n int, query string, args []any) (string, []any) {
					if n == lookup {
						exec(t, "CREATE TABLE "+dbName+"."+tblName+" (a String, b String) ENGINE = Memory")
					}
					return query, args
				}
			}

			t.Run("source/recreated", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, dropOnColRead(t, tblName), recreate(t, tblName, 0))

				tbls, err := clickhouse.GetTablesMetadata(ctx, hookedDB, dbName)
				require.NoError(t, err)
				require.Equal(t, &scan{colReads: 2, lookups: 1, otherColReads: 1}, seen)
				i := slices.Index(tableNames(tbls), tblName)
				require.GreaterOrEqual(t, i, 0, "a table that exists again should be kept")
				require.Equal(t, "Memory", tbls[i].DBTableType)
				require.Equal(t, []string{"a", "b"}, colNames(tbls[i]))
				require.Nil(t, tbls[i].Layout, "a Memory table has no layout: not the first read's")
			})

			t.Run("table/recreated", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, dropOnColRead(t, tblName), recreate(t, tblName, 1))

				md, err := clickhouse.GetTableMetadata(ctx, hookedDB, dbName, tblName)
				require.NoError(t, err)
				require.Equal(t, &scan{colReads: 2, lookups: 2}, seen)
				require.Equal(t, tblName, md.Name)
				require.Equal(t, "Memory", md.DBTableType)
				require.Equal(t, []string{"a", "b"}, colNames(md))
				require.Nil(t, md.Layout, "a Memory table has no layout: not the first read's")
			})

			t.Run("source/columns_hidden", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, hideColumns(tblName), nil)

				tbls, err := clickhouse.GetTablesMetadata(ctx, hookedDB, dbName)
				require.NoError(t, err)
				require.Equal(t, &scan{colReads: 2, lookups: 1, otherColReads: 1}, seen,
					"the table should be read again, once")
				i := slices.Index(tableNames(tbls), tblName)
				require.GreaterOrEqual(t, i, 0, "a table that still exists should be kept")
				require.Equal(t, "MergeTree", tbls[i].DBTableType)
				require.Empty(t, tbls[i].Columns)
			})

			t.Run("table/columns_hidden", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, hideColumns(tblName), nil)

				md, err := clickhouse.GetTableMetadata(ctx, hookedDB, dbName, tblName)
				require.NoError(t, err)
				require.Equal(t, &scan{colReads: 2, lookups: 2}, seen, "the table should be read again, once")
				require.Equal(t, tblName, md.Name)
				require.Equal(t, "MergeTree", md.DBTableType)
				require.Empty(t, md.Columns)
			})

			// failLookup makes the given read of the table's row of
			// system.tables fail.
			const lookupErrMsg = "sq test: lookup failed"
			failLookup := func(lookup int) onQuery {
				return func(n int, query string, args []any) (string, []any) {
					if n == lookup {
						return "SELECT throwIf(1, '" + lookupErrMsg + "')", nil
					}
					return query, args
				}
			}

			// The scan of the source's tables stops at the table whose read
			// fails, before or after it reads the table other, so these
			// cases check only what the scan saw of its own table.
			t.Run("source/second_lookup_fails", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, hideColumns(tblName), failLookup(0))

				tbls, err := clickhouse.GetTablesMetadata(ctx, hookedDB, dbName)
				require.ErrorContains(t, err, lookupErrMsg)
				require.Equal(t, 1, seen.colReads)
				require.Equal(t, 1, seen.lookups, "the second read's lookup should be the one that failed")
				require.Nil(t, tbls)
			})

			t.Run("table/second_lookup_fails", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, hideColumns(tblName), failLookup(1))

				md, err := clickhouse.GetTableMetadata(ctx, hookedDB, dbName, tblName)
				require.ErrorContains(t, err, lookupErrMsg)
				require.Equal(t, &scan{colReads: 1, lookups: 2}, seen,
					"the second read's lookup should be the one that failed")
				require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
				require.Nil(t, md)
			})

			// failSecondColRead hides the columns of table tblName from the
			// first read of them, and makes the second read of them fail.
			const colErrMsg = "sq test: column read failed"
			failSecondColRead := func(tblName string) onQuery {
				hide := hideColumns(tblName)
				return func(n int, query string, args []any) (string, []any) {
					if n == 0 {
						return hide(n, query, args)
					}
					return "SELECT throwIf(1, '" + colErrMsg + "')", nil
				}
			}

			t.Run("source/second_column_read_fails", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, failSecondColRead(tblName), nil)

				tbls, err := clickhouse.GetTablesMetadata(ctx, hookedDB, dbName)
				require.ErrorContains(t, err, colErrMsg)
				require.Equal(t, 2, seen.colReads)
				require.Equal(t, 1, seen.lookups)
				require.Nil(t, tbls)
			})

			t.Run("table/second_column_read_fails", func(t *testing.T) {
				tblName := newTable(t)
				hookedDB, seen := hooked(scanDB, tblName, failSecondColRead(tblName), nil)

				md, err := clickhouse.GetTableMetadata(ctx, hookedDB, dbName, tblName)
				require.ErrorContains(t, err, colErrMsg)
				require.Equal(t, &scan{colReads: 2, lookups: 2}, seen)
				require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
				require.Nil(t, md)
			})
		})
	}
}
