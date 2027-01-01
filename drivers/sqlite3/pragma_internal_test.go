package sqlite3

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestGetDBProperties_UncountableTable verifies that a view or virtual table whose
// columns can't be counted doesn't make getDBProperties fail, whichever error
// SQLite returns for it.
func TestGetDBProperties_UncountableTable(t *testing.T) {
	const (
		ddlTable = `CREATE TABLE t (a, b)`
		ddlView  = `CREATE VIEW v AS SELECT a FROM t`
		ddlBad   = `CREATE VIEW bad AS SELECT * FROM missing`
		ddlRTree = `CREATE VIRTUAL TABLE r USING rtree(id, x0, x1)`
		damage   = `UPDATE r_node SET data = x'00'`
	)

	for _, tc := range []struct {
		name  string
		stmts []string
		// want has the ncol of some of the tables.
		want map[string]int64
		// uncountable is the table for which the query fails, with wantCode.
		uncountable string
		wantCode    sqlite3.ErrNo
	}{
		{
			name:        "damaged_rtree",
			stmts:       []string{ddlTable, ddlRTree, ddlView, ddlBad, damage},
			want:        map[string]int64{"t": 2, "v": 1, "bad": 0, "r": 0},
			uncountable: "r",
			wantCode:    sqlite3.ErrCorrupt,
		},
		{
			name:        "view_on_damaged_rtree",
			stmts:       []string{ddlTable, ddlRTree, `CREATE VIEW rv AS SELECT * FROM r`, ddlView, damage},
			want:        map[string]int64{"t": 2, "v": 1, "rv": 0},
			uncountable: "rv",
			wantCode:    sqlite3.ErrCorrupt,
		},
		{
			name: "recursive_vtab",
			stmts: []string{
				ddlTable, `CREATE TABLE c (a, b)`, `CREATE VIRTUAL TABLE f USING fts4(content=c)`,
				`DROP TABLE c`, `CREATE VIEW c AS SELECT * FROM f`, ddlView,
			},
			want:        map[string]int64{"t": 2, "v": 1, "c": 0, "f": 0},
			uncountable: "f",
			wantCode:    sqlite3.ErrLocked,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := reopenTestDB(t, tc.stmts...)
			props, err := getDBProperties(t.Context(), db)
			require.NoError(t, err)
			got := map[string]int64{}
			for _, item := range props["table_list"].([]any) {
				row := item.(map[string]any)
				if _, ok := tc.want[row["name"].(string)]; ok {
					got[row["name"].(string)] = row["ncol"].(int64)
				}
			}
			require.Equal(t, tc.want, got)

			// Check the code last, because this query affects what table_list returns on
			// the same connection.
			_, err = db.ExecContext(t.Context(), `SELECT count(*) FROM pragma_table_xinfo(?)`, tc.uncountable)
			sqliteErr, ok := errz.As[sqlite3.Error](err)
			require.True(t, ok, "%v", err)
			require.Equal(t, tc.wantCode, sqliteErr.Code)
		})
	}
}

// TestGetDBProperties_Canceled verifies that getDBProperties fails if the context
// is canceled while it counts the columns of a view.
func TestGetDBProperties_Canceled(t *testing.T) {
	db := reopenTestDB(t, `CREATE VIEW bad AS SELECT * FROM missing`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	props, err := getDBProperties(ctx, cancelDB{DB: db, cancel: cancel, substr: "pragma_table_xinfo"})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "read pragma: table_list")
	require.Nil(t, props)
}

// TestIsColumnCountErr tests which errors leave a table's ncol as SQLite gave it.
func TestIsColumnCountErr(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"error", sqlite3.Error{Code: sqlite3.ErrError}, true},
		{"corrupt", sqlite3.Error{Code: sqlite3.ErrCorrupt}, true},
		{"locked", sqlite3.Error{Code: sqlite3.ErrLocked}, true},
		{"io", sqlite3.Error{Code: sqlite3.ErrIoErr}, true},
		{"auth", sqlite3.Error{Code: sqlite3.ErrAuth}, true},
		{"busy", sqlite3.Error{Code: sqlite3.ErrBusy}, false},
		{"interrupt", sqlite3.Error{Code: sqlite3.ErrInterrupt}, false},
		{"no_mem", sqlite3.Error{Code: sqlite3.ErrNomem}, false},
		{"canceled", context.Canceled, false},
		{"other", errz.New("other"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isColumnCountErr(tc.err))
			require.Equal(t, tc.want, isColumnCountErr(errw(tc.err)))
		})
	}
}

// reopenTestDB returns a new database file, closed and opened again after executing
// stmts, so that SQLite hasn't yet read the definitions of its views and virtual
// tables.
func reopenTestDB(t *testing.T, stmts ...string) *sql.DB {
	t.Helper()
	fp := filepath.Join(tu.TempDir(t), "test.db")
	db, err := sql.Open(dbDrvr, fp)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	for _, stmt := range stmts {
		_, err = db.ExecContext(t.Context(), stmt)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())

	db, err = sql.Open(dbDrvr, fp)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

// cancelDB calls cancel before it runs a query that contains substr.
type cancelDB struct {
	sqlz.DB
	cancel context.CancelFunc
	substr string
}

func (db cancelDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, db.substr) {
		db.cancel()
	}
	return db.DB.QueryContext(ctx, query, args...)
}
