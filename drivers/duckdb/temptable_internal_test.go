package duckdb

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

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
		md, err := getTableMetadata(ctx, conn, "main", tbl, `"`+tbl+`"`)
		require.NoError(t, err, tbl)
		require.Equal(t, wantCount, md.RowCount, tbl)
	}

	tables, err := getSchemaTableMetadata(ctx, conn, "main")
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

	md, err := getTableMetadata(ctx, conn, "main", "attachcase", `"attachcase"`)
	require.NoError(t, err)
	require.Equal(t, "VIEW", md.DBTableType)
	require.Equal(t, int64(1), md.RowCount)
}
