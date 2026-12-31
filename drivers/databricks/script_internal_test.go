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
	alone := driver.StmtClass{QueryAlone: true}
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
		"SET ansi_mode = true":         alone,
		"set var a = 1":                alone,
		"SET (a, b) = (SELECT 1, 2)":   alone,
		"SET TIME ZONE 'UTC'":          alone,
		"SET time zone LOCAL;":         alone,
		"SET CATALOG a":                alone,
		"INSERT INTO t VALUES (1)":     changes,
		"WITH a AS (SELECT 1) INSERT INTO t SELECT 1":              changes,
		"UPDATE t SET a = 1":                                       changes,
		"DELETE FROM t":                                            changes,
		"MERGE INTO t USING u ON a = b WHEN MATCHED THEN DELETE":   changes,
		"TRUNCATE TABLE t":                                         {},
		"CREATE TABLE t AS SELECT 1":                               {},
		"USE SCHEMA a":                                             {},
		"DECLARE a INT":                                            {},
		"BEGIN TRANSACTION":                                        {},
		"COMMIT":                                                   {},
		"BEGIN INSERT INTO t VALUES (1); END":                      {},
		"BEGIN (SELECT 1); END":                                    query,
		"EXECUTE IMMEDIATE 'INSERT INTO t VALUES (1)'":             changes,
		"EXECUTE IMMEDIATE 'DELETE FROM' ' t WHERE a = ?' USING 1": changes,
		"EXECUTE IMMEDIATE 'SET a = 1'":                            alone,
		"EXECUTE IMMEDIATE 'BEGIN TRANSACTION'":                    {},
		"EXECUTE IMMEDIATE 'INSERT INTO t ' || a":                  query,
		"EXECUTE IMMEDIATE a":                                      query,
		"EXECUTE IMMEDIATE ''":                                     query,
	} {
		got, err := classifyStmt(firstStmt(t, text))
		require.NoError(t, err, text)
		require.Equal(t, want, got, text)
	}

	for _, verb := range []string{"PUT", "GET", "REMOVE"} {
		_, err := classifyStmt(firstStmt(t, strings.ToLower(verb)+" '/Volumes/a/b/c/d'"))
		require.EqualError(t, err, verb+" is not supported")
		require.True(t, sqlsplit.IsClientDataError(err))
	}
}

func TestTxOpen(t *testing.T) {
	for _, tc := range []struct {
		err      string
		want     bool
		wantErrs bool
	}{
		{err: "", want: false},
		{err: "ERROR_STATE: [AUTOCOMMIT_SET_DURING_ACTIVE_TRANSACTION] Changing AUTOCOMMIT", want: true},
		{err: "ERROR_STATE: [AUTOCOMMIT_SET_TRUE_DURING_AUTOCOMMIT_TRANSACTION] SET AUTOCOMMIT=TRUE", want: true},
		{err: "connection refused", wantErrs: true},
	} {
		impl := &resultConn{}
		if tc.err != "" {
			impl.err = errors.New(tc.err)
		}
		conn, err := sql.OpenDB(impl).Conn(t.Context())
		require.NoError(t, err)
		got, err := txOpen(t.Context(), conn)
		require.Equal(t, tc.wantErrs, err != nil, tc.err)
		require.Equal(t, tc.want, got, tc.err)
		require.Equal(t, []string{"SET AUTOCOMMIT = TRUE"}, impl.execs)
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

	// The position can be in a view, a procedure or an executed string.
	view := "[DIVIDE_BY_ZERO] SQLSTATE: 22012 == SQL of VIEW a.b.c (line 3, position 1) =="
	require.Zero(t, scriptErrLine(stmt, errors.New(view)))
	require.Equal(t, 11, scriptErrLine(stmt, errors.New(view+"\n1/0\n== SQL (line 2, position 1) ==")))
	for _, text := range []string{"CALL p(\n1\n);", "BEGIN\nCALL p();\nEND;", "EXECUTE IMMEDIATE\n'SELECT a';", ""} {
		require.Zero(t, scriptErrLine(sqlsplit.Stmt{Text: text, Line: 10}, errors.New("(line 2, pos 0)")), text)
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
	execs     []string
}

func (c *resultConn) ExecContext(_ context.Context, stmt string, _ []sqldriver.NamedValue) (sqldriver.Result, error) {
	c.execs = append(c.execs, stmt)
	return sqldriver.RowsAffected(0), c.err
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
		{"BEGIN IF a THEN SELECT 1; END IF; END", resultConn{name: "Result", typ: "STRING"}, 0},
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
