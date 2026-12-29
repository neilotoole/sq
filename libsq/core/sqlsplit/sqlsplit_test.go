package sqlsplit_test

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

const bom = "\uFEFF"

// split calls splitRules with the rules for SQLite.
func split(r io.Reader) (stmts []sqlsplit.Stmt, failed sqlsplit.Stmt, err error) {
	return splitRules(r, sqlsplit.SQLite())
}

// splitRules returns the statements in r. If Next fails, it also returns the
// failed statement, and the error.
func splitRules(r io.Reader, rules *sqlsplit.Rules) (stmts []sqlsplit.Stmt, failed sqlsplit.Stmt, err error) {
	sp := sqlsplit.New(r, rules)
	for {
		stmt, err := sp.Next()
		switch {
		case errors.Is(err, io.EOF):
			return stmts, sqlsplit.Stmt{}, nil
		case err != nil:
			return stmts, stmt, err
		}
		stmts = append(stmts, stmt)
	}
}

// splitBoth calls splitBothRules with the rules for SQLite.
func splitBoth(t *testing.T, input string) (stmts []sqlsplit.Stmt, failed sqlsplit.Stmt, err error) {
	t.Helper()
	return splitBothRules(t, input, sqlsplit.SQLite())
}

// splitBothRules calls splitRules for input, both with a normal reader and with one that
// returns a byte at a time, and requires that the results are the same.
func splitBothRules(t *testing.T, input string, rules *sqlsplit.Rules) (
	stmts []sqlsplit.Stmt, failed sqlsplit.Stmt, err error,
) {
	t.Helper()
	stmts, failed, err = splitRules(strings.NewReader(input), rules)
	stmts2, failed2, err2 := splitRules(iotest.OneByteReader(strings.NewReader(input)), rules)
	require.Equal(t, stmts, stmts2)
	require.Equal(t, failed, failed2)
	if err != nil {
		require.EqualError(t, err2, err.Error())
	} else {
		require.NoError(t, err2)
	}
	return stmts, failed, err
}

func TestSplitter_SQLite(t *testing.T) {
	type want struct {
		text string
		line int
	}

	testCases := []struct {
		name  string
		input string
		want  []want
	}{
		{"empty", "", nil},
		{"only_comments", "-- a; b\n/* c; */ -- d", nil},
		{"only_terminators", ";;\n;", nil},
		{"no_final_terminator", "SELECT 1; SELECT 2", []want{{"SELECT 1;", 1}, {"SELECT 2", 1}}},
		{"trailing_space_and_comment", "SELECT 2 \n -- end\n", []want{{"SELECT 2", 1}}},
		{"empty_stmts", ";;\n ; SELECT 1;;", []want{{"SELECT 1;", 2}}},
		{"comments", "-- a;\n/* b; */\nSELECT 1 -- c;\n;", []want{{"SELECT 1 -- c;\n;", 3}}},
		{"comment_like", "SELECT 1 - 2 / 3;/*/;*/SELECT 4;", []want{{"SELECT 1 - 2 / 3;", 1}, {"SELECT 4;", 1}}},
		{
			"quotes", "SELECT 'a;''b', \"c;\"\"d\", [e;f], `g;``h`;\nSELECT 2;",
			[]want{{"SELECT 'a;''b', \"c;\"\"d\", [e;f], `g;``h`;", 1}, {"SELECT 2;", 2}},
		},
		// A bracket isn't doubled to escape it: the name ends at the first.
		{"bracket_no_escape", "SELECT 1 AS [a]];SELECT 2;", []want{{"SELECT 1 AS [a]];", 1}, {"SELECT 2;", 1}}},
		{"backslash", `SELECT 'a\'; SELECT 2;`, []want{{`SELECT 'a\';`, 1}, {"SELECT 2;", 1}}},
		{"multiline_string", "SELECT 'a\n;\n';\nSELECT 2;", []want{{"SELECT 'a\n;\n';", 1}, {"SELECT 2;", 4}}},
		{"crlf", "BEGIN;\r\nCOMMIT;\r\n", []want{{"BEGIN;", 1}, {"COMMIT;", 2}}},
		{"bom", bom + "SELECT 1;", []want{{"SELECT 1;", 1}}},
		{"bom_between", "SELECT 1;\n" + bom + "SELECT 2;", []want{{"SELECT 1;", 1}, {"SELECT 2;", 2}}},
		{"bom_in_string", "SELECT '" + bom + "';", []want{{"SELECT '" + bom + "';", 1}}},
		{"multibyte", "SELECT '日本;' AS é;", []want{{"SELECT '日本;' AS é;", 1}}},
		{"dot_in_stmt", "SELECT 1\n.5;", []want{{"SELECT 1\n.5;", 1}}},
		{"tx", "BEGIN; END TRANSACTION; SELECT 1;", []want{{"BEGIN;", 1}, {"END TRANSACTION;", 1}, {"SELECT 1;", 1}}},
		{"trigger_like_name", "CREATE TABLE trigger_log(a); SELECT 9;", []want{
			{"CREATE TABLE trigger_log(a);", 1}, {"SELECT 9;", 1},
		}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			stmts, _, err := splitBoth(t, tc.input)
			require.NoError(t, err)
			require.Len(t, stmts, len(tc.want))
			for i, w := range tc.want {
				require.Equal(t, w.text, stmts[i].Text)
				require.Equal(t, w.line, stmts[i].Line)
				require.Equal(t, i+1, stmts[i].Ordinal)
			}
		})
	}
}

func TestSplitter_SQLite_Trigger(t *testing.T) {
	testCases := []string{
		"CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT CASE WHEN 1 THEN 2 END; END;",
		"create temp trigger t AFTER INSERT ON a BEGIN SELECT ';END;'; END;",
		"CREATE TEMPORARY TRIGGER IF NOT EXISTS t AFTER INSERT ON a BEGIN SELECT 1; /* x; */ END -- y\n;",
		"EXPLAIN CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT 1; END;",
		"EXPLAIN QUERY PLAN CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT 1; END;",
		"CREATE /* c */ TRIGGER t AFTER INSERT ON a BEGIN SELECT \"END\"; SELECT [END]; END;",
		"CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT a AS end; END;",
	}

	for _, trigger := range testCases {
		t.Run(trigger, func(t *testing.T) {
			stmts, _, err := splitBoth(t, trigger+"SELECT 9;")
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, trigger, stmts[0].Text)
			require.Equal(t, "SELECT 9;", stmts[1].Text)
		})
	}

	t.Run("no_final_terminator", func(t *testing.T) {
		const trigger = "CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT 1; END"
		stmts, _, err := split(strings.NewReader(trigger + "\n"))
		require.NoError(t, err)
		require.Len(t, stmts, 1)
		require.Equal(t, trigger, stmts[0].Text)
	})
}

func TestSplitter_Errors(t *testing.T) {
	testCases := []struct {
		name  string
		input string // Follows "SELECT 1;\n".
		want  string
	}{
		{"quote", "SELECT 'abc\n\n", "unterminated quote"},
		{"bracket", "SELECT [abc\n;", "unterminated quote"},
		{"comment_in_stmt", "SELECT 1 /* abc\n", "unterminated comment"},
		{"comment_between_stmts", "/* abc\n", "unterminated comment"},
		{"trigger", "CREATE TRIGGER t AFTER INSERT ON a BEGIN\nSELECT 1;\n", "unterminated CREATE TRIGGER"},
		{"nul", "SELECT \x00", "NUL byte: input is not UTF-8 SQL text"},
		{"nul_in_quote", "SELECT '\x00'", "NUL byte: input is not UTF-8 SQL text"},
		{"dot_command", ".mode csv\nSELECT 2;", `client command ".mode" is not supported`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			stmts, failed, err := splitBoth(t, "SELECT 1;\n"+tc.input)
			require.EqualError(t, err, tc.want)
			require.Len(t, stmts, 1, "the statement before the error should be returned")
			require.Equal(t, 2, failed.Line)
			require.Equal(t, 2, failed.Ordinal)
		})
	}

	t.Run("line_of_construct", func(t *testing.T) {
		_, failed, err := split(strings.NewReader("SELECT 1,\n2,\n'abc\n"))
		require.EqualError(t, err, "unterminated quote")
		require.Equal(t, 3, failed.Line)
	})

	t.Run("read_error", func(t *testing.T) {
		r := io.MultiReader(strings.NewReader("SELECT 1;\nSELECT"), iotest.ErrReader(os.ErrPermission))
		stmts, failed, err := split(r)
		require.ErrorIs(t, err, os.ErrPermission)
		require.Len(t, stmts, 1)
		require.Equal(t, 2, failed.Line)
	})

	// The splitter looks ahead for the second dash, and must not lose the error.
	t.Run("read_error_once", func(t *testing.T) {
		var failed bool
		r := io.MultiReader(strings.NewReader("SELECT 1 -"), readerFunc(func([]byte) (int, error) {
			if failed {
				return 0, io.EOF
			}
			failed = true
			return 0, os.ErrPermission
		}))
		stmts, _, err := split(r)
		require.ErrorIs(t, err, os.ErrPermission)
		require.Empty(t, stmts)
	})

	t.Run("sticky", func(t *testing.T) {
		sp := sqlsplit.New(strings.NewReader("SELECT 'a"), sqlsplit.SQLite())
		_, err1 := sp.Next()
		require.Error(t, err1)
		_, err2 := sp.Next()
		require.Equal(t, err1, err2)
	})
}

type readerFunc func(p []byte) (int, error)

func (fn readerFunc) Read(p []byte) (int, error) { return fn(p) }

func TestSplitter_VerbReturning(t *testing.T) {
	testCases := []struct {
		input     string
		verb      string
		returning bool
	}{
		{"select 1", "SELECT", false},
		{"/* c */ insert INTO t VALUES (1)", "INSERT", false},
		{"INSERT INTO t VALUES (1) returning a", "INSERT", true},
		{`INSERT INTO t VALUES ('C:\','x; RETURNING y')`, "INSERT", false},
		{"INSERT INTO [returning] VALUES (1)", "INSERT", false},
		{"WITH x AS (DELETE) INSERT INTO t SELECT 1 RETURNING a", "INSERT", true},
		{"WITH RECURSIVE x(a) AS (SELECT 1), y AS (SELECT 2) SELECT replace(a, 1, 2) FROM x", "SELECT", false},
		{"WITH replace AS (SELECT 1) SELECT * FROM replace", "SELECT", false},
		{"PRAGMA foreign_keys=OFF", "PRAGMA", false},
		{"'abc'", "", false},

		// What follows a WITH clause.
		{"WITH x AS (SELECT 1 AS a) (SELECT a FROM x) ORDER BY a", "SELECT", false},
		{"WITH x AS (SELECT 1 AS a) (SELECT a FROM x) UNION (SELECT 2)", "SELECT", false},
		{"WITH x AS (SELECT 1), y AS ((SELECT 1) UNION (SELECT 2)) DELETE FROM t", "DELETE", false},
		{"WITH x AS MATERIALIZED (SELECT 1) UPDATE t SET a = 1 RETURNING a", "UPDATE", true},
		{"WITH update AS (SELECT 1), values AS (SELECT 2) TABLE values", "TABLE", false},
		{"WITH x AS (SELECT 1) FROM x", "FROM", false},
		{"WITH x AS (SELECT 1) PIVOT x ON a", "PIVOT", false},
		{"WITH RECURSIVE x(a) AS (SELECT 1) SEARCH DEPTH FIRST BY a, from SET table SELECT a FROM x", "SELECT", false},
		{"WITH RECURSIVE x(a) AS (SELECT 1) CYCLE a SET merge USING p INSERT INTO t SELECT a FROM x", "INSERT", false},
		{"WITH RECURSIVE x(a) AS (SELECT 1) CYCLE a RESTRICT SELECT a FROM x", "SELECT", false},
		{"WITH RECURSIVE x(a) USING KEY (a) AS (SELECT 1) DELETE FROM t", "DELETE", false},
		{"WITH RECURSIVE delete AS (SELECT 1) SELECT 1", "SELECT", false},
		{"WITH RECURSIVE x(a) AS (SELECT 1) SEARCH DEPTH FIRST BY delete SET o SELECT a FROM x", "SELECT", false},
		{"WITH RECURSIVE x(a) AS (SELECT 1) CYCLE delete SET o USING update SELECT a FROM x", "SELECT", false},
		{"WITH x AS (SELECT 1) MERGE INTO t USING x ON true WHEN MATCHED THEN DELETE", "MERGE", false},
		{"WITH x AS (SELECT 1) REPLACE INTO t SELECT * FROM x", "REPLACE", false},
		{"WITH x AS (SELECT 1) VALUES (1)", "VALUES", false},
		{"WITH x AS (SELECT 1) UNPIVOT x ON a", "UNPIVOT", false},
		{"WITH x AS (SELECT 1) nope", "WITH", false},

		// RETURNING as a name.
		{"INSERT INTO q SELECT 1 AS returning", "INSERT", false},
		{"INSERT INTO returning VALUES (1)", "INSERT", false},
		{"INSERT INTO q(a) SELECT t.returning FROM t", "INSERT", false},
		{"INSERT INTO q(a) SELECT t1.returning FROM t1", "INSERT", false},
		{`INSERT INTO q(a) SELECT "1".returning FROM "1"`, "INSERT", false},
		{"INSERT INTO q SELECT 1. AS returning", "INSERT", false},
		{"INSERT INTO q SELECT t.a AS returning FROM t", "INSERT", false},
		{"DELETE FROM returning RETURNING returning", "DELETE", true},
		{"INSERT INTO t SELECT * FROM u WHERE a > 'x' RETURNING *", "INSERT", true},
		{"INSERT INTO t DEFAULT VALUES RETURNING a", "INSERT", true},

		// A RETURNING clause after a word that's usually a keyword.
		{"MERGE INTO t USING u USING (a) WHEN MATCHED THEN UPDATE RETURNING *", "MERGE", true},
		{"MERGE INTO t USING u USING (a) WHEN NOT MATCHED THEN INSERT RETURNING *", "MERGE", true},
		{"UPDATE t SET a = 1 WHERE a = by RETURNING a", "UPDATE", true},
		{"UPDATE t SET a = 1 WHERE replace RETURNING a", "UPDATE", true},
		{"DELETE FROM t WHERE a > t.set RETURNING a", "DELETE", true},
		{"DELETE FROM t WHERE a > t.from RETURNING a", "DELETE", true},
		{"DELETE FROM t WHERE a > t . into RETURNING a", "DELETE", true},
		{"DELETE FROM t WHERE a > t.as RETURNING a", "DELETE", true},

		// A RETURNING clause after a number that ends in a dot.
		{"UPDATE t SET a = a + 1. RETURNING a", "UPDATE", true},
		{"UPDATE t SET a = a + 1.RETURNING a", "UPDATE", true},
		{"UPDATE t SET a = 1.5 RETURNING a", "UPDATE", true},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			stmts, _, err := split(strings.NewReader(tc.input))
			require.NoError(t, err)
			require.Len(t, stmts, 1)
			require.Equal(t, tc.verb, stmts[0].Verb)
			require.Equal(t, tc.returning, stmts[0].Returning)
		})
	}
}

// TestSplitter_SQLite_Files splits scripts that drop, create and fill a table.
func TestSplitter_SQLite_Files(t *testing.T) {
	testCases := map[string]int{
		"testdata/sqlite3_type_test.sql": 4,
		"testdata/sqlite3_address.sql":   4,
		"testdata/sqlite3_person.sql":    10,
	}

	for fpath, want := range testCases {
		t.Run(fpath, func(t *testing.T) {
			f, err := os.Open(fpath)
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })
			stmts, _, err := split(f)
			require.NoError(t, err)
			require.Len(t, stmts, want)
		})
	}
}

func TestTokens(t *testing.T) {
	const stmt = "ROLLBACK/* TO x */TO -- y\n SAVEPOINT \"a \"\"b\";"
	got, err := sqlsplit.Tokens(stmt, sqlsplit.SQLite())
	require.NoError(t, err)
	require.Equal(t, []string{"ROLLBACK", "TO", "SAVEPOINT", `"a ""b"`, ";"}, got)

	got, err = sqlsplit.Tokens("SAVEPOINT 'x", sqlsplit.SQLite())
	require.EqualError(t, err, "unterminated quote")
	require.Equal(t, []string{"SAVEPOINT"}, got)
}

func TestHasWord(t *testing.T) {
	for stmt, want := range map[string]bool{
		"WITH x AS (delete FROM t RETURNING a) SELECT a FROM x": true,
		"EXPLAIN ANALYZE UPDATE t SET a = 1":                    true,
		"SELECT 'DELETE', \"UPDATE\", deleted -- DELETE":        false,
	} {
		got, err := sqlsplit.HasWord(sqlsplit.Stmt{Text: stmt}, sqlsplit.Postgres(), "UPDATE", "DELETE")
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
	_, err := sqlsplit.HasWord(sqlsplit.Stmt{Text: "SELECT 'a"}, sqlsplit.Postgres(), "SELECT")
	require.Error(t, err)
}

func TestCopyTarget(t *testing.T) {
	testCases := []struct {
		stmt                string
		intoTable, toStdout bool
	}{
		{"COPY t FROM 'x.csv'", true, false},
		{`copy s."to" (a, "from") from stdin`, true, false},
		{"COPY t TO 'x.csv'", false, false},
		{"COPY (SELECT a FROM t) TO STDOUT", false, true},
		{"COPY t TO stdin", false, true},
		{"COPY t TO 'stdout'", false, false},
		{"COPY s.from TO STDOUT", false, true},
		{"COPY (SELECT a / 100.) TO STDOUT", false, true},
		{"COPY (SELECT round(a / 100.) FROM t WHERE b < 5.) TO STDOUT", false, true},
		{"COPY s.to /* a */ (b) TO STDOUT", false, true},
		{"COPY s.to FROM STDIN", true, false},
		{"COPY s.from TO 'x.csv'", false, false},
		{"COPY FROM DATABASE a TO b", true, false},
		{"COPY t", false, false},
	}
	for _, tc := range testCases {
		intoTable, toStdout, err := sqlsplit.CopyTarget(sqlsplit.Stmt{Text: tc.stmt}, sqlsplit.Postgres())
		require.NoError(t, err, tc.stmt)
		require.Equal(t, tc.intoTable, intoTable, tc.stmt)
		require.Equal(t, tc.toStdout, toStdout, tc.stmt)
	}
}

func TestSplitter_Offset(t *testing.T) {
	const input = bom + "SELECT 1; -- caf\u00e9\n SELECT 2;\n\n"
	for name, r := range map[string]io.Reader{
		"normal": strings.NewReader(input),
		"slow":   iotest.OneByteReader(strings.NewReader(input)),
	} {
		t.Run(name, func(t *testing.T) {
			sp := sqlsplit.New(r, sqlsplit.SQLite())
			require.Equal(t, int64(0), sp.Offset())
			for _, end := range []string{"1;", "2;"} {
				_, err := sp.Next()
				require.NoError(t, err)
				require.Equal(t, int64(strings.Index(input, end)+len(end)), sp.Offset())
			}
			_, err := sp.Next()
			require.ErrorIs(t, err, io.EOF)
			require.Equal(t, int64(len(input)), sp.Offset())
		})
	}
}

func TestSplitter_Lead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rules  *sqlsplit.Rules
		script string
		want   [][2]string // The Lead and Text of each statement.
	}{
		{"hint", sqlsplit.Postgres(), "/*+ SeqScan(t) */ SELECT 1", [][2]string{{"/*+ SeqScan(t) */ ", "SELECT 1"}}},
		{
			"second", sqlsplit.Postgres(), "SELECT 1; -- b\nSELECT 2 -- c",
			[][2]string{{"", "SELECT 1;"}, {" -- b\n", "SELECT 2"}},
		},
		{"empty_stmts", sqlsplit.Postgres(), "/* a */;; SELECT 1", [][2]string{{" ", "SELECT 1"}}},
		{"bom", sqlsplit.Postgres(), "\uFEFF-- a\nSELECT 1", [][2]string{{"-- a\n", "SELECT 1"}}},
		{"no_break_space", sqlsplit.DuckDB(), "\u00A0SELECT 1", [][2]string{{"\u00A0", "SELECT 1"}}},
		{"delimiter", sqlsplit.MySQL(), "# a\nDELIMITER //\n# b\nSELECT 1//", [][2]string{{"# b\n", "SELECT 1"}}},
		{"version_comment", sqlsplit.MySQL(), " /*!40101 SELECT 1 */", [][2]string{{" ", "/*!40101 SELECT 1 */"}}},
		{"batch", sqlsplit.SQLServer(), "-- a\nSELECT 1", [][2]string{{"", "-- a\nSELECT 1"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got [][2]string
			for sp := sqlsplit.New(strings.NewReader(tc.script), tc.rules); ; {
				stmt, err := sp.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err)
				got = append(got, [2]string{stmt.Lead, stmt.Text})
			}
			require.Equal(t, tc.want, got)
		})
	}
}
