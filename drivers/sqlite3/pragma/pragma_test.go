package pragma_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	sqlite3driver "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/drivers/sqlite3/pragma"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

func TestProperties(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)

	p := &sqlite3.Provider{}
	d, err := p.DriverFor(drivertype.SQLite)
	require.NoError(t, err)
	props, err := pragma.Properties(t.Context(), db, d.(driver.SQLDriver).ErrWrapFunc(), nil, nil)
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

// TestProperties_TableListNCol verifies that a broken view doesn't affect the
// ncol of other views and virtual tables in table_list. SQLite can report 0 for
// them, depending on the order in which they were created.
func TestProperties_TableListNCol(t *testing.T) {
	const ddlTable = "CREATE TABLE t (a, b)"
	stmts := []string{
		"CREATE VIEW v1 AS SELECT * FROM t",
		"CREATE VIEW v2 AS SELECT a, b, 1 AS c FROM v1",
		"CREATE VIEW bad AS SELECT * FROM missing",
		"CREATE VIEW bad2 AS SELECT * FROM bad",
		`CREATE VIEW "it's ""v""" AS SELECT a FROM t`,
		"CREATE VIRTUAL TABLE vt USING fts3 (x, y)",
	}
	want := map[string]any{
		"main.t": int64(2), "main.v1": int64(2), "main.v2": int64(3), "main.bad": int64(0), "main.bad2": int64(0),
		`main.it's "v"`: int64(1),
		// FTS3 adds hidden columns for the table's name, docid and langid.
		"main.vt": int64(5),
		// The view has the same name as one in the main database.
		"other.v1": int64(4), "other.bad": int64(0),
	}

	for i := range stmts {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			dir := tu.TempDir(t)
			mainPath, otherPath := filepath.Join(dir, "main.db"), filepath.Join(dir, "other.db")
			db := openDB(t, mainPath, append([]string{ddlTable}, slices.Concat(stmts[i:], stmts[:i])...)...)
			require.NoError(t, db.Close())
			db = openDB(t, otherPath, "CREATE VIEW v1 AS SELECT 1, 2, 3, 4", "CREATE VIEW bad AS SELECT * FROM missing")
			require.NoError(t, db.Close())

			// Open the files again, because a connection knows the columns of a virtual
			// table that it created.
			db = openDB(t, mainPath)
			_, err := db.ExecContext(t.Context(), "ATTACH DATABASE ? AS other", otherPath)
			require.NoError(t, err)

			props, err := pragma.Properties(t.Context(), db, sqliteErrw(t), nil, isSQLiteError)
			require.NoError(t, err)
			got := map[string]any{}
			for _, item := range props["table_list"].([]any) {
				row := item.(map[string]any)
				name := row["schema"].(string) + "." + row["name"].(string)
				if _, ok := want[name]; ok {
					got[name] = row["ncol"]
				}
			}
			require.Equal(t, want, got)
		})
	}
}

// TestProperties_TableListNCol_InvalidUTF8 verifies that a view whose name isn't valid
// UTF-8 gets the number of its own columns, and not those of a table that has the
// Unicode replacement character in place of the invalid byte.
func TestProperties_TableListNCol_InvalidUTF8(t *testing.T) {
	db := openDB(t, ":memory:",
		"CREATE VIEW bad AS SELECT * FROM missing",
		"CREATE VIEW \"v\xff\" AS SELECT 1, 2",
		"CREATE TABLE \"v\uFFFD\" (a, b, c, d, e)",
		"CREATE VIEW bad2 AS SELECT * FROM missing",
	)
	props, err := pragma.Properties(t.Context(), db, sqliteErrw(t), nil, isSQLiteError)
	require.NoError(t, err)
	got := map[string]any{}
	for _, item := range props["table_list"].([]any) {
		row := item.(map[string]any)
		got[row["name"].(string)] = row["ncol"]
	}
	require.Equal(t, int64(2), got["v\xff"])
	require.Equal(t, int64(5), got["v\uFFFD"])
}

// TestProperties_TableListNCol_Error verifies that an error that isn't about
// the view itself is returned, and isn't taken for a broken view.
func TestProperties_TableListNCol_Error(t *testing.T) {
	db := openDB(t, ":memory:", "CREATE VIEW bad AS SELECT * FROM missing")
	wantErr := errors.New("connection lost")
	failDB := failQueryDB{DB: db, substr: "pragma_table_xinfo", err: wantErr}

	props, err := pragma.Properties(t.Context(), failDB, sqliteErrw(t), nil, isSQLiteError)
	require.ErrorIs(t, err, wantErr)
	require.Nil(t, props)

	// Without a function to recognize a broken view's error, it's returned too.
	_, err = pragma.Properties(t.Context(), db, sqliteErrw(t), nil, nil)
	require.ErrorContains(t, err, "no such table: main.missing")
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
			props, err := pragma.Properties(t.Context(), db, d.(driver.SQLDriver).ErrWrapFunc(), nil, nil)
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

// failQueryDB returns err for a query that contains substr.
type failQueryDB struct {
	sqlz.DB
	err    error
	substr string
}

func (db failQueryDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, db.substr) {
		return nil, db.err
	}
	return db.DB.QueryContext(ctx, query, args...)
}

// openDB opens the SQLite database at path, with a single connection, and executes
// stmts.
func openDB(t *testing.T, path string, stmts ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)
	for _, stmt := range stmts {
		_, err = db.ExecContext(t.Context(), stmt)
		require.NoError(t, err)
	}
	return db
}

// sqliteErrw returns the SQLite driver's function for wrapping an error.
func sqliteErrw(t *testing.T) func(error) error {
	t.Helper()
	d, err := (&sqlite3.Provider{}).DriverFor(drivertype.SQLite)
	require.NoError(t, err)
	return d.(driver.SQLDriver).ErrWrapFunc()
}

// isSQLiteError reports whether err has SQLite's generic error code.
func isSQLiteError(err error) bool {
	sqliteErr, ok := errors.AsType[sqlite3driver.Error](err)
	return ok && sqliteErr.Code == sqlite3driver.ErrError
}

func wrapError(err error) error {
	return errz.Err(err)
}
