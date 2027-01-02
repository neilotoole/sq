package duckdb_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestTableMetadata_SchemaOverride verifies that TableMetadata searches the
// source's schema override, as a query against the source does, with or
// without a catalog override. DuckDB ignores case in a schema name, so
// "REPORTING" names the schema reporting too. The default schema has a table
// of the same name, which the lookup mustn't describe instead.
func TestTableMetadata_SchemaOverride(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "override.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(),
		`CREATE SCHEMA reporting; CREATE TABLE reporting.orders (id INTEGER);
CREATE TABLE main.orders (a INTEGER, b INTEGER);
CREATE TABLE main.other (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, tc := range []struct{ catalog, schema string }{
		{"", "reporting"},
		{"", "REPORTING"},
		{"override", "reporting"},
	} {
		src := &source.Source{
			Handle:   "@override_" + strconv.Itoa(i),
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
			Catalog:  tc.catalog,
			Schema:   tc.schema,
		}
		th.Add(src)

		grip := openReadOnly(t, th, src)
		md, err := grip.TableMetadata(th.Context, "orders", driver.WithRowCounts)
		require.NoError(t, err, "override %+v", tc)
		require.Equal(t, "reporting.orders", md.FQName, "override %+v", tc)
		require.Len(t, md.Columns, 1, "override %+v", tc)

		// A table that's only in the default schema isn't in the override.
		_, err = grip.TableMetadata(th.Context, "other", driver.WithRowCounts)
		require.True(t, errz.Has[*driver.NotExistError](err), "override %+v: %v", tc, err)
	}
}

// TestTableMetadata_BrokenView verifies that TableMetadata doesn't return a
// driver.NotExistError for a view whose table was dropped. Reading the view
// fails because its table doesn't exist, but the view does, so sq diff
// mustn't treat it as absent. One view is in the default schema, and the
// other only in a schema override.
func TestTableMetadata_BrokenView(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "broken_view.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(), `CREATE SCHEMA reporting;
CREATE TABLE main.base (id INTEGER);
CREATE VIEW main.v AS SELECT * FROM main.base;
DROP TABLE main.base;
CREATE TABLE reporting.base (id INTEGER);
CREATE VIEW reporting.w AS SELECT * FROM reporting.base;
DROP TABLE reporting.base`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, tc := range []struct{ catalog, override, view string }{
		{"", "", "v"},
		{"", "reporting", "w"},
		{"broken_view", "reporting", "w"},
	} {
		src := &source.Source{
			Handle:   "@broken_view_" + strconv.Itoa(i),
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
			Catalog:  tc.catalog,
			Schema:   tc.override,
		}
		th.Add(src)

		_, err = openReadOnly(t, th, src).TableMetadata(th.Context, tc.view, driver.WithRowCounts)
		require.Error(t, err, "override %q", tc.override)
		require.False(t, errz.Has[*driver.NotExistError](err), "override %q: %v", tc.override, err)
		// The error is the dropped table's, and keeps DuckDB's error.
		require.True(t, errz.Has[*duckdbdriver.Error](err), "override %q: %v", tc.override, err)
	}
}

// TestSourceMetadata_BrokenView verifies that a view whose table was dropped is
// still listed, and that its row count is unknown rather than zero. The other
// tables are still counted, and an empty one has a count of zero.
func TestSourceMetadata_BrokenView(t *testing.T) {
	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle:   "@broken_view",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(tu.TempDir(t), "broken_view.duckdb")),
	})
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `CREATE TABLE base (id INTEGER);
CREATE VIEW broken AS SELECT * FROM base;
DROP TABLE base;
CREATE TABLE empty (id INTEGER);
CREATE TABLE orders (id INTEGER);
INSERT INTO orders VALUES (1), (2)`)
	require.NoError(t, err)

	md, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, []string{"broken", "empty", "orders"}, md.TableNames())
	require.Nil(t, md.Table("broken").RowCount)
	require.Equal(t, new(int64(0)), md.Table("empty").RowCount)
	require.Equal(t, new(int64(2)), md.Table("orders").RowCount)
}

// openReadOnly opens src read-only. The tests in this file open the same file
// from more than one source, which Windows allows only read-only.
func openReadOnly(t *testing.T, th *testh.Helper, src *source.Source) driver.Grip {
	t.Helper()
	grip, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
	require.NoError(t, err)
	return grip
}

// TestTableMetadata_SchemaOverrideIsDefault verifies that a schema override
// that names the schema the lookup searches anyway doesn't stop a missing
// table being reported as driver.NotExistError. DuckDB ignores case in a
// schema name, so "MAIN" names the schema main too.
func TestTableMetadata_SchemaOverrideIsDefault(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "override_default.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(), `CREATE TABLE t (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, override := range []string{"main", "MAIN"} {
		src := &source.Source{
			Handle:   "@override_default_" + strconv.Itoa(i),
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
			Schema:   override,
		}
		th.Add(src)

		_, err = openReadOnly(t, th, src).TableMetadata(th.Context, "does_not_exist", driver.WithRowCounts)
		require.True(t, errz.Has[*driver.NotExistError](err), "override %q: %v", override, err)
	}
}

// TestTableMetadata_OtherCatalog verifies that TableMetadata doesn't describe
// a table in the source's database when the source's catalog override names
// something else. A query against the source reads the table by that catalog,
// and doesn't find it, so TableMetadata doesn't either.
// The file is named in non-ASCII case to check that the catalog is matched to
// the database ignoring only ASCII case, as DuckDB does.
func TestTableMetadata_OtherCatalog(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "äcase.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(),
		`CREATE SCHEMA reporting; CREATE TABLE reporting.orders (id INTEGER);
CREATE TABLE main.orders (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, tc := range []struct{ catalog, schema string }{
		// No such catalog.
		{"bogus", ""},
		{"bogus", "reporting"},
		// DuckDB doesn't fold non-ASCII case, so this isn't the database.
		{"Äcase", ""},
		// It's a schema. DuckDB would find "reporting"."orders".
		{"reporting", ""},
	} {
		src := &source.Source{
			Handle:   "@other_catalog_" + strconv.Itoa(i),
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
			Catalog:  tc.catalog,
			Schema:   tc.schema,
		}
		th.Add(src)

		md, err := openReadOnly(t, th, src).TableMetadata(th.Context, "orders", driver.WithRowCounts)
		require.Error(t, err, "%+v", tc)
		require.Nil(t, md, "%+v", tc)
		require.True(t, errz.Has[*driver.NotExistError](err), "%+v: %v", tc, err)
	}
}

// TestTableMetadata_CatalogNamedLikeSchema verifies TableMetadata on a
// database that has a schema of the same name. DuckDB can't resolve
// "clash"."t", so sq must say if "clash" is the catalog or the schema override.
// See #2365.
func TestTableMetadata_CatalogNamedLikeSchema(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "clash.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(),
		`CREATE SCHEMA clash; CREATE TABLE clash.clash.orders (id INTEGER);
INSERT INTO clash.clash.orders VALUES (1), (2);
CREATE TABLE clash.main.t1 (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, tc := range []struct {
		catalog, schema, table string
		wantFQ                 string // Empty if the table isn't found.
		wantRows               int64
	}{
		{"clash", "", "t1", "main.t1", 0},
		{"clash", "", "orders", "", 0},
		{"clash", "", "does_not_exist", "", 0},
		{"", "clash", "orders", "clash.orders", 2},
		{"", "clash", "t1", "", 0},
		{"", "clash", "does_not_exist", "", 0},
		{"clash", "clash", "orders", "clash.orders", 2},
		{"clash", "clash", "t1", "", 0},
	} {
		src := &source.Source{
			Handle:   "@clash_" + strconv.Itoa(i),
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
			Catalog:  tc.catalog,
			Schema:   tc.schema,
		}
		th.Add(src)
		md, err := openReadOnly(t, th, src).TableMetadata(th.Context, tc.table, driver.WithRowCounts)
		if tc.wantFQ == "" {
			require.Nil(t, md, "%+v", tc)
			require.True(t, errz.Has[*driver.NotExistError](err), "%+v: %v", tc, err)
			continue
		}
		require.NoError(t, err, "%+v", tc)
		require.Equal(t, tc.wantFQ, md.FQName)
		require.Equal(t, new(tc.wantRows), md.RowCount)
	}
}

// TestTableMetadata_CatalogOnly verifies that a missing table is reported as
// driver.NotExistError when the source has a catalog override but no schema
// override. DuckDB ignores case in a catalog name, so "CATALOG_ONLY" names the
// database too.
func TestTableMetadata_CatalogOnly(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "catalog_only.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(), `CREATE TABLE t (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, catalog := range []string{"catalog_only", "CATALOG_ONLY"} {
		src := &source.Source{
			Handle:   "@catalog_only_" + strconv.Itoa(i),
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
			Catalog:  catalog,
		}
		th.Add(src)

		grip := openReadOnly(t, th, src)
		md, err := grip.TableMetadata(th.Context, "t", driver.WithRowCounts)
		require.NoError(t, err, "catalog %q", catalog)
		require.Equal(t, "main.t", md.FQName, "catalog %q", catalog)

		_, err = grip.TableMetadata(th.Context, "does_not_exist", driver.WithRowCounts)
		require.True(t, errz.Has[*driver.NotExistError](err), "catalog %q: %v", catalog, err)
	}
}
