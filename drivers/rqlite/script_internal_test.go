package rqlite

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

func TestClassifyScriptStmt(t *testing.T) {
	for _, verb := range []string{"BEGIN", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE"} {
		_, err := classifyScriptStmt(sqlsplit.Stmt{Verb: verb})
		require.EqualError(t, err, verb+" is not supported: rqlite runs each statement in its own transaction")
	}

	for verb, want := range map[string]driver.StmtClass{
		"INSERT": {ChangesRows: true},
		"PRAGMA": {Query: true},
		"SELECT": {Query: true},
		"CREATE": {},
		"VACUUM": {},
	} {
		got, err := classifyScriptStmt(sqlsplit.Stmt{Verb: verb})
		require.NoError(t, err)
		require.Equal(t, want, got, verb)
	}
}

// newStmtTestDB returns a DB for a server that answers each request with resp. The
// path of each request is appended to paths, and its body to bodies.
func newStmtTestDB(t *testing.T, resp string) (db *sql.DB, paths, bodies *[]string) {
	t.Helper()
	paths, bodies = new([]string), new([]string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*paths, *bodies = append(*paths, r.URL.Path), append(*bodies, string(body))
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(server.Close)
	db = sql.OpenDB(newTestConnector(server.URL+"?disableClusterDiscovery=true", newTransport(false)))
	t.Cleanup(func() { _ = db.Close() })
	return db, paths, bodies
}

// TestUnifiedQuery verifies that the unifiedQuery argument selects the endpoint of
// only its own query, and that it isn't sent.
func TestUnifiedQuery(t *testing.T) {
	const query = "DELETE FROM t RETURNING a"
	db, paths, bodies := newStmtTestDB(t, `{"results":[{"columns":["a"],"types":["integer"],"values":[[7]]}]}`)
	for _, args := range [][]any{{unifiedQuery{}}, {}} {
		var got int
		require.NoError(t, db.QueryRowContext(t.Context(), query, args...).Scan(&got))
		require.Equal(t, 7, got)
	}
	require.Equal(t, []string{"/db/request", "/db/query"}, *paths)
	require.Equal(t, []string{`[["` + query + `"]]`, `[["` + query + `"]]`}, *bodies)
}

// TestUnifiedQuery_NoColumns verifies that a statement without a result, such as
// "PRAGMA user_version = 1", returns no columns.
func TestUnifiedQuery_NoColumns(t *testing.T) {
	db, _, _ := newStmtTestDB(t, `{"results":[{"last_insert_id":3,"rows_affected":4}]}`)
	rows, err := db.QueryContext(t.Context(), "PRAGMA user_version = 1", unifiedQuery{})
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	cols, err := rows.Columns()
	require.NoError(t, err)
	require.Empty(t, cols)
	require.False(t, rows.Next())
	require.NoError(t, rows.Err())
}

// TestStmtExec_RequestError verifies that it's an error if the server returns one
// for the request, and not for the statement. gorqlite ignores it.
func TestStmtExec_RequestError(t *testing.T) {
	db, _, _ := newStmtTestDB(t, `{"results":[],"error":"FOREIGN KEY constraint failed"}`)
	_, err := db.ExecContext(t.Context(), "INSERT INTO t VALUES (1)")
	require.EqualError(t, err, "rqlite: statement failed on the server: no details available")

	// A statement that changes nothing has a result.
	db, _, _ = newStmtTestDB(t, `{"results":[{}]}`)
	_, err = db.ExecContext(t.Context(), "CREATE TABLE t(a)")
	require.NoError(t, err)
}
