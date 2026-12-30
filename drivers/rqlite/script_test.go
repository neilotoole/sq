package rqlite_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	rand "math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/rqlite/gorqlite"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// scriptTest runs scripts that have one table, named tbl.
type scriptTest struct {
	th    *testh.Helper
	grip  driver.Grip
	tbl   string // The name that replaces tbl.
	sinks []*testh.RecordSink
}

func newScriptTest(t *testing.T) *scriptTest {
	t.Helper()
	th, _, _, grip, db := testh.NewWith(t, sakila.RQ)
	st := &scriptTest{th: th, grip: grip, tbl: stringz.UniqTableName("script")}
	t.Cleanup(func() {
		ctx := context.WithoutCancel(th.Context)
		require.NoError(t, grip.SQLDriver().DropTable(ctx, db, tablefq.New(st.tbl), true))
	})
	return st
}

// exec runs script, and collects the results in st.sinks.
func (st *scriptTest) exec(ctx context.Context, script string) (libsq.ScriptResult, error) {
	script = strings.ReplaceAll(script, "tbl", st.tbl)
	return libsq.ExecScript(ctx, st.grip, strings.NewReader(script), libsq.ScriptOpts{
		Name: "s.sql",
		NewRecordWriter: func(int) (libsq.RecordWriter, error) {
			sink := &testh.RecordSink{}
			st.sinks = append(st.sinks, sink)
			return output.NewRecordWriterAdapter(ctx, sink), nil
		},
	})
}

func (st *scriptTest) rowCount(t *testing.T) (n int) {
	t.Helper()
	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(st.th.Context, "SELECT count(*) FROM "+st.tbl).Scan(&n))
	return n
}

func TestExecScript(t *testing.T) {
	t.Parallel()

	const create = "CREATE TABLE tbl(a INTEGER PRIMARY KEY, b TEXT);\n"
	const insert = "INSERT INTO tbl VALUES (1, 'x;'), (2, 'y');\n"
	testCases := []struct {
		name         string
		script       string
		wantStmts    int
		wantAffected int64
		wantRows     int      // The number of rows that tbl has after the script.
		wantResults  []string // The rows of each result.
	}{
		{"insert", insert, 2, 2, 2, nil},
		{"insert_long", "INSERT INTO tbl VALUES (1, '" + strings.Repeat("a;", 1_000_000) + "');", 2, 1, 1, nil},
		{"read_own_write", insert + "SELECT b FROM tbl ORDER BY a;", 3, 2, 2, []string{"[[x;] [y]]"}},
		{
			// rqlite before v10.9.1 reports the INSERT's count for the statements
			// after it that don't change any rows.
			"affected", insert + "CREATE INDEX tbl_b ON tbl(b); ANALYZE tbl; REINDEX tbl; SELECT 1;\n" +
				"UPDATE tbl SET b = 'z' WHERE a = 9; DELETE FROM tbl WHERE a = 1; DROP INDEX tbl_b;",
			9, 3, 1,
			[]string{"[[1]]"},
		},
		{
			"returning", insert + "UPDATE tbl SET b = 'z' RETURNING a, b;\n" +
				"DELETE FROM tbl WHERE a = 9 RETURNING a; DELETE FROM tbl WHERE a = 1 RETURNING b;",
			5, 5, 1,
			[]string{"[[1 z] [2 z]]", "[]", "[[z]]"},
		},
		{
			"with", "WITH q AS (SELECT 'w' AS b) INSERT INTO tbl(b) SELECT b FROM q;\n" +
				"WITH q AS (SELECT 5 AS n) SELECT n FROM q; WITH q AS (SELECT 'v' AS b) INSERT INTO tbl(b) SELECT b FROM q\n" +
				"RETURNING b;",
			4, 2, 2,
			[]string{"[[5]]", "[[v]]"},
		},
		{
			"trigger", "CREATE TRIGGER tbl_tr AFTER DELETE ON tbl BEGIN\n  INSERT INTO tbl(b) VALUES ('t;');\n" +
				"  UPDATE tbl SET b = CASE b WHEN 'y' THEN 'z' ELSE b END;\nEND;\n" + insert +
				"DELETE FROM tbl WHERE a = 1; SELECT b FROM tbl ORDER BY a;",
			5, 3, 2,
			[]string{"[[z] [t;]]"},
		},
		{
			// Without the /db/request endpoint, a statement can't read a temporary table.
			"temp", "CREATE TEMP TABLE tbl_tmp AS SELECT 5 AS n; SELECT n FROM tbl_tmp; DROP TABLE tbl_tmp;", 4, 0, 0,
			[]string{"[[5]]"},
		},
		{
			// The second returns no columns, so it has no result.
			"pragma", "PRAGMA table_info(tbl); PRAGMA foreign_keys = OFF; PRAGMA foreign_key_check(tbl);", 4, 0, 0,
			[]string{"[[0 a INTEGER 0 <nil> 1] [1 b TEXT 0 <nil> 0]]", "[]"},
		},
		{
			// Queries run where the writes do. So do settings such as PRAGMA
			// case_sensitive_like, but a test of those would change the server.
			"temp_shadows", insert + "CREATE TEMP TABLE tbl(a, b); INSERT INTO tbl VALUES (5, 'temp');\n" +
				"SELECT b FROM tbl; DROP TABLE temp.tbl; SELECT b FROM tbl ORDER BY a;",
			7, 3, 2,
			[]string{"[[temp]]", "[[x;] [y]]"},
		},
		{"queries", "VALUES (1), (2); ;; VACUUM; SELECT 3 AS n -- ;", 4, 0, 0, []string{"[[1] [2]]", "[[3]]"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.NoError(t, err)
			require.Equal(t, tc.wantStmts, got.Stmts)
			require.Equal(t, tc.wantAffected, got.Affected)
			require.Equal(t, tc.wantRows, st.rowCount(t))

			var results []string
			for _, sink := range st.sinks {
				rows := make([][]any, len(sink.Recs))
				for i, rec := range sink.Recs {
					rows[i] = rec
				}
				results = append(results, fmt.Sprint(rows))
			}
			require.Equal(t, tc.wantResults, results)
			require.Equal(t, len(tc.wantResults), got.Results)
		})
	}
}

func TestExecScript_Error(t *testing.T) {
	t.Parallel()

	const create = "CREATE TABLE tbl(a INTEGER PRIMARY KEY);\n"
	const noTx = " is not supported: rqlite runs each statement in its own transaction"
	testCases := []struct {
		name        string
		script      string
		want        string // The start of the error.
		wantErr     string // More of the error.
		wantRows    int    // The number of rows that tbl has after the script.
		wantResults int
	}{
		{
			"stmt", "INSERT INTO tbl VALUES (1);\n/* a;\n*/ INSERT INTO tbl\nVALUES (1);\nDROP TABLE tbl;",
			"s.sql:4: statement 3 failed (2 completed): ", "UNIQUE constraint failed", 1, 0,
		},
		{
			"returning", "INSERT INTO tbl VALUES (1);\nINSERT INTO tbl VALUES (2), (1) RETURNING a;",
			"s.sql:3: statement 3 failed (2 completed): ", "UNIQUE constraint failed", 1, 0,
		},
		{
			"query", "SELECT 1;\n\nSELECT nope FROM tbl;",
			"s.sql:4: statement 3 failed (2 completed): ", "no such column: nope", 0, 1,
		},
		{"syntax", "(SELECT 1);", "s.sql:2: statement 2 failed (1 completed): ", "syntax error", 0, 0},
		{
			"pragma", "PRAGMA journal_mode = DELETE;",
			"s.sql:2: statement 2 failed (1 completed): ", "disallowed pragma", 0, 0,
		},
		{
			"not_utf8", "INSERT INTO tbl VALUES ('\xe9');",
			"s.sql:2: statement 2 failed (1 completed): ", "not valid UTF-8", 0, 0,
		},
		{"attach", "ATTACH ':memory:' AS m;", "s.sql:2: statement 2 failed (1 completed): ", "not authorized", 0, 0},
		{
			"begin", "INSERT INTO tbl VALUES (1);\nBEGIN IMMEDIATE;\nINSERT INTO tbl VALUES (2);\nCOMMIT;",
			"s.sql:3: statement 3 failed (2 completed): BEGIN" + noTx, "", 1, 0,
		},
		{"savepoint", "savepoint a;", "s.sql:2: statement 2 failed (1 completed): SAVEPOINT" + noTx, "", 0, 0},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.Error(t, err)
			require.True(t, strings.HasPrefix(err.Error(), tc.want), "got: %s", err)
			require.ErrorContains(t, err, tc.wantErr)
			require.Equal(t, tc.wantRows, st.rowCount(t))
			require.Equal(t, tc.wantResults, got.Results)
		})
	}
}

// TestExecScript_ReturningLost verifies that it's an error if the server makes a
// statement's changes but doesn't return the rows of its RETURNING clause. SQLite
// can read 1_000, but the parser that rqlite uses before v10.11.2 can't. Later
// versions return the rows.
func TestExecScript_ReturningLost(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	_, err := st.exec(st.th.Context, "CREATE TABLE tbl(a);\nINSERT INTO tbl VALUES (1_000) RETURNING a;")
	require.Equal(t, 1, st.rowCount(t))
	if err == nil {
		require.Len(t, st.sinks, 1)
		require.Equal(t, "[[1000]]", fmt.Sprint(st.sinks[0].Recs))
		return
	}
	require.ErrorContains(t, err, "s.sql:2: statement 2 failed (1 completed): ")
	require.ErrorContains(t, err, "changes were kept, but the server didn't return the rows")
}

// TestExecScript_Cancel verifies that sq stops waiting for a statement promptly
// when the script is canceled.
func TestExecScript_Cancel(t *testing.T) {
	t.Parallel()

	const slowQuery = "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < 20000000) " +
		"SELECT max(n) FROM c;"
	for name, script := range map[string]string{
		"query": slowQuery,
		"exec":  "CREATE TABLE tbl AS " + slowQuery,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			ctx, cancel := context.WithCancel(st.th.Context)
			time.AfterFunc(500*time.Millisecond, cancel)
			_, err := st.exec(ctx, script)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

// TestSplitter_MatchesRqlite makes random statements, and joins those that rqlite
// can run into scripts. It verifies that the splitter returns the same statements.
func TestSplitter_MatchesRqlite(t *testing.T) {
	t.Parallel()

	th, _, _, _, db := testh.NewWith(t, sakila.RQ)

	// Any of the noise can make the statement invalid, or put what follows it in
	// quotes or in a comment. The rest is always valid.
	noise := []string{
		"'", `\`, `\'`, `"`, "`", "[", "]", "(", ")", "-", "--", "#", "/*", "*/", "/", "*", "$", "$$", "$a", "$a::b(;",
		"@", ":", "?", "x", "e", "\r", "\n", "é", "\u00a0", "\ufeff", ";",
	}
	values := []string{
		"1", "'a;b'", "';'';'", `'a\'`, `'"'`, "'--'", "'/*'", "'*/'", "x'3b'", `1 AS "a;"";"`, "1 AS `a;``;`", "1 AS [a;'b]",
		"1 AS 'a;'", "1 AS é", "1 AS a$b$", "5-1", "1--;\n+1", "1/*;*/+1", "(1)", "(SELECT ';')", "4/2", "1.5e3", "random()",
		"CASE 1 WHEN 1 THEN ';' END", "date('now')", "'a' || ';'",
	}
	gaps := []string{
		" ", "\n", "\r", "\f", "\t", " -- a;\n", " -- ';\r;\n", " --;\n", "/* a; ' */", "/**/", "/***/", "/* /* ; */",
	}
	ends := []string{";", ";", ";\n", ";;", "; -- a;\n", ";/* ; */", "; ;\n"}
	rnd := rand.New(rand.NewPCG(430, 5))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }

	const numStmts = 3000
	stmts := make([]string, numStmts)
	sent := make([]string, numStmts)
	for i := range stmts {
		var sb strings.Builder
		sb.WriteString("SELECT" + pick(gaps) + pick(values))
		for range rnd.IntN(4) {
			if rnd.IntN(4) == 0 {
				sb.WriteString(pick(noise))
			}
			sb.WriteString(pick(gaps) + "," + pick(gaps) + pick(values))
		}
		stmts[i] = sb.String()
		// SQLite accepts a comment that doesn't end. The added column isn't returned
		// if it's in one, or in quotes.
		sent[i] = stmts[i] + "\n, 1 AS last_col"
	}

	// Send them in one request, which returns a result for each.
	var valid []string
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	require.NoError(t, conn.Raw(func(driverConn any) error {
		rq, ok := driverConn.(interface {
			QueryContext(ctx context.Context, stmts []string) ([]gorqlite.QueryResult, error)
		})
		require.True(t, ok)
		results, err := rq.QueryContext(th.Context, sent)
		var stmtErrs gorqlite.StatementErrors
		require.ErrorAs(t, err, &stmtErrs)
		require.Len(t, results, numStmts)
		for i, res := range results {
			if cols := res.Columns(); res.Err == nil && cols[len(cols)-1] == "last_col" {
				valid = append(valid, stmts[i])
			}
		}
		return nil
	}))
	t.Logf("%d of %d statements are valid", len(valid), numStmts)
	require.Greater(t, len(valid), numStmts/2)

	for want := valid; len(want) > 0; {
		n := min(len(want), 1+rnd.IntN(4))
		var script strings.Builder
		for _, stmt := range want[:n] {
			script.WriteString(stmt + "\n" + pick(ends))
		}
		sp := sqlsplit.New(strings.NewReader(script.String()), sqlsplit.SQLite())
		for _, stmt := range want[:n] {
			got, err := sp.Next()
			require.NoError(t, err, "%q", script.String())
			require.Equal(t, stmt+"\n;", got.Text, "%q", script.String())
		}
		_, err := sp.Next()
		require.True(t, errors.Is(err, io.EOF), "%q", script.String())
		want = want[n:]
	}
}

// TestExecStmt tests statements that run by themselves, and not in a script.
func TestExecStmt(t *testing.T) {
	st := newScriptTest(t)
	for _, tc := range []struct {
		stmt     string
		affected int64
		wantRecs []int // The number of records in each result.
	}{
		{"CREATE TABLE tbl(a INT)", 0, nil},
		{"INSERT INTO tbl VALUES (1), (2)", 2, nil},
		{"DELETE FROM tbl WHERE a = 1 RETURNING a", 1, []int{1}},
		{"SELECT a FROM tbl", 0, []int{1}},
		{"PRAGMA table_info(tbl)", 0, []int{1}},
		{"PRAGMA defer_foreign_keys = OFF", 0, nil},
	} {
		got, sinks, err := st.th.ExecStmt(st.grip, strings.ReplaceAll(tc.stmt, "tbl", st.tbl))
		require.NoError(t, err, tc.stmt)
		require.Equal(t, libsq.StmtResult{Results: len(tc.wantRecs), Affected: tc.affected}, got, tc.stmt)
		var recs []int
		for _, sink := range sinks {
			recs = append(recs, len(sink.Recs))
		}
		require.Equal(t, tc.wantRecs, recs, tc.stmt)
	}
	require.Equal(t, 1, st.rowCount(t))
}
