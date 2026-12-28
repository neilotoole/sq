package sqlite3_test

import (
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

// TestSakilaScripts_Split splits the Sakila scripts, and runs each statement by
// itself, which shows that SQLite accepts every one as complete.
func TestSakilaScripts_Split(t *testing.T) {
	db, err := sql.Open(drivertype.SQLite.String(), filepath.Join(tu.TempDir(t), "sakila.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	drvr, err := (&sqlite3.Provider{Log: lgt.New(t)}).DriverFor(drivertype.SQLite)
	require.NoError(t, err)
	sqlDrvr, ok := drvr.(driver.SQLDriver)
	require.True(t, ok)
	scripter, ok := sqlDrvr.(driver.Scripter)
	require.True(t, ok)
	rules := scripter.ScriptSupport().Rules

	for _, script := range []struct {
		fpath string
		stmts int
	}{
		{"testdata/sqlite-sakila-schema.sql", 79},
		{"testdata/sqlite-sakila-insert-data.sql", 46291},
	} {
		f, err := os.Open(script.fpath)
		require.NoError(t, err)
		sp := sqlsplit.New(f, rules)
		var n int
		for {
			stmt, err := sp.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			_, err = conn.ExecContext(t.Context(), stmt.Text)
			require.NoError(t, err, "%s:%d", script.fpath, stmt.Line)
			n++
		}
		require.NoError(t, f.Close())
		require.Equal(t, script.stmts, n)
	}

	for query, want := range map[string]int{
		"SELECT count(*) FROM sqlite_master WHERE type = 'table'":   17,
		"SELECT count(*) FROM sqlite_master WHERE type = 'index'":   39,
		"SELECT count(*) FROM sqlite_master WHERE type = 'trigger'": 30,
		"SELECT count(*) FROM sqlite_master WHERE type = 'view'":    7,
		"SELECT count(*) FROM rental":                               16044,
	} {
		var got int
		require.NoError(t, conn.QueryRowContext(t.Context(), query).Scan(&got))
		require.Equal(t, want, got, query)
	}
}
