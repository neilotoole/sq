package bigquery_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	rand "math/rand/v2"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/drivers/bigquery"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// execScript runs script against grip, and returns the first value of each result, or
// an empty string if it has no rows.
func execScript(ctx context.Context, grip driver.Grip, script string) (
	res libsq.ScriptResult, results []string, err error,
) {
	var sinks []*testh.RecordSink
	res, err = libsq.ExecScript(ctx, grip, strings.NewReader(script), libsq.ScriptOpts{
		Name: "s.sql",
		NewRecordWriter: func(int) (libsq.RecordWriter, error) {
			sink := &testh.RecordSink{}
			sinks = append(sinks, sink)
			return output.NewRecordWriterAdapter(ctx, sink), nil
		},
	})
	for _, sink := range sinks {
		var first string
		if len(sink.Recs) > 0 {
			first = fmt.Sprint(sink.Recs[0][0])
		}
		results = append(results, first)
	}
	return res, results, err
}

// scriptCase is a test case for execScript.
type scriptCase struct {
	name         string
	script       string
	wantStmts    int
	wantAffected int64
	wantResults  []string
	wantErr      string // The start of the error.
}

func (tc *scriptCase) run(ctx context.Context, t *testing.T, grip driver.Grip, script string) {
	t.Helper()
	res, results, err := execScript(ctx, grip, script)
	if tc.wantErr == "" {
		require.NoError(t, err)
	} else {
		require.Error(t, err)
		require.True(t, strings.HasPrefix(err.Error(), tc.wantErr), "got: %s", err)
	}
	require.Equal(t, tc.wantStmts, res.Stmts)
	require.Equal(t, tc.wantAffected, res.Affected)
	require.Equal(t, tc.wantResults, results)
	require.Equal(t, len(tc.wantResults), res.Results)
}

// TestLive_ExecScript runs scripts that write, each to a table of its own.
func TestLive_ExecScript(t *testing.T) {
	l := newLiveDB(t)
	_, dataset := l.th.BQDataset()

	testCases := []struct {
		scriptCase       // T in the script is the name of the table, and P that of a procedure.
		wantRows   int64 // The number of rows that the table has after the script.
	}{
		{wantRows: 3, scriptCase: scriptCase{
			name: "changes", script: "CREATE TABLE T (a INT64, b STRING);\n" +
				"INSERT INTO T VALUES (1, 'it\\'s;'), (2, r'b\\';'), (3, '''c';'''); -- d;\n" +
				"UPDATE T SET b = 'x' WHERE a > 1; # e;\nDELETE FROM T WHERE a = 3;\n" +
				"MERGE INTO T t USING (SELECT 1 AS a UNION ALL SELECT 9) s ON t.a = s.a\n" +
				"  WHEN MATCHED THEN UPDATE SET b = 'm' WHEN NOT MATCHED THEN INSERT (a, b) VALUES (s.a, 'n');\n" +
				"SELECT COUNT(*) FROM T;",
			wantStmts: 6, wantAffected: 3 + 2 + 1 + 2, wantResults: []string{"3"},
		}},
		{wantRows: 5, scriptCase: scriptCase{
			name: "blocks", script: "CREATE TABLE T (a INT64);\n" +
				"CREATE PROCEDURE P(n INT64) BEGIN\n" +
				"  IF n > 0 THEN INSERT INTO D.T VALUES (n); RETURN; END IF; SELECT CASE WHEN TRUE THEN 'none;' END;\nEND;\n" +
				"CALL P(1); CALL P(0);\nBEGIN INSERT INTO T VALUES (2), (3); BEGIN INSERT INTO T VALUES (4); END; END;\n" +
				"EXECUTE IMMEDIATE 'INSERT INTO T VALUES (5)'; DROP PROCEDURE P;",
			wantStmts: 7, wantAffected: 5, wantResults: []string{"none;"},
		}},
		{wantRows: 2, scriptCase: scriptCase{
			name: "commit", script: "CREATE TABLE T (a INT64);\n" +
				"BEGIN TRANSACTION; INSERT INTO T VALUES (1); INSERT INTO T VALUES (2); COMMIT TRANSACTION;\n" +
				"BEGIN; DELETE FROM T WHERE TRUE; ROLLBACK;",
			wantStmts: 8, wantAffected: 4,
		}},
		{scriptCase: scriptCase{
			// Until its transaction ends, an UPDATE locks the table. An INSERT doesn't.
			name: "not_committed", script: "CREATE TABLE T (a INT64);\n" +
				"BEGIN TRANSACTION; INSERT INTO T VALUES (1); UPDATE T SET a = 2 WHERE TRUE;",
			wantStmts: 4, wantAffected: 2, wantErr: "s.sql: transaction not committed",
		}},
		{wantRows: 1, scriptCase: scriptCase{
			// The source's dataset can't be the default after the SET, even when the session
			// ends.
			name: "dataset_project", script: "CREATE TABLE T (a INT64); INSERT INTO T VALUES (1);\n" +
				"BEGIN TRANSACTION; UPDATE T SET a = 2 WHERE TRUE;\n" +
				"SET @@dataset_project_id = 'bigquery-public-data'; SELECT 3;",
			wantStmts: 6, wantAffected: 2, wantResults: []string{"3"}, wantErr: "s.sql: transaction not committed",
		}},
		{wantRows: 1, scriptCase: scriptCase{
			// BigQuery refuses some of these at first.
			name: "rate_limit", script: "CREATE TABLE T (a INT64); INSERT INTO T VALUES (1);\n" +
				strings.Repeat("ALTER TABLE T SET OPTIONS (description = 'a');\n", 8),
			wantStmts: 10, wantAffected: 1,
		}},
		{scriptCase: scriptCase{
			name: "truncate", script: "CREATE TABLE T (a INT64); INSERT INTO T VALUES (1), (2); TRUNCATE TABLE T;",
			wantStmts: 3, wantAffected: 4,
		}},
		{scriptCase: scriptCase{
			name: "block_begin", script: "CREATE TABLE T (a INT64);\nBEGIN BEGIN TRANSACTION; INSERT INTO T VALUES (1); END;",
			wantStmts: 2, wantAffected: 1, wantErr: "s.sql: transaction not committed",
		}},
		{scriptCase: scriptCase{
			name: "execute_begin", script: "CREATE TABLE T (a INT64);\n" +
				"DECLARE b STRING DEFAULT 'BEGIN TRANSACTION'; EXECUTE IMMEDIATE b; INSERT INTO T VALUES (1);",
			wantStmts: 4, wantAffected: 1, wantErr: "s.sql: transaction not committed",
		}},
		{wantRows: 1, scriptCase: scriptCase{
			name: "block_commit", script: "CREATE TABLE T (a INT64);\n" +
				"BEGIN TRANSACTION; INSERT INTO T VALUES (1); BEGIN COMMIT TRANSACTION; END;",
			wantStmts: 4, wantAffected: 1,
		}},
		{wantRows: 1, scriptCase: scriptCase{
			name: "block_error", script: "CREATE TABLE T (a INT64);\nBEGIN\n  INSERT INTO T VALUES (1);\n  SELECT 1/0;\nEND;",
			wantStmts: 1, wantErr: "s.sql:4: statement 2 failed (1 completed): bigquery: ",
		}},
		{scriptCase: scriptCase{
			name: "procedure_error", script: "CREATE TABLE T (a INT64);\n" +
				"CREATE PROCEDURE P(n INT64) BEGIN\n  SELECT\n  1/n;\nEND;\n\nCALL P(\n  0\n\n);",
			wantStmts: 2, wantErr: "s.sql:7: statement 3 failed (2 completed): bigquery: ",
		}},
		{wantRows: 1, scriptCase: scriptCase{
			name: "error", script: "CREATE TABLE T (a INT64);\nINSERT INTO T VALUES (1);\n\n" +
				"BEGIN\n  SELECT 1;\n  SELECT nope;\nEND;",
			wantStmts: 2, wantAffected: 1, wantErr: "s.sql:6: statement 3 failed (2 completed): bigquery: ",
		}},
	}
	t.Run("scripts", func(t *testing.T) {
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tbl := l.newTable("script_" + tc.name)
				script := regexp.MustCompile(`\b[TPD]\b`).ReplaceAllStringFunc(tc.script, func(s string) string {
					return map[string]string{"T": tbl, "D": dataset, "P": dataset + "." + tbl + "_p"}[s]
				})
				if strings.Contains(tc.script, "PROCEDURE") {
					t.Cleanup(func() {
						_, err := l.db.ExecContext(context.WithoutCancel(l.ctx),
							"DROP PROCEDURE IF EXISTS "+dataset+"."+tbl+"_p")
						require.NoError(t, err)
					})
				}
				tc.run(l.ctx, t, l.grip, script)

				// The script doesn't leave the table locked.
				_, err := l.db.ExecContext(l.ctx, "UPDATE "+tbl+" SET a = 1 WHERE TRUE")
				require.NoError(t, err)
				var n int64
				require.NoError(t, l.db.QueryRowContext(l.ctx, "SELECT COUNT(*) FROM "+tbl).Scan(&n))
				require.Equal(t, tc.wantRows, n)
			})
		}
	})
}

// openSakila returns the grip of the Sakila source, for tests that don't change
// anything in it.
func openSakila(t *testing.T) (*testh.Helper, driver.Grip) {
	t.Helper()
	tu.SkipShort(t, true)
	th := testh.New(t)
	return th, th.Open(th.Source(sakila.BQ))
}

// TestLive_ExecScript_Session runs scripts that only change their session.
func TestLive_ExecScript_Session(t *testing.T) {
	th, grip := openSakila(t)

	testCases := []scriptCase{
		{
			name: "session", script: "SET @@time_zone = 'Asia/Tokyo'; DECLARE a INT64 DEFAULT 5; SET a = a + 1;\n" +
				"CREATE TEMP TABLE script_t AS SELECT 7 AS n; CREATE TEMP FUNCTION f(x INT64) AS (x * 2);\n" +
				"SELECT @@time_zone; SELECT a; SELECT f(n) FROM script_t; INSERT INTO script_t VALUES (1), (2);",
			wantStmts: 9, wantAffected: 2, wantResults: []string{"Asia/Tokyo", "6", "14"},
		},
		{
			// The session of another script isn't used again.
			name: "new_session", script: "SELECT @@time_zone = 'Asia/Tokyo';", wantStmts: 1, wantResults: []string{"false"},
		},
		{
			name: "dataset", script: "SELECT COUNT(*) FROM actor; SET @@dataset_id = 'nope'; SELECT COUNT(*) FROM actor;",
			wantStmts: 2, wantResults: []string{"200"}, wantErr: "s.sql:1: statement 3 failed (2 completed): bigquery: ",
		},
		{
			name: "results", script: "(SELECT 'a'); FROM (SELECT 2 AS a) |> WHERE a > 1; BEGIN SELECT 1; SELECT 'x'; END;\n" +
				"EXECUTE IMMEDIATE 'SELECT \"y;\"'; SELECT 1 AS a FROM (SELECT 1) WHERE FALSE; l: BEGIN SELECT 'z'; END l;",
			wantStmts: 6, wantResults: []string{"a", "2", "x", "y;", "", "z"},
		},
		{
			name: "labels", script: "insert: BEGIN SELECT 1; END; update: LOOP SELECT 2; BREAK; END LOOP update;",
			wantStmts: 2, wantResults: []string{"1", "2"},
		},
		{
			name: "raise", script: "BEGIN\n  SELECT 1;\n  RAISE USING MESSAGE = 'bad row at [1:1]';\nEND;",
			wantErr: "s.sql:3: statement 1 failed (0 completed): bigquery: ",
		},
		{
			name: "no_result", script: "BEGIN END; BEGIN DECLARE a INT64; SET a = 1; END; CREATE TEMP TABLE t (a INT64);\n" +
				"BEGIN SELECT 1; INSERT INTO t VALUES (1); END; ASSERT TRUE;",
			wantStmts: 5, wantAffected: 1,
		},
		{
			name: "error", script: "SELECT 1;\n\nSELECT\n  nope;", wantStmts: 1, wantResults: []string{"1"},
			wantErr: "s.sql:4: statement 2 failed (1 completed): bigquery: ",
		},
		{
			name: "syntax_error", script: "SELECT 1;\nBEGIN\n  SELECT 1 1 1;\nEND;", wantStmts: 1, wantResults: []string{"1"},
			wantErr: "s.sql:3: statement 2 failed (1 completed): bigquery: ",
		},
		{
			name: "return", script: "SELECT 1;\nIF TRUE THEN\n  RETURN;\nEND IF;\nSELECT 2;", wantStmts: 1,
			wantResults: []string{"1"},
			wantErr:     "s.sql:2: statement 2 failed (1 completed): RETURN outside a procedure is not supported",
		},
		{
			name: "aborted", script: "SELECT 1; CALL BQ.ABORT_SESSION();", wantStmts: 2, wantResults: []string{"1"},
		},
	}
	t.Run("scripts", func(t *testing.T) {
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tc.run(th.Context, t, grip, tc.script)
			})
		}
	})
}

// TestLive_ExecScript_Cancel verifies that a script ends promptly when it's canceled.
func TestLive_ExecScript_Cancel(t *testing.T) {
	t.Parallel()
	th, grip := openSakila(t)

	// The number differs in each run, or BigQuery could return a cached result at once. It
	// has one if an earlier run was killed before it could cancel the query.
	slow := fmt.Sprintf("SELECT COUNT(*) + %d FROM UNNEST(GENERATE_ARRAY(1, 200000)) a "+
		"JOIN UNNEST(GENERATE_ARRAY(1, 200000)) b ON MOD(a, 7) = MOD(b, 5)", time.Now().UnixNano())
	for name, script := range map[string]string{
		"query": slow + ";",
		"exec":  "DECLARE a INT64; SET a = (" + slow + ");",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(th.Context)
			defer cancel()
			var canceled atomic.Int64
			time.AfterFunc(3*time.Second, func() {
				canceled.Store(time.Now().UnixMilli())
				cancel()
			})
			_, _, err := execScript(ctx, grip, script)
			require.NotZero(t, canceled.Load(), "the script ended before it was canceled: %v", err)
			require.ErrorIs(t, err, context.Canceled)
			// The limit in main.go is 2 seconds.
			took := time.Since(time.UnixMilli(canceled.Load()))
			t.Logf("ended %s after the cancellation", took)
			require.Less(t, took, 5*time.Second)
		})
	}
}

// dryRunAll calls fn for each of stmts with the error of a dry run, which is free.
func dryRunAll(t *testing.T, th *testh.Helper, db sqlz.DB, stmts []string, fn func(i int, err error)) {
	t.Helper()
	g, ctx := errgroup.WithContext(th.Context)
	g.SetLimit(12)
	for i := range stmts {
		g.Go(func() error {
			err := bigquery.DryRun(ctx, db, stmts[i])
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fn(i, err)
			return nil
		})
	}
	require.NoError(t, g.Wait())
}

// isSyntaxErr returns true if err, from a dry run, means that BigQuery can't parse the
// statement. Other errors, as for a dataset that doesn't exist, don't matter.
func isSyntaxErr(err error) bool {
	return err != nil && regexp.MustCompile(`(?i)syntax error|reserved keyword|may not be used|not allowed`).
		MatchString(err.Error())
}

// TestSplitter_MatchesBigQuery makes random statements, and joins those that BigQuery
// accepts into scripts. It verifies that BigQuery accepts the scripts, and that the
// splitter returns the same statements.
func TestSplitter_MatchesBigQuery(t *testing.T) {
	th, grip := openSakila(t)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	const (
		numQueries = 300
		numBlocks  = 120
	)
	gen := &stmtGen{rnd: rand.New(rand.NewPCG(430, 10))}
	stmts := make([]string, numQueries+numBlocks)
	for i := range stmts {
		if i < numQueries {
			stmts[i] = gen.query()
		} else {
			stmts[i] = gen.blockStmt(3)
		}
	}
	valid := make([]bool, len(stmts))
	dryRunAll(t, th, db, stmts, func(i int, err error) {
		valid[i] = err == nil
		if i >= numQueries && err != nil {
			t.Errorf("%q: %v", stmts[i], err) // Every block is valid.
		}
	})

	var want []string
	for i, stmt := range stmts {
		if valid[i] {
			want = append(want, stmt)
		}
	}
	t.Logf("%d of %d statements are valid", len(want), len(stmts))
	require.Greater(t, len(want), len(stmts)/2)
	gen.rnd.Shuffle(len(want), func(i, j int) { want[i], want[j] = want[j], want[i] })

	ends := []string{";", ";\n", "; -- a;\n", ";/* ; */", "; # a;\r", ";\u3000"}
	var scripts []string
	for len(want) > 0 {
		n := min(len(want), 1+gen.rnd.IntN(4))
		var sb strings.Builder
		for _, stmt := range want[:n] {
			sb.WriteString(stmt + "\n" + gen.pick(ends))
		}
		script := sb.String()
		scripts = append(scripts, script)
		sp := sqlsplit.New(strings.NewReader(script), sqlsplit.BigQuery())
		for _, stmt := range want[:n] {
			got, err := sp.Next()
			require.NoError(t, err, "%q", script)
			require.Equal(t, stmt+"\n;", got.Text, "%q", script)
		}
		_, err := sp.Next()
		require.True(t, errors.Is(err, io.EOF), "%q", script)
		want = want[n:]
	}
	dryRunAll(t, th, db, scripts, func(i int, err error) {
		if err != nil {
			t.Errorf("%q: %v", scripts[i], err)
		}
	})
}

// keywordStmts returns statements that each have a keyword as a name. Not all of them
// are valid.
func keywordStmts() []string {
	keywords := []string{
		"BEGIN", "BREAK", "CALL", "CASE", "COMMIT", "CONTINUE", "CREATE", "DECLARE", "DO", "ELSE", "ELSEIF", "END",
		"ERROR", "EXCEPTION", "EXECUTE", "FOR", "IF", "IMMEDIATE", "ITERATE", "LEAVE", "LOOP", "NOT", "PROCEDURE", "RAISE",
		"REPEAT", "REPLACE", "RETURN", "THEN", "TRANSACTION", "UNTIL", "WHEN", "WHILE",
	}
	const inner = "BEGIN SELECT 1; END;"
	templates := []string{
		// Columns and variables.
		"BEGIN DECLARE K INT64; SET K = 1; SELECT K; SELECT 1 AS K; SELECT 1 K; END;",
		"SELECT CASE WHEN K IS NULL THEN 7 ELSE K END AS a FROM (SELECT 1 AS K);",
		"SELECT CASE K WHEN 1 THEN K END K FROM (SELECT 1 AS K);",
		"BEGIN DECLARE K INT64; IF K = 1 THEN " + inner + " ELSE " + inner + " END IF; END;",
		"BEGIN DECLARE K INT64; IF 1 = K THEN " + inner + " ELSEIF K IS NULL THEN " + inner + " END IF; END;",
		"BEGIN DECLARE K BOOL; IF K THEN " + inner + " END IF; END;",
		"BEGIN DECLARE K BOOL; IF CASE WHEN K THEN K ELSE K END THEN " + inner + " END IF; END;",
		"BEGIN DECLARE K STRUCT<`K` BOOL>; IF K.K THEN " + inner + " END IF; END;",
		"BEGIN DECLARE K STRUCT<`K` BOOL>; WHILE K.K DO " + inner + " END WHILE; END;",
		"BEGIN DECLARE K INT64; CASE K WHEN K THEN " + inner + " ELSE " + inner + " END CASE; END;",
		"BEGIN DECLARE K INT64; WHILE 1 = K DO " + inner + " END WHILE; END;",
		"BEGIN DECLARE K INT64; WHILE K > 1. DO " + inner + " END WHILE; END;",
		"BEGIN DECLARE K BOOL; WHILE K DO " + inner + " END WHILE; END;",
		"BEGIN DECLARE K BOOL; WHILE NOT K AND K DO " + inner + " END WHILE; END;",
		"BEGIN DECLARE K INT64; WHILE K IN (1) OR 1 IN UNNEST([K]) DO " + inner + " END WHILE; END;",
		"BEGIN DECLARE K INT64; WHILE K BETWEEN K AND K DO " + inner + " END WHILE; END;",
		"BEGIN DECLARE K BOOL; REPEAT " + inner + " UNTIL K END REPEAT; END;",
		"FOR K IN (SELECT 1 AS K) DO SELECT K.K; " + inner + " END FOR;",
		// Labels.
		"K: BEGIN SELECT 1; END K;",
		"K: LOOP LEAVE K; END LOOP K;",
		"K: WHILE FALSE DO " + inner + " END WHILE K;",
		"BEGIN K: BEGIN SELECT 1; END K; SELECT 2; END;",
		"BEGIN K: REPEAT " + inner + " UNTIL TRUE END REPEAT K; SELECT 2; END;",
		"IF TRUE THEN K: BEGIN SELECT 1; END K; END IF;",
		"REPEAT K: BEGIN SELECT 1; END K; UNTIL TRUE END REPEAT;",
		// The dataset doesn't exist.
		"CREATE PROCEDURE sq_nope.K(K INT64) BEGIN SELECT K; END;",
		"CREATE PROCEDURE IF NOT EXISTS K.p(a STRUCT<K INT64>) BEGIN SELECT 1; END;",
	}
	var stmts []string
	for _, kw := range keywords {
		for _, tmpl := range templates {
			stmts = append(stmts, regexp.MustCompile(`\bK\b`).ReplaceAllString(tmpl, strings.ToLower(kw)))
		}
	}
	return stmts
}

// TestSplitter_MatchesBigQuery_Keywords verifies that the splitter returns a statement whole
// if a keyword is a name in it, and BigQuery accepts that.
func TestSplitter_MatchesBigQuery_Keywords(t *testing.T) {
	th, grip := openSakila(t)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	stmts := keywordStmts()
	var valid atomic.Int64
	dryRunAll(t, th, db, stmts, func(i int, err error) {
		if isSyntaxErr(err) {
			return
		}
		valid.Add(1)
		got, err := sqlsplit.New(strings.NewReader(stmts[i]+" SELECT 9;"), sqlsplit.BigQuery()).Next()
		if err != nil || got.Text != stmts[i] {
			t.Errorf("%q: got %q, %v", stmts[i], got.Text, err)
		}
	})
	t.Logf("%d of %d statements are valid", valid.Load(), len(stmts))
	require.Greater(t, int(valid.Load()), len(stmts)/2)
}

// TestSplitter_BigQueryBlocks verifies that the splitter returns each random block whole.
// TestSplitter_MatchesBigQuery checks that BigQuery accepts such blocks.
func TestSplitter_BigQueryBlocks(t *testing.T) {
	gen := &stmtGen{rnd: rand.New(rand.NewPCG(430, 11))}
	for range 5000 {
		want := gen.blockStmt(1+gen.rnd.IntN(3)) + "\n;"
		got, err := sqlsplit.New(strings.NewReader(want+" SELECT 1;"), sqlsplit.BigQuery()).Next()
		require.NoError(t, err, "%q", want)
		require.Equal(t, want, got.Text)
	}
}

// stmtGen makes random statements.
type stmtGen struct {
	rnd    *rand.Rand
	labels int
}

func (g *stmtGen) pick(from []string) string { return from[g.rnd.IntN(len(from))] }

// gap returns something that can be between two tokens.
func (g *stmtGen) gap() string {
	return g.pick([]string{
		" ", " ", "\n", "\r", "\v", "\u00a0", "\u2003", "\u3000", " -- a;\n", " -- ';\r", " # \";\n", " --;\n",
		" # END; \\\n", " -- a\\\r\n", "/* a; /* b; ' */", "/**/", "/*/ ; */", "/* BEGIN */",
	})
}

// value returns an expression, which can have an alias.
func (g *stmtGen) value() string {
	return g.pick([]string{
		"1", "'a;b'", `'a\';'`, `"a\";"`, `'\\'`, `"'"`, `'"'`, "'--'", "'/*'", "'*/'", "'#'", `r'\';'`, `R"\";"`,
		`r'\\'`, `b'\';'`, `rb"\";"`, "'''a';'''", "'''''a;'''", `"""a"" ;"""`, `'''\''';'''`,
		`r"""\""";"""`, "''';\n;'''", "''", `""`,
		"''''''", "1 AS `begin`", "4/2", "1--;\n+1", "5 - -1", "CASE WHEN TRUE THEN 1 END",
		"CASE 1 WHEN 1 THEN CASE WHEN TRUE THEN 2 END ELSE 3 END", "1 begin", "IF(TRUE, 1, 2)", "REPEAT('a', 2)",
		"DATE'2026-01-01'", "(1)", "[1][OFFSET(0)]", "1.", ".5", "1e3", "STRUCT(1 AS `end`).end", "NULL",
	})
}

// query returns a query that isn't always valid.
func (g *stmtGen) query() string {
	// Any of the noise can make the statement invalid, or put what follows it in quotes
	// or in a comment.
	noise := []string{
		"$", "'", `\`, `\'`, `"`, `\"`, "`", "\\`", "r'", "r", "[", "]", "(", ")", "--", "#", "//", "/*", "*/", "/", "*",
		";", "\r", "\n", "\\\n", "é", ":", "?", "'''", `"""`, "''", "@",
	}
	var sb strings.Builder
	sb.WriteString("SELECT" + g.gap() + g.value())
	for range g.rnd.IntN(4) {
		if g.rnd.IntN(4) == 0 {
			sb.WriteString(g.pick(noise))
		}
		sb.WriteString(g.gap() + "," + g.gap() + g.value())
	}
	return sb.String()
}

// block returns one to three statements for a block. Arg depth limits how deep they're
// nested.
func (g *stmtGen) block(depth int) string {
	var sb strings.Builder
	for range 1 + g.rnd.IntN(3) {
		sb.WriteString(g.blockStmt(depth) + g.pick([]string{"", g.gap()}) + ";" + g.gap())
	}
	return sb.String()
}

// blockStmt returns a statement that has others in it, if depth isn't zero.
func (g *stmtGen) blockStmt(depth int) string {
	if depth == 0 || (depth < 3 && g.rnd.IntN(4) == 0) {
		return "SELECT" + g.gap() + g.value() + "," + g.gap() + g.value()
	}
	g.labels++
	label := g.pick([]string{fmt.Sprintf("l%d", g.labels), fmt.Sprintf("`end;%d`", g.labels)})
	cond := g.gap() + g.pick([]string{"TRUE", "FALSE", "CASE WHEN TRUE THEN FALSE END", "(1 = 2)", "1 < 2."}) + g.gap()
	start, end := label+g.pick([]string{":", " : ", ":\n"}), g.pick([]string{"", " " + label})
	body := func() string { return g.gap() + g.block(depth-1) }
	switch g.rnd.IntN(9) {
	case 0:
		return start + "BEGIN" + body() + "END" + end
	case 1:
		return "BEGIN" + body() + "EXCEPTION" + g.gap() + "WHEN ERROR THEN" + body() + "END"
	case 2:
		return "IF" + cond + "THEN" + body() + "ELSEIF" + cond + "THEN" + body() + "ELSE" + body() + "END" + g.gap() + "IF"
	case 3:
		return "CASE WHEN" + cond + "THEN" + body() + "ELSE" + body() + "END" + g.gap() + "CASE"
	case 4:
		return "CASE 1 WHEN 1 THEN" + body() + "END CASE"
	case 5:
		return start + "WHILE" + cond + "DO" + body() + "END WHILE" + end
	case 6:
		return start + "LOOP" + body() + "LEAVE " + label + "; END LOOP" + end
	case 7:
		return fmt.Sprintf("FOR r%d IN (SELECT 1 AS a)", g.labels) + g.gap() + "DO" + body() + "END FOR"
	default:
		return start + "REPEAT" + body() + "UNTIL" + cond + "END REPEAT" + end
	}
}

// TestLive_ExecStmt runs single statements, which don't get a session.
func TestLive_ExecStmt(t *testing.T) {
	l := newLiveDB(t)
	tbl := l.newTable("exec_stmt")
	const unknown = dialect.RowsAffectedUnsupported

	for _, tc := range []struct {
		stmt         string
		wantResults  int
		wantAffected int64
	}{
		{"CREATE TABLE " + tbl + " (a INT64)", 0, 0},
		{"INSERT INTO " + tbl + " VALUES (1), (2)", 0, 2},
		{"-- a\nSELECT a FROM " + tbl + ";", 1, unknown},
		{"(SELECT 1 AS x)", 1, unknown},
		{"BEGIN SELECT 1; SELECT 2; END", 1, unknown},
		{"BEGIN DELETE FROM " + tbl + " WHERE a = 2; END", 0, unknown},
		{"DELETE FROM " + tbl + " WHERE a = 1", 0, 1},
	} {
		start := time.Now()
		got, _, err := l.th.ExecStmt(l.grip, tc.stmt)
		require.NoError(t, err, tc.stmt)
		require.Equal(t, tc.wantResults, got.Results, tc.stmt)
		require.Equal(t, tc.wantAffected, got.Affected, tc.stmt)
		t.Logf("%s: %s", time.Since(start).Round(time.Millisecond), tc.stmt)
	}
}
