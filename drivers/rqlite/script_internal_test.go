package rqlite

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rqlite/gorqlite"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

func TestClassifyScriptStmt(t *testing.T) {
	for _, verb := range []string{"BEGIN", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE"} {
		_, err := (&script{}).classify(sqlsplit.Stmt{Verb: verb})
		require.EqualError(t, err, verb+" is not supported: rqlite runs each statement in its own transaction")
	}

	for verb, want := range map[string]driver.StmtClass{
		"INSERT": {ChangesRows: true},
		"SELECT": {Query: true},
		"CREATE": {},
		"VACUUM": {},
	} {
		got, err := (&script{}).classify(sqlsplit.Stmt{Verb: verb})
		require.NoError(t, err)
		require.Equal(t, want, got, verb)
	}

	// A PRAGMA that doesn't set anything needs only the permission for queries.
	for text, want := range map[string]bool{
		"PRAGMA foreign_keys = 1":       true,
		"PRAGMA foreign_keys":           false,
		"PRAGMA table_info(t)":          false,
		"PRAGMA table_info('a=b') -- =": false,
	} {
		stmt, err := sqlsplit.New(strings.NewReader(text), sqlsplit.SQLite()).Next()
		require.NoError(t, err)
		got, err := (&script{}).classify(stmt)
		require.NoError(t, err)
		require.Equal(t, driver.StmtClass{Query: true, QueryArgs: want}, got, text)
	}
}

// TestScript_ChangesConn verifies which statements make the later queries of the
// script run on the server's connection for writes. That stops all other writes.
func TestScript_ChangesConn(t *testing.T) {
	for stmt, want := range map[string]bool{
		"PRAGMA case_sensitive_like = ON":         true,
		"CREATE TEMP TABLE t(a)":                  true,
		"create /* a */ temporary view v AS b":    true,
		"CREATE TABLE temp.t(a)":                  true,
		"CREATE TABLE t(a TEXT DEFAULT 'a temp')": false,
		"SELECT * FROM temp.t":                    false,
		"INSERT INTO t VALUES (1)":                false,
	} {
		support := (&driveri{}).ScriptSupport()
		args, err := support.QueryArgs(nil)
		require.NoError(t, err)
		require.Len(t, args, 1)
		unified, ok := args[0].(unifiedQuery)
		require.True(t, ok)

		for _, text := range []string{stmt, "SELECT 1"} {
			s, err := sqlsplit.New(strings.NewReader(text), support.Rules).Next()
			require.NoError(t, err)
			_, err = support.Classify(s)
			require.NoError(t, err)
			require.Equal(t, want, *unified.strong, stmt)
		}
	}
}

// newStmtTestDB returns a DB for a server that answers each request with resp. The
// path of each request, and its consistency level, is appended to paths, and its body
// to bodies.
func newStmtTestDB(t *testing.T, resp string) (db *sql.DB, paths, bodies *[]string) {
	t.Helper()
	paths, bodies = new([]string), new([]string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*paths, *bodies = append(*paths, r.URL.Path+" "+r.URL.Query().Get("level")), append(*bodies, string(body))
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(server.Close)
	db = sql.OpenDB(newTestConnector(server.URL+"?disableClusterDiscovery=true", newTransport(false)))
	t.Cleanup(func() { _ = db.Close() })
	return db, paths, bodies
}

// TestUnifiedQuery verifies that the unifiedQuery argument selects the endpoint and
// the consistency level of only its own query, and that it isn't sent.
func TestUnifiedQuery(t *testing.T) {
	const query = "DELETE FROM t RETURNING a"
	db, paths, bodies := newStmtTestDB(t, `{"results":[{"columns":["a"],"types":["integer"],"values":[[7]]}]}`)
	strong := true
	for _, args := range [][]any{{unifiedQuery{}}, {unifiedQuery{strong: &strong}}, {}} {
		var got int
		require.NoError(t, db.QueryRowContext(t.Context(), query, args...).Scan(&got))
		require.Equal(t, 7, got)
	}
	require.Equal(t, []string{"/db/request weak", "/db/request strong", "/db/query weak"}, *paths)
	body := `[["` + query + `"]]`
	require.Equal(t, []string{body, body, body}, *bodies)
}

// TestUnifiedQuery_Prepared verifies that the argument applies to only one query of a
// prepared statement, and that its other arguments are sent.
func TestUnifiedQuery_Prepared(t *testing.T) {
	db, paths, bodies := newStmtTestDB(t, `{"results":[{"columns":["a"],"types":["integer"],"values":[[7]]}]}`)
	stmt, err := db.PrepareContext(t.Context(), "SELECT ?")
	require.NoError(t, err)
	defer func() { require.NoError(t, stmt.Close()) }()
	for _, args := range [][]any{{unifiedQuery{}, 5}, {6}} {
		var got int
		require.NoError(t, stmt.QueryRowContext(t.Context(), args...).Scan(&got))
	}
	require.Equal(t, []string{"/db/request weak", "/db/query weak"}, *paths)
	require.Equal(t, []string{`[["SELECT ?",5]]`, `[["SELECT ?",6]]`}, *bodies)
}

// TestUnifiedQuery_NoReturnedRows verifies that it's an error if the server doesn't
// return the rows of a RETURNING clause.
func TestUnifiedQuery_NoReturnedRows(t *testing.T) {
	db, _, _ := newStmtTestDB(t, `{"results":[{"last_insert_id":3,"rows_affected":4}]}`)
	//nolint:sqlclosecheck,rowserrcheck // There are no rows.
	_, err := db.QueryContext(t.Context(), "DELETE FROM t RETURNING\na", unifiedQuery{})
	require.EqualError(t, err,
		"rqlite: changes were kept, but the server didn't return the rows of the RETURNING clause")
}

// TestNotUTF8 verifies that text that isn't UTF-8 is an error, and that it isn't sent.
func TestNotUTF8(t *testing.T) {
	db, paths, _ := newStmtTestDB(t, `{"results":[{}]}`)
	_, err := db.ExecContext(t.Context(), "INSERT INTO t VALUES ('\xe9')")
	require.EqualError(t, err, "rqlite: SQL is not valid UTF-8")
	_, err = db.ExecContext(t.Context(), "INSERT INTO t VALUES (?)", "\xe9")
	require.ErrorContains(t, err, "rqlite: text value is not valid UTF-8")
	_, err = writeAtomic(t.Context(), db, gorqlite.ParameterizedStatement{Query: "DROP TABLE \"\xe9\""})
	require.EqualError(t, err, "rqlite: SQL is not valid UTF-8")
	require.Empty(t, *paths)

	_, err = db.ExecContext(t.Context(), "INSERT INTO t VALUES ('é', ?)", []byte("\xe9"))
	require.NoError(t, err)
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
// for the request, and not for the statement.
func TestStmtExec_RequestError(t *testing.T) {
	db, _, _ := newStmtTestDB(t, `{"results":[],"error":"FOREIGN KEY constraint failed"}`)
	_, err := db.ExecContext(t.Context(), "INSERT INTO t VALUES (1)")
	require.EqualError(t, err, "FOREIGN KEY constraint failed")

	// A statement that changes nothing has a result.
	db, _, _ = newStmtTestDB(t, `{"results":[{}]}`)
	_, err = db.ExecContext(t.Context(), "CREATE TABLE t(a)")
	require.NoError(t, err)
}

// TestScript_classify_QueryArgs verifies which statements need the /db/request endpoint if
// they're not in a script. A plain query doesn't, because it would need more permissions.
func TestScript_classify_QueryArgs(t *testing.T) {
	for stmt, want := range map[string]bool{
		"SELECT 1":                      false,
		"WITH a AS (SELECT 1) SELECT 1": false,
		"EXPLAIN DELETE FROM t":         false,
		"DELETE FROM t RETURNING a":     true,
		"PRAGMA user_version = 1":       true,
	} {
		split, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.SQLite()).Next()
		require.NoError(t, err)
		class, err := (&script{}).classify(split)
		require.NoError(t, err)
		require.True(t, class.Query)
		require.Equal(t, want, class.QueryArgs, stmt)
	}
}
