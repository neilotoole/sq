package duckdb

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh/tu"
)

// TestTableMetadata_TempTable verifies the metadata of a temp table, which
// DuckDB keeps in a separate database, temp, and resolves before a table of
// the same name in the source's database. A temp table exists only on the
// connection that created it, so the test uses one connection, rather than a
// grip, whose metadata queries can each take a connection from the pool.
func TestTableMetadata_TempTable(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("duckdb", filepath.Join(tu.TempDir(t), "temp_table.duckdb"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.ExecContext(ctx, `CREATE TABLE shadowed (id INTEGER);
INSERT INTO shadowed VALUES (1);
CREATE TEMP TABLE shadowed (id INTEGER);
INSERT INTO temp.shadowed VALUES (1), (2), (3);
CREATE TEMP TABLE only_temp (id INTEGER);
INSERT INTO only_temp VALUES (1), (2)`)
	require.NoError(t, err)

	// A query names the table without a schema, as TableMetadata passes it
	// for a source without overrides.
	for tbl, wantCount := range map[string]int64{"only_temp": 2, "shadowed": 3} {
		md, err := getTableMetadata(ctx, conn, "main", tbl, `"`+tbl+`"`, driver.WithRowCounts)
		require.NoError(t, err, tbl)
		require.Equal(t, wantCount, md.RowCount, tbl)
	}

	tables, err := getSchemaTableMetadata(ctx, conn, "main", driver.WithRowCounts)
	require.NoError(t, err)
	var found bool
	for _, tbl := range tables {
		if tbl.Name == "only_temp" {
			found = true
			require.Equal(t, int64(2), tbl.RowCount)
		}
	}
	require.True(t, found)
}

// TestTableMetadata_AttachedDatabase verifies that the metadata of a view in
// the source's database isn't taken from a table of the same name in an
// attached database, which a query by the view's name doesn't read.
func TestTableMetadata_AttachedDatabase(t *testing.T) {
	ctx := context.Background()
	dir := tu.TempDir(t)
	db, err := sql.Open("duckdb", filepath.Join(dir, "attach_main.duckdb"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.ExecContext(ctx, `ATTACH '`+filepath.Join(dir, "attach_other.duckdb")+`' AS other;
CREATE TABLE other.main.attachcase (id INTEGER);
CREATE VIEW main.attachcase AS SELECT 1 AS id`)
	require.NoError(t, err)

	md, err := getTableMetadata(ctx, conn, "main", "attachcase", `"attachcase"`, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, "VIEW", md.DBTableType)
	require.Equal(t, int64(1), md.RowCount)
}

// TestTableExists_OtherDatabase verifies that a table in another attached
// database doesn't count, or else --insert doesn't create its table. A temp
// table counts for an unqualified name only.
func TestTableExists_OtherDatabase(t *testing.T) {
	ctx := context.Background()
	dir := tu.TempDir(t)
	db, err := sql.Open("duckdb", filepath.Join(dir, "a.duckdb"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.ExecContext(ctx, `ATTACH `+stringz.SingleQuote(filepath.Join(dir, "b.duckdb"))+` AS b;
CREATE TABLE b.main.only_b (id INTEGER);
CREATE VIEW b.main.view_b AS SELECT 1 AS id;
CREATE TABLE t (id INTEGER);
CREATE VIEW v AS SELECT 1 AS id;
CREATE TEMP TABLE only_temp (id INTEGER)`)
	require.NoError(t, err)

	for _, tc := range []struct {
		schma, tbl string
		want       bool
	}{
		{"", "t", true},
		{"main", "t", true},
		{"", "v", true},
		{"main", "v", true},
		{"", "only_b", false},
		{"main", "only_b", false},
		{"", "view_b", false},
		{"", "only_temp", true},
		{"main", "only_temp", false},
	} {
		got, err := tableExists(ctx, conn, tc.schma, tc.tbl)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%+v", tc)
	}
}

// TestNewAppender_Qualified verifies that the Appender finds a table by its full
// name, and not one of the same name in the current schema. If it can't, then
// NewBatchInsert uses INSERT, which is much slower.
func TestNewAppender_Qualified(t *testing.T) {
	ctx := context.Background()
	const catalog, schma, tbl = `d"b.x`, `s"c.h'?`, `t"b.l`
	db, err := sql.Open("duckdb", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	fq := tablefq.T{Catalog: catalog, Schema: schma, Table: tbl}
	_, err = conn.ExecContext(ctx, `ATTACH ':memory:' AS `+stringz.DoubleQuote(catalog)+`;
CREATE SCHEMA `+tablefq.T{Schema: catalog, Table: schma}.String()+`;
CREATE TABLE `+fq.String()+` (id INTEGER);
CREATE TABLE `+stringz.DoubleQuote(tbl)+` (id INTEGER)`)
	require.NoError(t, err)

	appender, err := newAppender(lgt.New(t), conn, fq, []string{"id"})
	require.NoError(t, err)
	require.NoError(t, conn.Raw(func(any) error {
		if err := appender.AppendRow(int32(1)); err != nil {
			return err
		}
		return appender.Close()
	}))

	var n int
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT count(*) FROM "+fq.String()).Scan(&n))
	require.Equal(t, 1, n)
}

// TestExists_NameCase verifies that the lookups of a table and a schema ignore
// case as DuckDB does: only that of ASCII letters. See #2368.
func TestExists_NameCase(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("duckdb", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(ctx, `CREATE SCHEMA "AltÄ"; CREATE TABLE "AltÄ"."MixedÄ" (id INTEGER)`)
	require.NoError(t, err)

	for name, want := range map[string]bool{"AltÄ": true, "aLTÄ": true, "Altä": false, "Alt": false, "": false} {
		got, err := schemaExists(ctx, db, name)
		require.NoError(t, err)
		require.Equal(t, want, got, "schema %q", name)
	}
	for name, want := range map[string]bool{"MixedÄ": true, "mIXEDÄ": true, "Mixedä": false, "Mixed": false} {
		got, err := tableExists(ctx, db, "AltÄ", name)
		require.NoError(t, err)
		require.Equal(t, want, got, "table %q", name)

		// DuckDB agrees.
		_, err = db.ExecContext(ctx, `SELECT * FROM "aLTÄ".`+stringz.DoubleQuote(name))
		require.Equal(t, want, err == nil, "query of table %q: %v", name, err)
	}
}

func TestGrip_QualifyTable(t *testing.T) {
	for _, tc := range []struct{ catalog, schema, wantCatalog, wantSchema string }{
		{},
		{schema: "alt", wantSchema: "alt"},
		{schema: "main", wantSchema: "main"},
		{schema: "sales", wantCatalog: "Sales", wantSchema: "sales"},
		{schema: "TEMP", wantCatalog: "Sales", wantSchema: "TEMP"},
		{schema: "system", wantCatalog: "Sales", wantSchema: "system"},
		{schema: "information_schema", wantSchema: "information_schema"},
		{schema: "pg_catalog", wantSchema: "pg_catalog"},
		{catalog: "sales", wantCatalog: "sales", wantSchema: "main"},
		{catalog: "other", wantCatalog: "other", wantSchema: "main"},
		{catalog: "sales", schema: "sales", wantCatalog: "sales", wantSchema: "sales"},
	} {
		g := &grip{
			src:  &source.Source{Catalog: tc.catalog, Schema: tc.schema},
			drvr: &driveri{database: "Sales"},
		}
		require.Equal(t, tablefq.T{Catalog: tc.wantCatalog, Schema: tc.wantSchema, Table: "t"}, g.QualifyTable("t"))
	}
}

// TestMetadata_AttachedDatabaseOverlap verifies that metadata reads only the
// source's database and temp when an attached database has objects of the
// same names (#1767): a query by an unqualified name doesn't read them.
func TestMetadata_AttachedDatabaseOverlap(t *testing.T) {
	ctx := context.Background()
	dir := tu.TempDir(t)
	db, err := sql.Open("duckdb", filepath.Join(dir, "overlap_main.duckdb"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.ExecContext(ctx, `ATTACH '`+filepath.Join(dir, "overlap_other.duckdb")+`' AS other;
CREATE TABLE t (a INTEGER PRIMARY KEY, b VARCHAR);
CREATE TABLE other.main.t (x INTEGER, y INTEGER, z INTEGER PRIMARY KEY);
CREATE TABLE other.main.only_other (q INTEGER);
CREATE VIEW v AS SELECT 1 AS id;
CREATE VIEW other.main.v AS SELECT 2 AS id;
CREATE TABLE shadowed (id INTEGER);
CREATE TEMP VIEW shadowed AS SELECT 42 AS id, 'w' AS w;
CREATE TEMP VIEW tmpv AS SELECT 1 AS k`)
	require.NoError(t, err)

	colNames := func(tbl string) []string {
		md, err := getTableMetadata(ctx, conn, "main", tbl, `"`+tbl+`"`)
		require.NoError(t, err, tbl)
		names := make([]string, len(md.Columns))
		for i, col := range md.Columns {
			names[i] = col.Name
		}
		return names
	}

	t.Run("columns_and_pk", func(t *testing.T) {
		md, err := getTableMetadata(ctx, conn, "main", "t", `"t"`)
		require.NoError(t, err)
		require.Len(t, md.Columns, 2)
		require.Equal(t, "a", md.Columns[0].Name)
		require.True(t, md.Columns[0].PrimaryKey)
		require.Equal(t, "b", md.Columns[1].Name)
		require.False(t, md.Columns[1].PrimaryKey)
	})

	t.Run("temp_object_first", func(t *testing.T) {
		// A query of shadowed reads the temp view, not the table.
		md, err := getTableMetadata(ctx, conn, "main", "shadowed", `"shadowed"`)
		require.NoError(t, err)
		require.Equal(t, "VIEW", md.DBTableType)
		require.Equal(t, []string{"id", "w"}, colNames("shadowed"))
		require.Contains(t, md.ViewDefinition, "SELECT 42 AS id")
	})

	t.Run("temp_view_definition", func(t *testing.T) {
		md, err := getTableMetadata(ctx, conn, "main", "tmpv", `"tmpv"`)
		require.NoError(t, err)
		require.Contains(t, md.ViewDefinition, "SELECT 1 AS k")
	})

	t.Run("list_table_names", func(t *testing.T) {
		names, err := listTableNames(ctx, conn, "main", true, true)
		require.NoError(t, err)
		require.NotContains(t, names, "only_other")
		require.Equal(t, 1, countOf(names, "t"))
		require.Equal(t, 1, countOf(names, "v"))
	})

	t.Run("schema_tables", func(t *testing.T) {
		tables, err := getSchemaTableMetadata(ctx, conn, "main")
		require.NoError(t, err)
		var names []string
		for _, tbl := range tables {
			names = append(names, tbl.Name)
			if tbl.Name == "t" {
				require.Len(t, tbl.Columns, 2)
			}
		}
		require.NotContains(t, names, "only_other")
		require.Equal(t, 1, countOf(names, "t"))
		require.Equal(t, 1, countOf(names, "v"))
	})
}

func countOf(names []string, name string) int {
	var n int
	for _, s := range names {
		if s == name {
			n++
		}
	}
	return n
}
