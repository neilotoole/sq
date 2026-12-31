package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// newArgRun returns a TestRun whose active source has a table t, with one row.
func newArgRun(t *testing.T, tr *testrun.TestRun) *testrun.TestRun {
	t.Helper()
	require.NoError(t, tr.Exec("sql", "--script", writeScript(t, "CREATE TABLE t(a INT); INSERT INTO t VALUES (1);")))
	return tr.Reset()
}

// TestCmdSQL_Arg tests a SQL argument that has one or more statements.
func TestCmdSQL_Arg(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		args    []string
		want    string
		wantErr string // What's written to stderr.
	}{
		{
			"two_queries",
			[]string{"--csv", "SELECT 1 AS a; SELECT 2 AS b, 3 AS c"},
			"a\n1\nb,c\n2,3\n", "2 statements executed, 0 rows affected\n",
		},
		{
			"two_queries_json",
			[]string{"--json", "SELECT 1 AS a; SELECT 2 AS b, 3 AS c"},
			"[\n  {\n    \"a\": 1\n  }\n]\n[\n  {\n    \"b\": 2,\n    \"c\": 3\n  }\n]\n",
			"{\n  \"target\": \"@new\",\n  \"statements\": 2,\n  \"rows_affected\": 0\n}\n",
		},
		{
			"insert_then_query",
			[]string{"--csv", "INSERT INTO t VALUES (2); SELECT a FROM t"},
			"a\n1\n2\n", "2 statements executed, 1 row affected\n",
		},
		{
			"query_then_insert",
			[]string{"--csv", "SELECT a FROM t; INSERT INTO t VALUES (2);"},
			"a\n1\n", "2 statements executed, 1 row affected\n",
		},
		{
			"no_results",
			[]string{"INSERT INTO t VALUES (2); INSERT INTO t VALUES (3)"},
			"2 statements executed, 2 rows affected\n", "",
		},
		{
			"tx",
			[]string{"--csv", "BEGIN; INSERT INTO t VALUES (2); ROLLBACK; SELECT a FROM t"},
			"a\n1\n", "4 statements executed, 1 row affected\n",
		},
		{"one_with_semicolon", []string{"--csv", "SELECT a FROM t; -- b"}, "a\n1\n", ""},
		{"semicolons_in_string", []string{"--csv", "SELECT ';a;' AS a -- ; b\n/* ; */"}, "a\n;a;\n", ""},
		{"returning", []string{"--csv", "DELETE FROM t WHERE a = 1 RETURNING a"}, "a\n1\n", ""},
		{"insert", []string{"INSERT INTO t VALUES (2)"}, "1 row affected\n", ""},
		{
			"insert_json",
			[]string{"--json", "INSERT INTO t VALUES (2)"},
			"{\n  \"target\": \"@new\",\n  \"rows_affected\": 1\n}\n", "",
		},
		{
			"trigger",
			[]string{"CREATE TRIGGER r AFTER INSERT ON t BEGIN SELECT 1; SELECT 2; END"},
			"0 rows affected\n", "",
		},
		{"begin", []string{"BEGIN"}, "0 rows affected\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tr := newArgRun(t, newScriptRun(t))
			require.NoError(t, tr.Exec(append([]string{"sql"}, tc.args...)...))
			require.Equal(t, tc.want, tr.Out.String())
			require.Equal(t, tc.wantErr, tr.ErrOut.String())
		})
	}

	t.Run("duckdb", func(t *testing.T) {
		t.Parallel()
		tr := newArgRun(t, newDuckScriptRun(t))
		require.NoError(t, tr.Exec("sql", "--csv", "(SELECT 1 AS x)"))
		require.Equal(t, "x\n1\n", tr.Out.String())
		require.NoError(t, tr.Reset().Exec("sql", "--csv", "SET threads = 2; FROM t; DELETE FROM t RETURNING a"))
		require.Equal(t, "a\n1\na\n1\n", tr.Out.String())
	})
}

// TestCmdSQL_Arg_Block verifies that a block with semicolons in it, which MySQL's own
// client would need DELIMITER for, has all its results printed. Only MariaDB can run one
// without a procedure.
func TestCmdSQL_Arg_Block(t *testing.T) {
	t.Parallel()
	const createTemp = "CREATE TEMPORARY TABLE tmp(a INT); INSERT INTO tmp VALUES (1), (2); "

	for _, tc := range []struct {
		name string
		sql  string
		want string
	}{
		{"begin", "BEGIN NOT ATOMIC SELECT 1 AS a; SELECT 2 AS b; END", "a\n1\nb\n2\n"},
		{"begin_semicolon", "/* c; */ BEGIN NOT ATOMIC SELECT 1 AS a; SELECT 2 AS b; END;", "a\n1\nb\n2\n"},
		{"variable_end", "BEGIN NOT ATOMIC SET @end = 1; SELECT @end AS a; SELECT 2 AS b; END", "a\n1\nb\n2\n"},
		{"if", "IF 1 = 1 THEN SELECT 1 AS a; SELECT 2 AS b; END IF", "a\n1\nb\n2\n"},
		{"for", "FOR i IN 1..2 DO SELECT i AS a; END FOR", "a\n1\na\n2\n"},
		{
			"set_statement", "SET STATEMENT max_statement_time=60 FOR BEGIN NOT ATOMIC SELECT 1 AS a; SELECT 2 AS b; END",
			"a\n1\nb\n2\n",
		},
		{
			"changes_and_result", "BEGIN NOT ATOMIC " + createTemp + "DELETE FROM tmp WHERE a = 1; SELECT a FROM tmp; END",
			"a\n2\n",
		},
		// The driver can't get both the results and the number of affected rows.
		{"no_results", "BEGIN NOT ATOMIC " + createTemp + "END", "rows affected: unsupported\n"},
		{"no_results_if", "IF 1 = 1 THEN " + createTemp + "END IF", "rows affected: unsupported\n"},
		{
			"no_results_set_statement",
			"SET STATEMENT max_statement_time=60 FOR BEGIN NOT ATOMIC " + createTemp + "END",
			"rows affected: unsupported\n",
		},
		{
			"no_results_comment_before",
			"/* c */ SET STATEMENT max_statement_time=60 FOR BEGIN NOT ATOMIC " + createTemp + "END",
			"rows affected: unsupported\n",
		},
		{
			"no_results_comment_in",
			"SET /* c */ STATEMENT max_statement_time=60 FOR BEGIN NOT ATOMIC " + createTemp + "END",
			"rows affected: unsupported\n",
		},
		// These aren't blocks, even though they have a semicolon.
		{"set", "SET @a = ';'", "0 rows affected\n"},
		{
			"set_statement_into", "SET STATEMENT max_statement_time=60 FOR SELECT 1 INTO @a",
			"rows affected: unsupported\n",
		},
		{
			"set_statement_parens", "SET STATEMENT max_statement_time=60 FOR (SELECT 1) INTO @a",
			"rows affected: unsupported\n",
		},
		{"set_statement_set", "SET STATEMENT max_statement_time=60 FOR SET @a = ';'", "0 rows affected\n"},
		{
			"set_statement_create",
			"SET STATEMENT max_statement_time=60 FOR CREATE TEMPORARY TABLE tmp AS SELECT ';' AS a LIMIT 0",
			"0 rows affected\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.Maria))
			require.NoError(t, tr.Exec("sql", "--csv", tc.sql))
			require.Equal(t, tc.want, tr.Out.String())
			require.Empty(t, tr.ErrOut.String())
		})
	}

	t.Run("fails", func(t *testing.T) {
		t.Parallel()
		th := testh.New(t)
		tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.Maria))
		err := tr.Exec("sql", "--csv",
			"BEGIN NOT ATOMIC SELECT 1 AS a; SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'boom'; END")
		require.ErrorContains(t, err, "boom")
		require.Equal(t, "a\n1\n", tr.Out.String())
	})
}

// TestCmdSQL_Arg_Unsplit verifies that all the results are printed even if sq can't
// split the SQL. With NO_BACKSLASH_ESCAPES, the server doesn't agree with sq on where a
// string ends.
func TestCmdSQL_Arg_Unsplit(t *testing.T) {
	t.Parallel()
	const query = `SELECT 'x\' AS a; SELECT 2 AS b`

	for _, handle := range []string{sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(handle).Clone()
			loc := src.Location.Reveal()
			sep := "?"
			if strings.Contains(loc, "?") {
				sep = "&"
			}
			src.Location = src.Location.WithText(loc + sep + "multiStatements=true&sql_mode=NO_BACKSLASH_ESCAPES")
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

			require.NoError(t, tr.Exec("sql", "--csv", query))
			require.Equal(t, "a\nx\\\nb\n2\n", tr.Out.String())

			require.NoError(t, tr.Reset().Exec("sql", "--xlsx", query))
			require.Equal(t, []xlsxSheet{
				{"data", [][]string{{"a"}, {`x\`}}},
				{"data2", [][]string{{"b"}, {"2"}}},
			}, readXLSX(t, tr.Out.Bytes()))

			require.ErrorContains(t, tr.Reset().Exec("sql", "--csv", query+"; SELECT nope"), "nope")
			require.Equal(t, "a\nx\\\nb\n2\n", tr.Out.String())
		})
	}
}

// TestCmdSQL_Arg_UnsplitNoResults verifies that sq doesn't say that no rows are affected
// if it can't split the SQL, and gets no results. The comment isn't closed.
func TestCmdSQL_Arg_UnsplitNoResults(t *testing.T) {
	t.Parallel()
	tr := newArgRun(t, newScriptRun(t))
	require.NoError(t, tr.Exec("sql", "SELECT 1; INSERT INTO t VALUES (2) /* c"))
	require.Equal(t, "rows affected: unsupported\n", tr.Out.String())
	require.NoError(t, tr.Reset().Exec("sql", "--csv", "SELECT a FROM t"))
	require.Equal(t, "a\n1\n2\n", tr.Out.String())
}

func TestCmdSQL_Arg_Errors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		sql     string
		want    string
		wantOut string // What "SELECT a FROM t" returns afterward.
	}{
		{
			"second_of_three", "INSERT INTO t VALUES (2);\nSELECT nope; INSERT INTO t VALUES (3)",
			"sql: <sql>:2: statement 2 failed (1 completed): no such column: nope", "a\n1\n2\n",
		},
		{
			"open_tx", "BEGIN; INSERT INTO t VALUES (2)",
			"sql: <sql>: transaction not committed", "a\n1\n",
		},
		{"one", "SELECT nope", "SQL query against @new failed: SELECT nope: no such column: nope", "a\n1\n"},
		{
			// The database's error, and not that of the splitter.
			"unterminated", "SELECT 'abc",
			"SQL query against @new failed: SELECT 'abc: unrecognized token: \"'abc\"", "a\n1\n",
		},
		{"only_comment", "/* a */", "SQL string contains only comments or is invalid", "a\n1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tr := newArgRun(t, newScriptRun(t))
			require.EqualError(t, tr.Exec("sql", tc.sql), tc.want)
			require.NoError(t, tr.Reset().Exec("sql", "--csv", "SELECT a FROM t"))
			require.Equal(t, tc.wantOut, tr.Out.String())
		})
	}
}

// TestCmdSQL_Arg_ClientData verifies that sq refuses a statement whose data the client has
// to send, or to save. If it's sent, the database can wait forever, or the data is lost.
// If one that uses table nope were sent, the error would be that nope doesn't exist, so
// the test can't hang.
func TestCmdSQL_Arg_ClientData(t *testing.T) {
	const (
		noCopyOut = "sql: COPY ... TO STDOUT is not supported"
		noOutfile = "sql: INTO OUTFILE is not supported"
		noInfile  = "sql: INSERT ... FROM INFILE is not supported"
	)
	for _, tc := range []struct {
		name   string
		handle string
		sql    string
		want   string
	}{
		{"copy_out", sakila.Pg, "COPY nope TO STDOUT", noCopyOut},
		{"copy_from_out", sakila.Pg, "COPY nope.from TO STDOUT", noCopyOut},
		{"copy_query_out", sakila.Pg, "COPY (SELECT 1 AS a) TO STDOUT;", noCopyOut},
		{"copy_in", sakila.Pg, "COPY nope FROM STDIN", "sql: unterminated COPY data"},
		{"outfile", sakila.CH, "SELECT 1 AS a INTO OUTFILE 'a.csv'", noOutfile},
		{"infile", sakila.CH, "INSERT INTO nope FROM INFILE 'a.csv' FORMAT CSV", noInfile},
		{
			"input", sakila.CH, "INSERT INTO nope SELECT a FROM input('a Int8') FORMAT CSV",
			"sql: INSERT with input() is not supported",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(tc.handle)
			destPath := filepath.Join(tu.TempDir(t), "dest.db")
			dest := source.Source{
				Handle:   "@dest",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(destPath)),
			}
			badDest := source.Source{
				Handle:   "@bad_dest",
				Location: location.Parse(drivertype.Pg, "postgres://u:p@127.0.0.1:invalid/sakila"),
			}
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src, dest, badDest)
			require.EqualError(t, tr.Exec("sql", "--src", src.Handle, tc.sql), tc.want)
			require.Empty(t, tr.Out.String())
			err := tr.Reset().Exec("sql", "--src", src.Handle, "--insert=@dest.out", tc.sql)
			require.EqualError(t, err, tc.want)
			_, err = os.Stat(destPath)
			require.ErrorIs(t, err, os.ErrNotExist)
			// This destination would be opened before the source, and that fails.
			err = tr.Reset().Exec("sql", "--src", src.Handle, "--insert=@bad_dest.out", tc.sql)
			require.EqualError(t, err, tc.want)
		})
	}
}

// TestCmdSQL_Arg_Insert verifies that --insert refuses several statements before it
// runs any, or opens the destination.
func TestCmdSQL_Arg_Insert(t *testing.T) {
	t.Parallel()
	destPath := filepath.Join(tu.TempDir(t), "dest.db")
	tr := newArgRun(t, newScriptRun(t)).Add(source.Source{
		Handle:   "@dest",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(destPath)),
	})
	err := tr.Exec("sql", "--src=@new", "--insert=@dest.out", "DELETE FROM t; SELECT 1")
	require.EqualError(t, err, "sql: --insert can't be used with several statements")
	_, err = os.Stat(destPath)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, tr.Reset().Exec("sql", "--src=@new", "--csv", "SELECT a FROM t;"))
	require.Equal(t, "a\n1\n", tr.Out.String())
}
