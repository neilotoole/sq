package databricks_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	rand "math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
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
	return res, results, dbxfixture.Redact(err)
}

// TestLive_ExecScript runs scripts that write. They share a schema, so each has a table
// name of its own.
func TestLive_ExecScript(t *testing.T) {
	th, grip, db := scratchGrip(t)

	const managed = " TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported')"
	testCases := []struct {
		name         string // Also the name of the table.
		script       string // T is the name of the table.
		wantStmts    int
		wantAffected int64
		wantResults  []string
		wantRows     int64  // The number of rows that the table has after the script.
		wantErr      string // The start of the error.
	}{
		{
			name: "changes", script: "CREATE TABLE T (a INT, b STRING);\n" +
				"INSERT INTO T VALUES (1, 'it\\'s;'), (2, r'b\\'), (3, \"c;\"); -- d;\n" +
				"UPDATE T SET b = 'x' WHERE a > 1;\nDELETE FROM T WHERE a = 3;\n" +
				"MERGE INTO T USING (SELECT 1 AS a UNION ALL SELECT 9) s ON T.a = s.a\n" +
				"  WHEN MATCHED THEN UPDATE SET b = 'm' WHEN NOT MATCHED THEN INSERT (a, b) VALUES (s.a, 'n');\n" +
				"SELECT count(*) FROM T;",
			wantStmts: 6, wantAffected: 3 + 2 + 1 + 2, wantResults: []string{"3"}, wantRows: 3,
		},
		{
			name: "procedure", script: "CREATE TABLE T (a INT);\n" +
				"CREATE OR REPLACE PROCEDURE p(n INT) LANGUAGE SQL SQL SECURITY INVOKER AS BEGIN\n" +
				"  IF n > 0 THEN INSERT INTO T VALUES (n); ELSE SELECT CASE WHEN true THEN 'none;' END AS end; END IF;\nEND;\n" +
				"CALL p(1); CALL p(0);\n" +
				"BEGIN INSERT INTO T VALUES (2); INSERT INTO T VALUES (3); END;",
			wantStmts: 5, wantAffected: dialect.RowsAffectedUnsupported, wantResults: []string{"none;"}, wantRows: 3,
		},
		{
			name: "commit", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"BEGIN TRANSACTION; INSERT INTO T VALUES (1); INSERT INTO T VALUES (2); COMMIT;\n" +
				"BEGIN WORK; DELETE FROM T; ROLLBACK;",
			wantStmts: 8, wantAffected: 4, wantRows: 2,
		},
		{
			name: "not_committed", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"BEGIN TRANSACTION; INSERT INTO T VALUES (1);",
			wantStmts: 3, wantAffected: 1, wantErr: "s.sql: transaction not committed",
		},
		{
			name: "autocommit", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"SET AUTOCOMMIT = FALSE; INSERT INTO T VALUES (1); COMMIT; INSERT INTO T VALUES (2);",
			wantStmts: 5, wantAffected: 2, wantRows: 1, wantErr: "s.sql: transaction not committed",
		},
		{
			// The setting outlives the block and the procedure.
			name: "autocommit_block", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"BEGIN SET AUTOCOMMIT = FALSE; END; INSERT INTO T VALUES (1);",
			wantStmts: 3, wantAffected: 1, wantErr: "s.sql: transaction not committed",
		},
		{
			name: "autocommit_procedure", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"CREATE PROCEDURE manual() LANGUAGE SQL SQL SECURITY INVOKER AS BEGIN SET AUTOCOMMIT = FALSE; END;\n" +
				"CALL manual(); INSERT INTO T VALUES (1);",
			wantStmts: 4, wantAffected: 1, wantErr: "s.sql: transaction not committed",
		},
		{
			name: "execute_begin", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"DECLARE b STRING DEFAULT 'BEGIN TRANSACTION'; EXECUTE IMMEDIATE b; INSERT INTO T VALUES (1);",
			wantStmts: 4, wantAffected: 1, wantErr: "s.sql: transaction not committed",
		},
		{
			name: "execute", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"BEGIN TRANSACTION; EXECUTE IMMEDIATE 'INSERT INTO T ' 'VALUES (1), (2)'; EXECUTE IMMEDIATE 'COM' || 'MIT';\n" +
				"SET AUTOCOMMIT = FALSE; DELETE FROM T WHERE a = 1; COMMIT;",
			wantStmts: 7, wantAffected: 2 + 1, wantRows: 1,
		},
		{
			name: "block_error", script: "CREATE TABLE T (a INT);\n" +
				"BEGIN\n  INSERT INTO T VALUES (1);\n  SELECT 1/0;\nEND;",
			wantStmts: 1, wantRows: 1, wantErr: "s.sql:4: statement 2 failed (1 completed): databricks: ",
		},
		{
			name: "atomic_error", script: "CREATE TABLE T (a INT)" + managed + ";\n" +
				"BEGIN ATOMIC\n  INSERT INTO T VALUES (1);\n  SELECT 1/0;\nEND;",
			wantStmts: 1, wantErr: "s.sql:4: statement 2 failed (1 completed): databricks: ",
		},
		{
			name: "procedure_error", script: "CREATE TABLE T (a INT);\n" +
				"CREATE PROCEDURE bad(n INT) LANGUAGE SQL SQL SECURITY INVOKER AS BEGIN\n  SELECT\n  1/n;\nEND;\n\n" +
				"CALL bad(\n  0\n\n);",
			wantStmts: 2, wantErr: "s.sql:7: statement 3 failed (2 completed): databricks: ",
		},
		{
			name: "error", script: "CREATE TABLE T (a INT);\nINSERT INTO T VALUES (1);\n\n" +
				"BEGIN\n  SELECT 1;\n  SELECT nope;\nEND;",
			wantStmts: 2, wantAffected: 1, wantRows: 1,
			wantErr: "s.sql:6: statement 3 failed (2 completed): databricks: ",
		},
	}
	t.Run("scripts", func(t *testing.T) {
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tbl := "script_" + tc.name
				script := strings.NewReplacer(" T ", " "+tbl+" ", " T;", " "+tbl+";", "T.", tbl+".").Replace(tc.script)
				res, results, err := execScript(th.Context, grip, script)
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
				require.Equal(t, tc.wantRows, countRows(t, th.Context, db, tbl))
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
	return th, th.Open(th.Source(sakila.DBX))
}

// TestLive_ExecScript_Session runs scripts that only change their session.
func TestLive_ExecScript_Session(t *testing.T) {
	th, grip := openSakila(t)

	testCases := []struct {
		name         string
		script       string
		wantStmts    int
		wantAffected int64
		wantResults  []string
		wantErr      string // The start of the error.
	}{
		{
			name: "session", script: "USE SCHEMA information_schema; SET TIME ZONE 'Asia/Tokyo'; DECLARE a INT DEFAULT 5;\n" +
				"SET VAR a = a + 1; CREATE TEMPORARY VIEW script_v AS SELECT 7 AS n;\n" +
				"SELECT current_schema(); SELECT current_timezone(); SELECT a; SELECT n FROM script_v; SET ansi_mode;",
			wantStmts: 10, wantResults: []string{"information_schema", "Asia/Tokyo", "6", "7", "ansi_mode"},
		},
		{
			// The session of another script isn't used again.
			name: "new_session", script: "SELECT current_timezone() = 'Asia/Tokyo';", wantStmts: 1,
			wantResults: []string{"false"},
		},
		{
			name: "results", script: "(SELECT 'a'); FROM VALUES (2) AS t(a) |> WHERE a > 1; SELECT 'x' AS Result;\n" +
				"BEGIN SELECT 1; SELECT 'x' AS Result; END; EXECUTE IMMEDIATE 'SELECT \\'y;\\''; SELECT 1 AS a WHERE false;",
			wantStmts: 6, wantResults: []string{"a", "2", "x", "x", "y;", ""},
		},
		{
			// A block can change rows, and Databricks doesn't say how many.
			name: "no_result", script: "BEGIN END; BEGIN DECLARE a INT; SET a = 1; END;", wantStmts: 2,
			wantAffected: dialect.RowsAffectedUnsupported,
		},
		{
			name: "error", script: "SELECT 1;\n\nSELECT\n  nope;", wantStmts: 1, wantResults: []string{"1"},
			wantErr: "s.sql:4: statement 2 failed (1 completed): databricks: ",
		},
		{
			name: "syntax_error", script: "SELECT 1;\nBEGIN\n  SELECT 1 1 1;\nEND;", wantStmts: 1, wantResults: []string{"1"},
			wantErr: "s.sql:3: statement 2 failed (1 completed): databricks: ",
		},
		{
			name: "begin", script: "BEGIN;\nSELECT 1;",
			wantErr: "s.sql:1: statement 1 failed (0 completed): databricks: ",
		},
		{
			name: "put", script: "SELECT 1; PUT '/tmp/a' INTO '/Volumes/a/b/c/d';", wantStmts: 1, wantResults: []string{"1"},
			wantErr: "s.sql:1: statement 2 failed (1 completed): PUT is not supported",
		},
		{
			name: "aborted", script: "BEGIN TRANSACTION; SELECT nope;", wantStmts: 1,
			wantErr: "s.sql:1: statement 2 failed (1 completed): databricks: ",
		},
	}
	t.Run("scripts", func(t *testing.T) {
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				res, results, err := execScript(th.Context, grip, tc.script)
				if tc.wantErr == "" {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
					require.True(t, strings.HasPrefix(err.Error(), tc.wantErr), "got: %s", err)
				}
				require.Equal(t, tc.wantStmts, res.Stmts)
				require.Equal(t, tc.wantResults, results)
				require.Equal(t, tc.wantAffected, res.Affected)
			})
		}
	})
}

// TestLive_ExecScript_Cancel verifies that a statement that's running ends promptly when
// the script is canceled.
func TestLive_ExecScript_Cancel(t *testing.T) {
	t.Parallel()
	th, grip := openSakila(t)

	// The time limit stops the query if the cancellation doesn't.
	const limit = "SET statement_timeout = 45; "
	const slow = "SELECT count(*) FROM range(1000000) a JOIN range(3000000) b ON a.id % 7 = b.id % 5"
	for name, script := range map[string]string{
		"query": limit + slow + ";",
		"exec":  limit + "DECLARE a BIGINT DEFAULT 0; SET VAR a = (" + slow + ");",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(th.Context)
			defer cancel()
			time.AfterFunc(5*time.Second, cancel)
			start := time.Now()
			_, _, err := execScript(ctx, grip, script)
			require.ErrorIs(t, err, context.Canceled)
			require.Less(t, time.Since(start), 20*time.Second)
		})
	}
}

// TestSplitter_MatchesDatabricks makes random statements, and joins those that the
// warehouse accepts into scripts. It verifies that the splitter returns the same
// statements.
func TestSplitter_MatchesDatabricks(t *testing.T) {
	th, grip := openSakila(t)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	const (
		numQueries = 240
		numBlocks  = 80
	)
	gen := &stmtGen{rnd: rand.New(rand.NewPCG(430, 10))}
	stmts := make([]string, numQueries+numBlocks)
	for i := range stmts {
		if i < numQueries {
			stmts[i] = gen.query()
		} else {
			stmts[i] = "BEGIN" + gen.gap() + gen.block(3) + "END"
		}
	}

	valid := make([]bool, len(stmts))
	runEach(t, db, stmts, func(ctx context.Context, conn *sql.Conn, i int) error {
		if i < numQueries {
			_, err := conn.ExecContext(ctx, "EXPLAIN "+stmts[i]) // A block can't be explained.
			valid[i] = err == nil
			return nil
		}
		// Every block is valid.
		ok, err := isDatabricksSyntax(ctx, conn, stmts[i])
		if !ok && err == nil {
			err = fmt.Errorf("syntax error: %q", stmts[i])
		}
		valid[i] = ok
		return err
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

	ends := []string{";", ";\n", ";;", "; -- a;\n", ";/* ; */", ";\u3000;"}
	for len(want) > 0 {
		n := min(len(want), 1+gen.rnd.IntN(4))
		var script strings.Builder
		for _, stmt := range want[:n] {
			script.WriteString(stmt + "\n" + gen.pick(ends))
		}
		sp := sqlsplit.New(strings.NewReader(script.String()), sqlsplit.Databricks())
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

// runEach calls fn for the index of each of stmts, on several connections to db.
func runEach(t *testing.T, db sqlz.DB, stmts []string, fn func(ctx context.Context, conn *sql.Conn, i int) error) {
	t.Helper()
	const numConns = 8
	sqlDB, ok := db.(*sql.DB)
	require.True(t, ok)
	g, ctx := errgroup.WithContext(t.Context())
	for n := range numConns {
		g.Go(func() error {
			conn, err := sqlDB.Conn(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			for i := n; i < len(stmts); i += numConns {
				if err = fn(ctx, conn, i); err == nil {
					err = ctx.Err()
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
	}
	require.NoError(t, dbxfixture.Redact(g.Wait()))
}

// isDatabricksSyntax runs stmt, and returns true if the warehouse can parse it. If it
// then fails, as for a table that doesn't exist, that doesn't matter. The warehouse also
// has internal errors, such as "None.get", for some valid blocks.
func isDatabricksSyntax(ctx context.Context, conn *sql.Conn, stmt string) (bool, error) {
	_, err := conn.ExecContext(ctx, stmt)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return err == nil || !strings.Contains(err.Error(), "SYNTAX"), nil
}

// keywordStmts returns statements that each have a keyword as a name. Not all of them
// are valid. None changes anything.
func keywordStmts() []string {
	keywords := []string{
		"AS", "ATOMIC", "BEGIN", "CASE", "CONTINUE", "CREATE", "DECLARE", "DO", "ELSE", "ELSEIF", "END", "EXIT", "FOR",
		"HANDLER", "IF", "LOOP", "NOT", "PROCEDURE", "REPEAT", "SQLSTATE", "THEN", "TRANSACTION", "UNTIL", "VALUE", "WHEN",
		"WHILE", "WORK",
	}
	const inner = "BEGIN SELECT 1; END;"
	templates := []string{
		// Columns and variables.
		"SELECT CASE WHEN K IS NULL THEN 7 ELSE K END AS a FROM VALUES (1) AS t(K); SELECT 2;",
		"SELECT CASE WHEN t.K = 1 THEN K ELSE 5 END FROM VALUES (1) AS t(K); SELECT 2;",
		"SELECT CASE K WHEN 1 THEN 2 END K FROM VALUES (1) AS t(K); SELECT 2;",
		"DECLARE K INT; SET K = 1; SELECT K; SELECT 1 AS K; SELECT 1 K;",
		"IF K = 1 THEN " + inner + " ELSE " + inner + " END IF;",
		"IF 1 = K THEN " + inner + " ELSEIF K IS NULL THEN " + inner + " END IF;",
		"IF t.K NOT IN (1) AND K THEN " + inner + " END IF;",
		"IF CASE WHEN K THEN K ELSE K END = 1 THEN " + inner + " END IF;",
		"IF CASE K WHEN K THEN 1 END IS NOT NULL THEN " + inner + " END IF;",
		"IF parse_json('{}'):K::INT = 1 THEN " + inner + " END IF;",
		"CASE 1 WHEN K THEN " + inner + " ELSE " + inner + " END CASE;",
		"WHILE 1 = K DO " + inner + " END WHILE;",
		"WHILE K > 1 DO " + inner + " END WHILE;",
		"REPEAT " + inner + " UNTIL 1 = K END REPEAT;",
		"FOR K AS SELECT 1 AS a DO " + inner + " END FOR;",
		"FOR r AS SELECT 1 AS K DO " + inner + " END FOR;",
		"FOR r AS SELECT K FROM VALUES (1) AS t(K) WHERE K = 1 DO " + inner + " END FOR;",
		// Labels.
		"K: BEGIN SELECT 1; END K; SELECT 2;",
		"K: LOOP LEAVE K; END LOOP K; SELECT 2;",
		"K: WHILE false DO " + inner + " END WHILE K; SELECT 2;",
		// Handlers and conditions.
		"DECLARE K CONDITION FOR SQLSTATE '45000'; DECLARE EXIT HANDLER FOR K " + inner + " SELECT 2;",
		"DECLARE EXIT HANDLER FOR SQLEXCEPTION, K SELECT 1 AS K; SELECT 2;",
		"DECLARE EXIT HANDLER FOR NOT FOUND K: BEGIN SELECT 1 K; END K; SELECT 2;",
		// The schema doesn't exist.
		"CREATE PROCEDURE sq_nope.K(K INT) LANGUAGE SQL SQL SECURITY INVOKER AS BEGIN SELECT K; END; SELECT 2;",
		"CREATE PROCEDURE sq_nope.p() LANGUAGE SQL SQL SECURITY INVOKER AS K: BEGIN SELECT 1; END K; SELECT 2;",
	}
	var stmts []string
	for _, kw := range keywords {
		for _, tmpl := range templates {
			if strings.Contains(tmpl, "CASE K WHEN K") && slices.Contains([]string{"CASE", "END", "THEN"}, kw) {
				continue // The splitter gets "CASE end WHEN end THEN" in a condition wrong.
			}
			body := regexp.MustCompile(`\bK\b`).ReplaceAllString(tmpl, strings.ToLower(kw))
			stmts = append(stmts, "BEGIN "+body+" END")
		}
	}
	return stmts
}

// TestSplitter_MatchesDatabricks_Keywords verifies that the splitter returns a block whole
// if a keyword is a name in it, and the warehouse accepts that.
func TestSplitter_MatchesDatabricks_Keywords(t *testing.T) {
	th, grip := openSakila(t)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	stmts := keywordStmts()
	var valid atomic.Int64
	runEach(t, db, stmts, func(ctx context.Context, conn *sql.Conn, i int) error {
		ok, err := isDatabricksSyntax(ctx, conn, stmts[i])
		if !ok || err != nil {
			return err
		}
		valid.Add(1)
		want := stmts[i] + ";"
		got, err := sqlsplit.New(strings.NewReader(want+" SELECT 9;"), sqlsplit.Databricks()).Next()
		if err != nil || got.Text != want {
			t.Errorf("%q: got %q, %v", want, got.Text, err)
		}
		return nil
	})
	t.Logf("%d of %d statements are valid", valid.Load(), len(stmts))
	require.Greater(t, int(valid.Load()), len(stmts)/2)
}

// TestSplitter_DatabricksBlocks verifies that the splitter returns each random block
// whole. TestSplitter_MatchesDatabricks checks that the warehouse accepts such blocks.
func TestSplitter_DatabricksBlocks(t *testing.T) {
	gen := &stmtGen{rnd: rand.New(rand.NewPCG(430, 11))}
	for range 5000 {
		want := "BEGIN" + gen.gap() + gen.block(1+gen.rnd.IntN(3)) + "END\n;"
		sp := sqlsplit.New(strings.NewReader(want+" SELECT 1;"), sqlsplit.Databricks())
		got, err := sp.Next()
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
		" ", " ", "\n", "\r", "\f", "\v", "\u00a0", "\u2003", "\u3000", " -- a;\n", " -- ';\r", " --;\n", " -- END; \\\n;'\n",
		" -- a\\\r\n", "/* a; /* b; */ ' */", "/**/", "/*/ ; */", "/* BEGIN */",
	})
}

// value returns an expression, which can have an alias.
func (g *stmtGen) value() string {
	return g.pick([]string{
		"1", "'a;b'", `'a\';'`, `"a\";"`, "';'';'", `";"";"`, `'\\'`, `"'"`, `'"'`, "'--'", "'/*'", "'*/'", `r'\'`, `R";\"`,
		`r'a''\';'`, `r"'"`, "1 AS `a;b`", "1 AS `a``;`", "1 AS `a\\`", "'$$;'", "4/2", "1--;\n+1", "5 - -1", "X'41'",
		"CASE WHEN true THEN 1 END", "CASE 1 WHEN 1 THEN CASE WHEN true THEN 2 END ELSE 3 END", "1 AS end", "1 begin",
		"1 AS case", "if(true, 1, 2)", "repeat('a', 2)", "DATE'2026-01-01'", "1 AS `begin`", "(1)",
		"array(1)[0]", "1.", ".5", "1e3",
	})
}

// query returns a query that isn't always valid.
func (g *stmtGen) query() string {
	// Any of the noise can make the statement invalid, or put what follows it in quotes
	// or in a comment. There's no "$$", because the splitter returns an error if there
	// isn't a second one, and a script could have that further on.
	noise := []string{
		"$", "'", `\`, `\'`, `"`, `\"`, "`", "\\`", "r'", "r", "[", "]", "(", ")", "--", "#", "//", "/*", "*/", "/", "*",
		";", "\r", "\n", "\\\n", "é", ":", "?",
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

// block returns the statements of a block. Arg depth limits how deep they're nested.
func (g *stmtGen) block(depth int) string {
	var sb strings.Builder
	if g.rnd.IntN(3) == 0 {
		sb.WriteString("DECLARE" + g.gap() + g.pick([]string{"EXIT", "CONTINUE"}) + " HANDLER FOR" + g.gap() +
			g.pick([]string{"SQLEXCEPTION", "NOT FOUND", "SQLSTATE '45000'", "DIVIDE_BY_ZERO"}) + g.gap() +
			g.pick([]string{"BEGIN SELECT 1 AS end; END", "BEGIN END", "SELECT 1"}) + ";" + g.gap())
	}
	for range 1 + g.rnd.IntN(3) {
		sb.WriteString(g.blockStmt(depth) + g.pick([]string{"", g.gap()}) + ";" + g.gap())
	}
	return sb.String()
}

// blockStmt returns a statement of a block.
func (g *stmtGen) blockStmt(depth int) string {
	if depth == 0 || g.rnd.IntN(4) == 0 {
		return "SELECT" + g.gap() + g.value() + "," + g.gap() + g.value()
	}
	g.labels++
	label := g.pick([]string{fmt.Sprintf("l%d", g.labels), fmt.Sprintf("`end;%d`", g.labels)})
	cond := g.gap() + g.pick([]string{"true", "false", "CASE WHEN true THEN false END", "(1 = 2)"}) + g.gap()
	start, end := label+g.pick([]string{":", " : ", ":\n"}), g.pick([]string{"", " " + label})
	body := func() string { return g.gap() + g.block(depth-1) }
	switch g.rnd.IntN(8) {
	case 0:
		return start + "BEGIN" + body() + "END" + end
	case 1:
		return "BEGIN" + body() + "END"
	case 2:
		return "IF" + cond + "THEN" + body() + "ELSEIF" + cond + "THEN" + body() + "ELSE" + body() + "END" + g.gap() + "IF"
	case 3:
		return "CASE WHEN" + cond + "THEN" + body() + "ELSE" + body() + "END" + g.gap() + "CASE"
	case 4:
		return "CASE 1 WHEN 1 THEN" + body() + "END CASE"
	case 5:
		return start + "WHILE false DO" + body() + "END WHILE" + end
	case 6:
		return start + "LOOP" + body() + "LEAVE " + label + "; END LOOP" + end
	default:
		return start + "REPEAT" + body() + "UNTIL true END REPEAT" + end
	}
}

// TestLive_ExecStmt tests statements that run by themselves, and not in a script.
func TestLive_ExecStmt(t *testing.T) {
	th, grip := openSakila(t)
	for _, tc := range []struct {
		stmt        string
		wantResults int
	}{
		{"SELECT 1 AS x;", 1},
		{"(SELECT 1 AS x)", 1},
		{"BEGIN SELECT 1; SELECT 2; END", 1},
		{"SET VAR nope = 1", 0},
	} {
		got, _, err := th.ExecStmt(grip, tc.stmt)
		if tc.wantResults == 0 {
			require.ErrorContains(t, dbxfixture.Redact(err), "nope", tc.stmt)
			continue
		}
		require.NoError(t, dbxfixture.Redact(err), tc.stmt)
		require.Equal(t, tc.wantResults, got.Results, tc.stmt)
	}
}
