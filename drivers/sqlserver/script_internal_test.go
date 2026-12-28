package sqlserver

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

func TestScriptErrLine(t *testing.T) {
	const script = "SELECT 1\nGO\n\n-- a\nSELECT 2\nSELECT 'caf\xe9'\n"
	sp := sqlsplit.New(strings.NewReader(script), sqlsplit.SQLServer())
	_, err := sp.Next()
	require.NoError(t, err)
	stmt, err := sp.Next()
	require.NoError(t, err)
	require.Equal(t, 5, stmt.Line)

	batchErr := func(errs ...mssql.Error) error { return errw(&batchError{errs: errs}) }
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"first_line", batchErr(mssql.Error{LineNo: 1}), 3},
		{"later_line", batchErr(mssql.Error{LineNo: 3}), 5},
		{"first_error", batchErr(mssql.Error{LineNo: 4}, mssql.Error{LineNo: 3}), 6},
		{"no_line", batchErr(mssql.Error{}), 0},
		{"in_procedure", batchErr(mssql.Error{LineNo: 3, ProcName: "p"}), 0},
		{"beyond_batch", batchErr(mssql.Error{LineNo: 9}), 0},
		{"not_from_server", errors.New("a"), 0},
		{"not_utf8", errNotUTF8, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, scriptErrLine(stmt, tc.err))
		})
	}
}

// TestScriptErrLine_Batch verifies which batches an error's line is trusted for.
func TestScriptErrLine_Batch(t *testing.T) {
	for _, tc := range []struct {
		batch string // The error is on its second line.
		proc  string // The error's ProcName.
		known bool
	}{
		{"SELECT 1", "", true},
		{"SELECT 1", "p", false},
		{"/* EXEC */ SELECT 'EXEC', [EXEC] -- EXEC", "", true},
		{"(SELECT 1)", "", true},
		{";THROW 50001, 'a', 1", "", true},
		{"EXECUTE AS USER = 'a'; REVERT", "", true},
		{"GRANT SELECT, EXECUTE, UPDATE TO a; GRANT EXECUTE ON p TO a; DENY EXECUTE TO b", "", true},

		// These can run SQL that has its own line numbers.
		{"EXEC('SELECT 1')", "", false},
		{"SELECT 1; exec sp_executesql N'SELECT 1'", "", false},
		{"INSERT INTO t EXECUTE p", "", false},
		{"EXEC", "", false},
		{"sp_executesql N'SELECT 1'", "", false},
		{"[dbo].p", "", false},
		{"#p", "", false},
		{"SELECT 1 LINENO 7", "", false},

		// These define something, and don't run anything.
		{"CREATE PROCEDURE p AS EXEC q", "p", true},
		{"CREATE PROCEDURE p AS EXEC q", "", true},
		{"CREATE PROCEDURE p AS EXEC q", "q", false},
		{";/* a */ create or alter proc dbo.P @a INT AS SELECT 1", "p", true},
		{"ALTER FUNCTION a.b.[my ]]f](@a INT) RETURNS INT AS", "my ]f", true},
		{`CREATE TRIGGER "a""b" ON t AFTER INSERT AS`, `a"b`, true},
		{"CREATE VIEW v(a) AS SELECT 1", "v", true},
		{"CREATE PROC ##a#b;2 AS SELECT 1", "##a#b", true},
		{"CREATE PROC", "", true},
		{"CREATE TABLE p (a INT)", "p", false},
		{"SELECT 1; CREATE PROC p AS", "p", false},
	} {
		t.Run(tc.batch+" "+tc.proc, func(t *testing.T) {
			stmt := sqlsplit.Stmt{Text: "-- a\n" + tc.batch, Line: 7, TextLine: 6}
			want := 0
			if tc.known {
				want = 7
			}
			require.Equal(t, want, scriptErrLine(stmt, mssql.Error{LineNo: 2, ProcName: tc.proc}))
		})
	}
}

func TestStartsWithOutput(t *testing.T) {
	for batch, want := range map[string]bool{
		"INSERT INTO t OUTPUT inserted.a VALUES (1)":                                           true,
		"INSERT INTO t OUTPUT inserted.a DEFAULT VALUES":                                       true,
		"insert t (a) output inserted.a select 1":                                              true,
		"INSERT INTO t WITH (TABLOCK) (a) OUTPUT inserted.a SELECT 1 AS b INTO #u":             true,
		"INSERT INTO t OUTPUT inserted.a INTO #u OUTPUT inserted.a VALUES (1)":                 true,
		"UPDATE t SET a = 1 OUTPUT deleted.a, inserted.a WHERE a = 2":                          true,
		"UPDATE t SET a = b.x OUTPUT deleted.a FROM t JOIN b ON 1 = 1":                         true,
		"DELETE FROM t OUTPUT deleted.a":                                                       true,
		"DELETE t OUTPUT deleted.a\nINSERT INTO u VALUES (1)":                                  true,
		"MERGE t USING u ON a = b WHEN MATCHED THEN UPDATE SET a = 1 OUTPUT $action;":          true,
		";WITH a AS (SELECT 1 AS b), c (d) AS (SELECT 2) INSERT INTO t OUTPUT 1 AS x SELECT 1": true,
		"INSERT INTO t VALUES (1)":                                                             false,
		"INSERT INTO t (output) VALUES (1)":                                                    false,
		"INSERT INTO t OUTPUT inserted.a INTO #u VALUES (1)":                                   false,
		"INSERT INTO t OUTPUT inserted.a INTO #u SELECT 1":                                     false,
		"INSERT INTO output VALUES (1)":                                                        false,
		"UPDATE t SET output = 1, a = t.output":                                                false,
		"UPDATE t SET a = 1\nSET NOCOUNT OFF\nINSERT INTO t OUTPUT inserted.a VALUES (1)":      false,
		"DELETE FROM output":                                                                 false,
		"DELETE FROM t\nDELETE FROM t OUTPUT deleted.a":                                      false,
		"DELETE FROM t WHERE a = 1; DELETE FROM t OUTPUT deleted.a":                          false,
		"INSERT INTO t VALUES ((1))\nINSERT INTO t OUTPUT inserted.a VALUES (1)":             false,
		"MERGE t USING u ON a = b WHEN MATCHED THEN DELETE OUTPUT $action INTO #u; DELETE t": false,
		"MERGE t USING u ON a = b WHEN MATCHED THEN DELETE; DELETE FROM t OUTPUT deleted.a":  false,
		"INSERT INTO t SELECT a FROM (DELETE FROM u OUTPUT deleted.a) x":                     false,
		"WITH a AS (SELECT 1 AS b) SELECT * FROM a; DELETE FROM t OUTPUT deleted.a":          false,
		"SELECT 1; INSERT INTO t OUTPUT inserted.a VALUES (1)":                               false,
		"DECLARE @a INT; INSERT INTO t OUTPUT inserted.a VALUES (1)":                         false,
		"": false,
	} {
		t.Run(batch, func(t *testing.T) {
			require.Equal(t, want, startsWithOutput(batchTokens(batch)))
		})
	}
}

func TestAsBatch(t *testing.T) {
	for _, batch := range []string{"RETURN", "RETURN/**/", "#p"} {
		require.Equal(t, batch+"\n", asBatch(batch))
	}
	// A batch can define a procedure, so its text matters.
	for _, batch := range []string{"RETURN\n", "CREATE VIEW v AS SELECT 1 AS a"} {
		require.Equal(t, batch, asBatch(batch))
	}
}

func TestBatchError(t *testing.T) {
	first := mssql.Error{Number: 208, Message: "a"}
	second := mssql.Error{Number: 50000, Message: "b", ProcName: "dbo.p", LineNo: 7}

	for _, tc := range []struct {
		err  *batchError
		want string
	}{
		{&batchError{errs: []mssql.Error{first}}, "mssql: a (208)"},
		{&batchError{errs: []mssql.Error{first, second}}, "mssql: a (208)\nmssql: b (50000) in dbo.p, line 7"},
		{&batchError{errs: []mssql.Error{first}, more: 1}, "mssql: a (208)\nand 1 more error"},
		{&batchError{errs: []mssql.Error{first}, more: 2, fatal: driver.ErrBadConn}, "mssql: a (208)\nand 2 more errors\n" +
			driver.ErrBadConn.Error()},
	} {
		require.EqualError(t, tc.err, tc.want)
		require.True(t, hasErrCode(tc.err, first.Number))
		require.Equal(t, tc.err.fatal != nil, errors.Is(tc.err, driver.ErrBadConn))
	}
}
