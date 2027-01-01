package oracle

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Exercise the owner predicates and joins with a small dictionary in SQLite.
// Both schemas have a view called ACTOR, but the definitions, columns,
// comments, triggers and row counts differ.
func TestGripTableMetadata_Owner(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)

	ctx := t.Context()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	err = conn.Raw(func(c any) error {
		return c.(*sqlite3.SQLiteConn).RegisterFunc("SYS_CONTEXT", func(_, _ string) string {
			return "MAIN"
		}, true)
	})
	require.NoError(t, conn.Close())
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
ATTACH ':memory:' AS "OTHER";
CREATE VIEW ACTOR AS SELECT 1 AS id;
CREATE VIEW OTHER.ACTOR AS SELECT 1 AS id UNION ALL SELECT 2;
CREATE TABLE all_views (owner, view_name, text);
INSERT INTO all_views VALUES ('MAIN', 'ACTOR', 'local'), ('OTHER', 'ACTOR', 'remote');
CREATE VIEW all_objects AS SELECT owner, view_name AS object_name, 'VIEW' AS object_type FROM all_views;
CREATE TABLE all_tab_comments (owner, table_name, table_type, comments);
INSERT INTO all_tab_comments SELECT owner, view_name, 'VIEW', text FROM all_views;
CREATE TABLE all_tab_cols (owner, table_name, column_name, data_type, data_precision, data_scale,
    char_length, char_used, data_length, nullable, column_id, identity_column, virtual_column,
    collation, data_default, hidden_column);
INSERT INTO all_tab_cols (owner, table_name, column_name, data_type, nullable, column_id,
    identity_column, virtual_column, hidden_column)
    SELECT owner, view_name, 'ID', 'NUMBER', 'N', 1, 'NO', 'NO', 'NO' FROM all_views;
CREATE TABLE all_col_comments (owner, table_name, column_name, comments);
INSERT INTO all_col_comments SELECT owner, view_name, 'ID', text FROM all_views;
CREATE TABLE all_constraints (owner, constraint_name, table_name, constraint_type);
CREATE TABLE all_cons_columns (owner, constraint_name, column_name);
CREATE TABLE all_triggers (table_owner, table_name, trigger_name, trigger_type, triggering_event, status, trigger_body);
INSERT INTO all_triggers SELECT owner, view_name, text, 'INSTEAD OF', 'INSERT', 'ENABLED', NULL FROM all_views;`)
	require.NoError(t, err)

	for _, tc := range []struct {
		schema, catalog, want string
		rows                  int64
	}{
		{"other", "MAIN", "remote", 2},
		{"", "OTHER", "local", 1},
	} {
		t.Run(tc.want, func(t *testing.T) {
			src := &source.Source{Handle: "@ora", Schema: tc.schema, Catalog: tc.catalog}
			g := &grip{db: db, src: src, drvr: &driveri{}}
			md, err := g.TableMetadata(t.Context(), "actor", driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, tc.rows, md.RowCount)
			require.Equal(t, tc.want, md.ViewDefinition)
			require.Equal(t, tc.want, md.Comment)
			require.Len(t, md.Columns, 1)
			require.Equal(t, tc.want, md.Columns[0].Comment)
			require.Len(t, md.Triggers, 1)
			require.Equal(t, tc.want, md.Triggers[0].Name)
		})
	}
}

// REPORTS and OPS each own a BY_ID index on SALES.ORDERS. Only the
// REPORTS index backs the primary key.
func TestGetOracleIndexes_Owner(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)

	_, err = db.ExecContext(t.Context(), `
CREATE TABLE all_indexes (owner, index_name, table_owner, table_name, uniqueness, index_type, generated);
INSERT INTO all_indexes VALUES
    ('REPORTS', 'BY_ID', 'SALES', 'ORDERS', 'UNIQUE', 'NORMAL', 'N'),
    ('OPS', 'BY_ID', 'SALES', 'ORDERS', 'NONUNIQUE', 'NORMAL', 'N');
CREATE TABLE all_ind_columns (index_owner, index_name, table_owner, table_name, column_name, column_position);
INSERT INTO all_ind_columns VALUES
    ('REPORTS', 'BY_ID', 'SALES', 'ORDERS', 'ORDER_ID', 1),
    ('OPS', 'BY_ID', 'SALES', 'ORDERS', 'ORDER_DATE', 2),
    ('OPS', 'BY_ID', 'SALES', 'ORDERS', 'CUSTOMER_ID', 1);
CREATE TABLE all_constraints (owner, table_name, constraint_name, constraint_type, index_owner, index_name);
INSERT INTO all_constraints VALUES ('SALES', 'ORDERS', 'ORDERS_PK', 'P', 'REPORTS', 'BY_ID');`)
	require.NoError(t, err)

	for _, tc := range []struct{ name, table string }{
		{"table", "ORDERS"},
		{"source", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := getOracleIndexes(t.Context(), db, "SALES", tc.table)
			require.NoError(t, err)
			require.Equal(t, []*metadata.Index{
				{Name: "BY_ID", Table: "ORDERS", Type: "NORMAL", Columns: []string{"CUSTOMER_ID", "ORDER_DATE"}},
				{Name: "BY_ID", Table: "ORDERS", Type: "NORMAL", Columns: []string{"ORDER_ID"}, Unique: true, Primary: true},
			}, got)
		})
	}
}

// TestMetadataHelpers_ErrorPaths drives the first-query error branch of every
// unexported metadata helper by handing each a closed *sql.DB. This covers the
// errw(err) propagation paths deterministically. sql.Open does not dial the
// server, so no live Oracle is required and the test always runs.
func TestMetadataHelpers_ErrorPaths(t *testing.T) {
	const dsn = "oracle://u:p@localhost:1521/x"
	db, err := sql.Open("oracle", dsn)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	ctx := context.Background()
	const owner, tbl = "SAKILA", "ACTOR"

	_, err = queryOracleObjectNames(ctx, db, owner, queryTables)
	require.Error(t, err)

	_, err = liveRowCount(ctx, db, owner, tbl, driver.MetadataOpts{})
	require.Error(t, err)

	_, err = getColumnsMetadata(ctx, db, owner, tbl)
	require.Error(t, err)

	err = applyVectorColumnTypes(ctx, db, owner, tbl, nil)
	require.Error(t, err)

	_, err = getOraclePKColumnNames(ctx, db, owner, tbl)
	require.Error(t, err)

	_, err = getOracleForeignKeys(ctx, db, owner, tbl)
	require.Error(t, err)

	_, err = getOracleForeignKeys(ctx, db, owner, "")
	require.Error(t, err)

	_, err = getOracleIncomingFKs(ctx, db, owner, tbl)
	require.Error(t, err)

	_, err = getOracleUniqueConstraints(ctx, db, owner, tbl)
	require.Error(t, err)

	_, err = getOracleUniqueConstraints(ctx, db, owner, "")
	require.Error(t, err)

	_, err = getOracleIndexes(ctx, db, owner, tbl)
	require.Error(t, err)

	_, err = getViewMetadata(ctx, db, owner, tbl, true, driver.MetadataOpts{})
	require.Error(t, err)

	_, err = getMaterializedViewMetadata(ctx, db, owner, tbl, driver.MetadataOpts{})
	require.Error(t, err)

	_, err = getTableMetadata(ctx, db, owner, tbl, true, driver.MetadataOpts{})
	require.Error(t, err)

	_, err = getObjectMetadata(ctx, db, owner, tbl, driver.MetadataOpts{})
	require.Error(t, err)

	_, err = loadSchemaObjectsMetadata(ctx, slog.New(slog.DiscardHandler), "@h", db, owner, driver.MetadataOpts{})
	require.Error(t, err)

	src := &source.Source{Handle: "@h", Location: location.Parse(drivertype.Oracle, dsn)}
	_, err = getSourceMetadata(ctx, src, db, false, driver.MetadataOpts{})
	require.Error(t, err)
}
