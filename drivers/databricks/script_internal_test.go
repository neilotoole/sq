package databricks

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

// firstStmt returns the first statement of script.
func firstStmt(t *testing.T, script string) sqlsplit.Stmt {
	t.Helper()
	stmt, err := sqlsplit.New(strings.NewReader(script), sqlsplit.Databricks()).Next()
	require.NoError(t, err, script)
	return stmt
}

func TestClassifyStmt(t *testing.T) {
	query, changes := driver.StmtClass{Query: true}, driver.StmtClass{ChangesRows: true}
	for text, want := range map[string]driver.StmtClass{
		"SELECT 1;":                    query,
		"(SELECT 1);":                  query,
		"FROM t |> WHERE a > 1":        query,
		"VALUES (1)":                   query,
		"SHOW TABLES":                  query,
		"DESCRIBE t":                   query,
		"OPTIMIZE t":                   query,
		"COPY INTO t FROM 'a'":         query,
		"CALL p()":                     query,
		"EXECUTE IMMEDIATE 'SELECT 1'": query,
		"BEGIN SELECT 1; END;":         query,
		"SET":                          query,
		"SET;":                         query,
		"SET -v":                       query,
		"SET ansi_mode;":               query,
		"SET a.b.c":                    query,
		"SET ansi_mode = true":         {},
		"set var a = 1":                {},
		"SET (a, b) = (SELECT 1, 2)":   {},
		"SET TIME ZONE 'UTC'":          {},
		"SET time zone LOCAL;":         {},
		"SET CATALOG a":                {},
		"INSERT INTO t VALUES (1)":     changes,
		"WITH a AS (SELECT 1) INSERT INTO t SELECT 1":            changes,
		"UPDATE t SET a = 1":                                     changes,
		"DELETE FROM t":                                          changes,
		"MERGE INTO t USING u ON a = b WHEN MATCHED THEN DELETE": changes,
		"TRUNCATE TABLE t":                                       {},
		"CREATE TABLE t AS SELECT 1":                             {},
		"USE SCHEMA a":                                           {},
		"DECLARE a INT":                                          {},
		"BEGIN TRANSACTION":                                      {},
		"COMMIT":                                                 {},
	} {
		got, err := classifyStmt(firstStmt(t, text))
		require.NoError(t, err, text)
		require.Equal(t, want, got, text)
	}

	for _, verb := range []string{"PUT", "GET", "REMOVE"} {
		_, err := classifyStmt(firstStmt(t, strings.ToLower(verb)+" '/Volumes/a/b/c/d'"))
		require.EqualError(t, err, verb+" is not supported")
	}
}

func TestScriptTx(t *testing.T) {
	for script, want := range map[string]bool{
		"SELECT 1":                                                         false,
		"BEGIN TRANSACTION":                                                true,
		"begin work; SELECT 1":                                             true,
		"BEGIN TRANSACTION; SELECT 1; COMMIT":                              false,
		"BEGIN TRANSACTION; ROLLBACK;":                                     false,
		"BEGIN TRANSACTION; COMMIT; BEGIN WORK;":                           true,
		"BEGIN SELECT 1; END":                                              false,
		"BEGIN ATOMIC SELECT 1; END":                                       false,
		"SET AUTOCOMMIT = FALSE":                                           false,
		"SET AUTOCOMMIT = FALSE; SET AUTOCOMMIT":                           false,
		"set autocommit=false; SELECT 1":                                   true,
		"SET AUTOCOMMIT = FALSE; BEGIN SELECT 1; END":                      true,
		"SET AUTOCOMMIT = FALSE; SET a = 1":                                true,
		"SET AUTOCOMMIT = FALSE; EXECUTE IMMEDIATE a":                      true,
		"SET AUTOCOMMIT = FALSE; SELECT 1; COMMIT":                         false,
		"SET AUTOCOMMIT = FALSE; SELECT 1; COMMIT; SELECT 2":               true,
		"SET AUTOCOMMIT = FALSE; COMMIT; SET AUTOCOMMIT = TRUE; SELECT 1;": false,
		"EXECUTE IMMEDIATE 'BEGIN TRANSACTION'":                            true,
		"EXECUTE IMMEDIATE r'BEGIN WORK;'; EXECUTE IMMEDIATE 'COMMIT'":     false,
		"EXECUTE IMMEDIATE 'BEGIN' || ' TRANSACTION'":                      false,
		"EXECUTE IMMEDIATE ''":                                             false,
	} {
		var tx scriptTx
		sp := sqlsplit.New(strings.NewReader(script), sqlsplit.Databricks())
		for {
			stmt, err := sp.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err, script)
			require.NoError(t, tx.track(stmt), script)
		}
		require.Equal(t, want, tx.open, script)
	}
}

func TestScriptErrLine(t *testing.T) {
	stmt := sqlsplit.Stmt{Text: "BEGIN\n  SELECT 1;\n  SELECT a;\nEND;", Line: 10}
	for msg, want := range map[string]int{
		"[UNRESOLVED_COLUMN] No `a`. SQLSTATE: 42703; line 3 pos 9":       12,
		"[PARSE_SYNTAX_ERROR] SQLSTATE: 42601 (line 3, pos 11) == SQL ==": 12,
		"not valid. == SQL (line 1, position 1) ==":                       10,
		"(line 4, pos 0)":                       13,
		"(line 5, pos 0)":                       0,
		"(line 0, pos 0)":                       0,
		"(line 99999999999999999999, pos 0)":    0,
		"[USER_RAISED_EXCEPTION] line 3, pos 1": 0,
		"canceled":                              0,
	} {
		require.Equal(t, want, scriptErrLine(stmt, errors.New(msg)), msg)
	}
}

// resultConn is a sqldriver.Conn whose QueryContext returns itself, as rows that have a
// column with the given name and type.
type resultConn struct {
	sqldriver.Conn
	name, typ string
	vals      []string
	err       error
	closed    int
}

func (c *resultConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return c, nil
}
func (c *resultConn) Columns() []string                     { return []string{c.name} }
func (c *resultConn) ColumnTypeDatabaseTypeName(int) string { return c.typ }
func (c *resultConn) Close() error                          { c.closed++; return nil }
func (c *resultConn) Connect(context.Context) (sqldriver.Conn, error) {
	return &scrubConn{impl: c}, nil
}
func (c *resultConn) Driver() sqldriver.Driver { return nil }

func (c *resultConn) Next(dest []sqldriver.Value) error {
	if len(c.vals) == 0 {
		if c.err != nil {
			return c.err
		}
		return io.EOF
	}
	dest[0], c.vals = c.vals[0], c.vals[1:]
	return nil
}

// TestScript_EmptyResult verifies that a statement such as a block has no result if it
// returns only the column that the warehouse makes up, and that rows aren't lost if it's
// a query that named its column that way.
func TestScript_EmptyResult(t *testing.T) {
	testCases := []struct {
		stmt     string
		conn     resultConn
		wantCols int
	}{
		{"BEGIN END", resultConn{name: "Result", typ: "STRING"}, 0},
		{"CALL p()", resultConn{name: "Result", typ: "STRING"}, 0},
		{"BEGIN SELECT 'a' AS Result; END", resultConn{name: "Result", typ: "STRING", vals: []string{"a", "b"}}, 1},
		{"BEGIN SELECT 'a' AS a; END", resultConn{name: "a", typ: "STRING"}, 1},
		{"BEGIN SELECT 1 AS Result; END", resultConn{name: "Result", typ: "INT"}, 1},
		{"SELECT 'a' AS Result WHERE false", resultConn{name: "Result", typ: "STRING"}, 1},
		{"(SELECT 'a' AS Result WHERE false)", resultConn{name: "Result", typ: "STRING"}, 1},
	}
	for _, tc := range testCases {
		t.Run(tc.stmt, func(t *testing.T) {
			ctx := t.Context()
			db := sql.OpenDB(&tc.conn)
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			s := &script{}
			_, err = s.start(conn)
			require.NoError(t, err)
			_, err = s.classify(firstStmt(t, tc.stmt))
			require.NoError(t, err)

			want := tc.conn.vals
			rows, err := conn.QueryContext(ctx, tc.stmt)
			require.NoError(t, err)
			cols, err := rows.Columns()
			require.NoError(t, err)
			require.Len(t, cols, tc.wantCols)
			var got []string
			for rows.Next() {
				var val string
				require.NoError(t, rows.Scan(&val))
				got = append(got, val)
			}
			require.NoError(t, rows.Err())
			require.NoError(t, rows.Close())
			require.Equal(t, want, got)
			require.Equal(t, 1, tc.conn.closed)
		})
	}

	t.Run("error", func(t *testing.T) {
		impl := &resultConn{name: "Result", typ: "STRING", err: errors.New("huzzah")}
		c := &scrubConn{impl: impl, dropEmptyResult: true}
		_, err := c.QueryContext(t.Context(), "CALL p()", nil)
		require.EqualError(t, err, "huzzah")
		require.Equal(t, 1, impl.closed)
	})
}
