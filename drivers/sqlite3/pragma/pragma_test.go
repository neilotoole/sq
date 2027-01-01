package pragma_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/drivers/sqlite3/pragma"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestProperties(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)

	p := &sqlite3.Provider{}
	d, err := p.DriverFor(drivertype.SQLite)
	require.NoError(t, err)
	props, err := pragma.Properties(t.Context(), db, d.(driver.SQLDriver).ErrWrapFunc(), nil)
	require.NoError(t, err)
	require.IsType(t, []any{}, props["compile_options"])
	require.Greater(t, len(props["compile_options"].([]any)), 1)
	require.IsType(t, []any{}, props["module_list"])
	require.NotEmpty(t, props["module_list"])
	require.IsType(t, int64(0), props["page_size"])
	require.Equal(t, "UTF-8", props["encoding"])
	require.Equal(t, []any{map[string]any{"seq": int64(0), "name": "main", "file": ""}}, props["database_list"])
	for _, name := range []string{
		"pragma_list", "optimize", "integrity_check", "quick_check",
		"foreign_key_check", "incremental_vacuum", "wal_checkpoint",
	} {
		require.NotContains(t, props, name)
	}
}

// TestProperties_ModuleList verifies that module_list doesn't depend on what the
// connection was used for before. SQLite adds the modules for the pragma and
// JSON functions to a connection when it first uses them. A pragma's module gets
// the name as it's written in the query, so the connection has case-sensitive
// LIKE, to check that the case of the name doesn't matter.
func TestProperties_ModuleList(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:?_case_sensitive_like=true")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)

	want, ok, err := pragma.Read(t.Context(), db, "module_list", wrapError)
	require.NoError(t, err)
	require.True(t, ok)
	require.Contains(t, want, "rtree")

	for _, fn := range []string{
		"pragma_table_list()", "PRAGMA_Cache_Size()",
		"json_each('[1]')", "json_tree('[1]')", "jsonb_each('[1]')", "jsonb_tree('[1]')",
	} {
		_, err = db.ExecContext(t.Context(), "SELECT * FROM "+fn)
		require.NoError(t, err)
		got, ok, err := pragma.Read(t.Context(), db, "module_list", wrapError)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, want, got, "after use of %s", fn)
	}
}

// TestProperties_TableListOrder verifies that table_list is sorted by name. The
// order in which SQLite lists tables depends on the order in which they were
// created.
func TestProperties_TableListOrder(t *testing.T) {
	stmts := []string{
		"CREATE TABLE t1 (a)", "CREATE TABLE t2 (a)", "CREATE VIEW v1 AS SELECT 1", "CREATE TABLE T0 (a)",
		"CREATE TEMP TABLE a1 (a)",
	}
	tableNames := func() []string {
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { require.NoError(t, db.Close()) }()
		db.SetMaxOpenConns(1)
		for _, stmt := range stmts {
			_, err = db.ExecContext(t.Context(), stmt)
			require.NoError(t, err)
		}

		val, ok, err := pragma.Read(t.Context(), db, "table_list", wrapError)
		require.NoError(t, err)
		require.True(t, ok)
		var names []string
		for _, item := range val.([]any) {
			row := item.(map[string]any)
			names = append(names, row["schema"].(string)+"."+row["name"].(string))
		}
		return names
	}

	want := []string{
		"main.T0", "main.sqlite_schema", "main.t1", "main.t2", "main.v1", "temp.a1", "temp.sqlite_temp_schema",
	}
	require.Equal(t, want, tableNames())
	slices.Reverse(stmts)
	require.Equal(t, want, tableNames())
}

// An application table or view can have the same name as a pragma function.
// Neither discovery nor an individual read should return its rows.
func TestProperties_ShadowedPragma(t *testing.T) {
	for _, tc := range []struct {
		name, ddl string
	}{
		{"discovery", "CREATE VIEW pragma_pragma_list AS SELECT 'page_size' AS name"},
		{"setting", "CREATE TABLE pragma_table_list (label TEXT); INSERT INTO pragma_table_list VALUES ('application row')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sql.Open("sqlite3", ":memory:")
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			_, err = db.ExecContext(t.Context(), tc.ddl)
			require.NoError(t, err)
			d, err := (&sqlite3.Provider{}).DriverFor(drivertype.SQLite)
			require.NoError(t, err)
			props, err := pragma.Properties(t.Context(), db, d.(driver.SQLDriver).ErrWrapFunc(), nil)
			require.ErrorContains(t, err, "is not a function")
			require.Nil(t, props)
		})
	}
}

func TestRead(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	for _, tc := range []struct {
		name, query string
		want        any
		found       bool
		wantErr     bool
	}{
		{name: "empty", query: "SELECT NULL WHERE 0"},
		{name: "nullable", query: "SELECT NULL", found: true},
		{name: "compile_options", query: "SELECT 'ONE'", want: []any{"ONE"}, found: true},
		{name: "partway", wantErr: true, query: `
			SELECT CASE WHEN column1 > 1 THEN abs(-9223372036854775808) ELSE column1 END
			FROM (VALUES (1), (2))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := queryDB{DB: db, query: tc.query}
			value, ok, readErr := pragma.Read(t.Context(), db, tc.name, wrapError)
			if tc.wantErr {
				require.ErrorContains(t, readErr, "integer overflow")
				require.False(t, ok)
				return
			}
			require.NoError(t, readErr)
			require.Equal(t, tc.found, ok)
			require.Equal(t, tc.want, value)
		})
	}

	t.Run("missing pragma", func(t *testing.T) {
		db := queryDB{DB: db, err: driver.NewNotExistError(errz.New("unsupported"), "pragma_missing")}
		_, ok, readErr := pragma.Read(t.Context(), db, "missing", wrapError)
		require.NoError(t, readErr)
		require.False(t, ok)

		_, _, readErr = pragma.Read(t.Context(), db, "other", wrapError)
		require.ErrorIs(t, readErr, db.err)
	})
}

type queryDB struct {
	sqlz.DB
	query string
	err   error
}

func (db queryDB) QueryContext(ctx context.Context, _ string, args ...any) (*sql.Rows, error) {
	if db.err != nil {
		return nil, db.err
	}
	return db.DB.QueryContext(ctx, db.query, args...)
}

func wrapError(err error) error {
	return errz.Err(err)
}
