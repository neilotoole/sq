package cli_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// newScriptRun returns a TestRun whose active source is @new, a SQLite file
// that doesn't exist yet.
func newScriptRun(t *testing.T) *testrun.TestRun {
	t.Helper()
	return testrun.New(testh.New(t).Context, t, nil).Add(source.Source{
		Handle:   "@new",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "new.db")),
	})
}

// newDuckScriptRun is like newScriptRun, for DuckDB.
func newDuckScriptRun(t *testing.T) *testrun.TestRun {
	t.Helper()
	return testrun.New(testh.New(t).Context, t, nil).Add(source.Source{
		Handle: "@new",
		Location: location.Parse(drivertype.DuckDB,
			"duckdb://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "new.duckdb"))),
	})
}

// writeScript writes a script to a file named x.sql, and returns its path.
func writeScript(t *testing.T, script string) string {
	t.Helper()
	fpath := filepath.Join(tu.TempDir(t), "x.sql")
	require.NoError(t, os.WriteFile(fpath, []byte(script), 0o600))
	return fpath
}

// TestCmdSQL_Script_Sakila creates and fills a Sakila database. See gh430.
func TestCmdSQL_Script_Sakila(t *testing.T) {
	t.Parallel()
	tr := newScriptRun(t).Hush()
	const dir = "drivers/sqlite3/testdata/"
	require.NoError(t, tr.Exec("sql", "--script", proj.Abs(dir+"sqlite-sakila-schema.sql")))
	require.Equal(t, "79 statements executed, 0 rows affected\n", tr.Out.String())

	require.NoError(t, tr.Reset().Exec("sql", "--script", proj.Abs(dir+"sqlite-sakila-insert-data.sql")))
	require.Equal(t, "46291 statements executed, 46273 rows affected\n", tr.Out.String())

	require.NoError(t, tr.Reset().Exec("sql", "--csv", "--no-header", "SELECT count(*) FROM rental"))
	require.Equal(t, "16044\n", tr.Out.String())
}

// TestCmdSQL_Script_Sakila_DuckDB creates a Sakila database in DuckDB, and fills
// the first tables. DuckDB is slow at small INSERT statements, so running the
// whole data script would take about half a minute.
func TestCmdSQL_Script_Sakila_DuckDB(t *testing.T) {
	t.Parallel()
	const dir = "drivers/duckdb/testdata/"
	f, err := os.Open(proj.Abs(dir + "duckdb-sakila-insert-data.sql"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	var stmts []string
	for sp := sqlsplit.New(f, sqlsplit.DuckDB()); ; {
		stmt, err := sp.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		stmts = append(stmts, stmt.Text)
	}
	require.Len(t, stmts, 46291)
	data := strings.Join(stmts[:1000], "\n") + "\nCOMMIT;"

	tr := newDuckScriptRun(t).Hush()
	require.NoError(t, tr.Exec("sql", "--script", proj.Abs(dir+"duckdb-sakila-schema.sql")))
	require.Equal(t, "49 statements executed, 0 rows affected\n", tr.Out.String())
	require.NoError(t, tr.Reset().Exec("sql", "--script", writeScript(t, data)))
	require.Contains(t, tr.Out.String(), "1001 statements executed, ")

	require.NoError(t, tr.Reset().Exec("sql", "--csv", "--no-header", "SELECT count(*) FROM actor"))
	require.Equal(t, "200\n", tr.Out.String())
}

func TestCmdSQL_Script_DuckDB(t *testing.T) {
	t.Parallel()

	t.Run("results", func(t *testing.T) {
		t.Parallel()
		tr := newDuckScriptRun(t)
		require.NoError(t, tr.Exec("sql", "--csv", "--script", writeScript(t,
			"PRAGMA threads=2; CREATE TABLE t(a TEXT); INSERT INTO t VALUES ($$x;y$$), (E'\\';'); FROM t; SELECT 2 AS z;")))
		require.Equal(t, "a\nx;y\n';\nz\n2\n", tr.Out.String())
		require.Equal(t, "5 statements executed, 2 rows affected\n", tr.ErrOut.String())
	})

	t.Run("readonly", func(t *testing.T) {
		t.Parallel()
		tr := newDuckScriptRun(t)
		require.NoError(t, tr.Exec("sql", "CREATE TABLE t(a INT)"))
		err := tr.Reset().Exec("sql", "--readonly", "--script", writeScript(t, "FROM t;\nINSERT INTO t VALUES (1);"))
		require.ErrorContains(t, err, "sql: x.sql:2: statement 2 failed (1 completed): ")
		require.ErrorContains(t, err, "read-only")

		// These could write although the source is open read-only.
		other := filepath.ToSlash(filepath.Join(tu.TempDir(t), "other.duckdb"))
		err = tr.Reset().Exec("sql", "--readonly", "--script",
			writeScript(t, "SELECT 1;\nATTACH '"+other+"' (READ_WRITE);"))
		require.ErrorContains(t, err, "sql: x.sql:2: statement 2 failed (1 completed): ")
		require.ErrorContains(t, err, "attaches a database for writing")
		require.NoFileExists(t, other)
	})
}

func TestCmdSQL_Script_Stdin(t *testing.T) {
	t.Parallel()
	const script = "CREATE TABLE t(a);\nINSERT INTO t VALUES (1), (2);\n"

	t.Run("active_src", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).PipeStdin(script)
		require.NoError(t, tr.Exec("sql", "--script", "-"))
		require.Equal(t, "2 statements executed, 2 rows affected\n", tr.Out.String())
	})

	t.Run("dev_stdin", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).PipeStdin(script)
		require.NoError(t, tr.Exec("sql", "--script", "/dev/stdin"))
		require.Equal(t, "2 statements executed, 2 rows affected\n", tr.Out.String())
	})

	t.Run("src_flag", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).PipeStdin(script)
		require.NoError(t, tr.Exec("sql", "--src", "@new", "--script=-"))
		require.Equal(t, "2 statements executed, 2 rows affected\n", tr.Out.String())
	})

	t.Run("pipe", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t)
		pr, pw, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() { _ = pr.Close() })
		_, err = pw.WriteString(script)
		require.NoError(t, err)
		require.NoError(t, pw.Close())
		tr.Run.Stdin = pr
		require.NoError(t, tr.Exec("sql", "--script", "-"))
		require.Equal(t, "2 statements executed, 2 rows affected\n", tr.Out.String())
	})

	t.Run("readonly", func(t *testing.T) {
		t.Parallel()
		// The check applies to the active source, and not to stdin.
		th := testh.New(t)
		src := th.Source(sakila.Duck).Clone()
		src.Location = src.Location.WithText(src.Location.Reveal() + "?access_mode=READ_WRITE")
		tr := testrun.New(th.Context, t, nil).Add(*src).PipeStdin("SELECT 1;")
		require.ErrorContains(t, tr.Exec("sql", "--readonly", "--script", "-"), "sql: --readonly conflicts with")
	})

	t.Run("error_name", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).PipeStdin("\nnope;")
		require.EqualError(t, tr.Exec("sql", "--script", "-"),
			`sql: <stdin>:2: statement 1 failed (0 completed): near "nope": syntax error`)
	})
}

// TestCmdSQL_Script_PipedData verifies that when the script is in a file, stdin
// is still a data source.
func TestCmdSQL_Script_PipedData(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(proj.Abs(sakila.PathCSVActor))
	require.NoError(t, err)
	tr := newScriptRun(t).PipeStdin(string(data))
	require.NoError(t, tr.Exec("sql", "--csv", "--no-header",
		"--script", writeScript(t, "SELECT count(*) FROM data;")))
	require.Equal(t, "200\n", tr.Out.String())
}

func TestCmdSQL_Script_Results(t *testing.T) {
	t.Parallel()
	const script = "SELECT 1 AS x; PRAGMA shrink_memory; SELECT 2 AS z;"

	testCases := []struct {
		format  string
		want    string
		summary string
	}{
		{"--csv", "x\n1\nz\n2\n", "3 statements executed, 0 rows affected\n"},
		{"--text", "x\n1\nz\n2\n", "3 statements executed, 0 rows affected\n"},
		{"--tsv", "x\n1\nz\n2\n", "3 statements executed, 0 rows affected\n"},
		{"--raw", "12", "3 statements executed, 0 rows affected\n"},
		{"--jsona", "[1]\n[2]\n", "3 statements executed, 0 rows affected\n"},
		{"--jsonl", "{\"x\": 1}\n{\"z\": 2}\n", "3 statements executed, 0 rows affected\n"},
		{"--yaml", "- x: 1\n---\n- z: 2\n", "3 statements executed, 0 rows affected\n"},
		{
			"--markdown", "| x |\n| --- |\n| 1 |\n\n| z |\n| --- |\n| 2 |\n",
			"3 statements executed, 0 rows affected\n",
		},
		{
			"--json", "[\n  {\n    \"x\": 1\n  }\n]\n[\n  {\n    \"z\": 2\n  }\n]\n",
			"{\n  \"target\": \"@new\",\n  \"statements\": 3,\n  \"rows_affected\": 0\n}\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.format, func(t *testing.T) {
			t.Parallel()
			tr := newScriptRun(t)
			require.NoError(t, tr.Exec("sql", tc.format, "--script", writeScript(t, script)))
			require.Equal(t, tc.want, tr.Out.String())
			require.Equal(t, tc.summary, tr.ErrOut.String())
		})
	}
}

// TestCmdSQL_Script_ResultDocs has the formats in which each result is a document
// of its own.
func TestCmdSQL_Script_ResultDocs(t *testing.T) {
	t.Parallel()
	for format, start := range map[string]string{"--html": "<!doctype html>\n", "--xml": "<?xml version=\"1.0\"?>\n"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			var want strings.Builder
			for _, query := range []string{"SELECT 1 AS x;", "SELECT 2 AS z;"} {
				tr := newScriptRun(t)
				require.NoError(t, tr.Exec("sql", format, query))
				require.True(t, strings.HasPrefix(tr.Out.String(), start), tr.Out.String())
				want.WriteString(strings.TrimSuffix(tr.Out.String(), "\n") + "\n")
			}
			tr := newScriptRun(t)
			require.NoError(t, tr.Exec("sql", format, "--script", writeScript(t, "SELECT 1 AS x; SELECT 2 AS z;")))
			require.Equal(t, want.String(), tr.Out.String())
			require.Equal(t, "2 statements executed, 0 rows affected\n", tr.ErrOut.String())
		})
	}
}

// TestCmdSQL_Script_OutputFails verifies that the script stops if its output can't
// be written, as when it's piped to head, and doesn't go on to change data.
func TestCmdSQL_Script_OutputFails(t *testing.T) {
	t.Parallel()
	for _, format := range []string{
		"--text", "--csv", "--tsv", "--json", "--jsona", "--jsonl", "--yaml", "--markdown", "--html", "--xml", "--raw",
		"--xlsx",
	} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			tr := newScriptRun(t)
			tr.Run.Stdout = failWriter{err: errors.New("disk full")}
			err := tr.Exec("sql", format, "--script", writeScript(t, "CREATE TABLE t(a);\nSELECT 1;\nDROP TABLE t;"))
			require.ErrorContains(t, err, "sql: x.sql:2: statement 2 failed (1 completed): ")
			require.ErrorContains(t, err, "disk full")
			require.NoError(t, tr.Reset().Exec("sql", "SELECT * FROM t"), "t should still exist")
		})
	}
}

func TestCmdSQL_Script_XLSX(t *testing.T) {
	t.Parallel()
	out := filepath.Join(tu.TempDir(t), "out.xlsx")
	tr := newScriptRun(t)
	require.NoError(t, tr.Exec("sql", "--xlsx", "-o", out, "--script",
		writeScript(t, "PRAGMA foreign_keys(1); SELECT 1 AS x;")))
	fi, err := os.Stat(out)
	require.NoError(t, err)
	require.NotZero(t, fi.Size())

	err = tr.Reset().Exec("sql", "--xlsx", "-o", out, "--script", writeScript(t, "SELECT 1;\nSELECT 2;"))
	require.EqualError(t, err,
		"sql: x.sql:2: statement 2 failed (1 completed): xlsx output can't hold more than one result")
}

func TestCmdSQL_Script_ReadOnly(t *testing.T) {
	t.Parallel()
	tr := newScriptRun(t)
	require.NoError(t, tr.Exec("sql", "CREATE TABLE t(a)"))
	script := writeScript(t, "SELECT count(*) FROM t; CREATE TABLE u(a);")
	err := tr.Reset().Exec("sql", "--readonly", "--script", script)
	require.ErrorContains(t, err, "sql: x.sql:1: statement 2 failed (1 completed): ")
	require.ErrorContains(t, err, "readonly")
	require.NoError(t, tr.Reset().Exec("sql", "--csv", "--no-header", "SELECT name FROM sqlite_master"))
	require.Equal(t, "t\n", tr.Out.String())
}

func TestCmdSQL_Script_Document(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.CSVActor))
	require.NoError(t, tr.Exec("sql", "--csv", "--no-header",
		"--script", writeScript(t, "SELECT count(*) FROM data;")))
	require.Equal(t, "200\n", tr.Out.String())

	err := tr.Reset().Exec("sql", "--script", writeScript(t, "DELETE FROM data;"))
	require.EqualError(t, err, "sql: x.sql:1: statement 1 failed (0 completed): document source "+
		"@sakila_csv_actor (csv) is read-only: only queries are supported")
}

func TestCmdSQL_Script_Errors(t *testing.T) {
	t.Parallel()
	script := writeScript(t, "SELECT 1;")
	dir := tu.TempDir(t)

	testCases := []struct {
		name string
		args []string
		want string
	}{
		{"arg", []string{"--script", script, "SELECT 1"}, "sql: --script can't be used with a SQL argument"},
		{"empty_name", []string{"--script", ""}, "sql: invalid --script value: empty"},
		{"insert", []string{"--script", script, "--insert", "@new.t"}, "sql: --script can't be used with --insert"},
		{"dir", []string{"--script", dir}, "sql: " + dir + " is a directory"},
		{"no_stmts", []string{"--script", writeScript(t, "-- none")}, "sql: x.sql: no SQL statements"},
		{
			"fail",
			[]string{"--script", writeScript(t, "SELECT 1;\nnope;")},
			`sql: x.sql:2: statement 2 failed (1 completed): near "nope": syntax error`,
		},
		{
			"open_tx",
			[]string{"--script", writeScript(t, "BEGIN; CREATE TABLE t(a);")},
			"sql: x.sql: transaction not committed",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tr := newScriptRun(t)
			require.EqualError(t, tr.Exec(append([]string{"sql"}, tc.args...)...), tc.want)
			require.NotContains(t, tr.Out.String(), "executed")
		})
	}

	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		fpath := filepath.Join(dir, "missing.sql")
		err := newScriptRun(t).Exec("sql", "--script", fpath)
		require.ErrorIs(t, err, os.ErrNotExist)
		require.ErrorContains(t, err, fpath)
	})

	t.Run("unsupported", func(t *testing.T) {
		t.Parallel()
		// The source can't be opened, so the check must come first.
		tr := testrun.New(testh.New(t).Context, t, nil).Add(source.Source{
			Handle:   "@nope",
			Location: location.Parse(drivertype.MSSQL, "sqlserver://u:p@localhost:1?database=nope"),
		})
		require.EqualError(t, tr.Exec("sql", "--script", script), "sql: --script is not supported for sqlserver")
	})
}

// TestCmdSQL_Script_OutputIsScript verifies that --output can't overwrite the
// script before it runs.
func TestCmdSQL_Script_OutputIsScript(t *testing.T) {
	t.Parallel()
	const script = "SELECT 1 AS x;"
	const wantErr = "sql: --output is the same file as the script"

	// Each test case gets the script's path, and another path in the same dir
	// that doesn't exist.
	testCases := []struct {
		name string
		args func(t *testing.T, fpath, other string) []string
	}{
		{"same_path", func(_ *testing.T, fpath, _ string) []string {
			return []string{"--script", fpath, "-o", fpath}
		}},
		{"other_spelling", func(_ *testing.T, fpath, _ string) []string {
			sep := string(filepath.Separator)
			return []string{"--script", filepath.Dir(fpath) + sep + "." + sep + filepath.Base(fpath), "-o", fpath}
		}},
		{"hard_link", func(t *testing.T, fpath, other string) []string {
			t.Helper()
			require.NoError(t, os.Link(fpath, other))
			return []string{"--script", fpath, "--output", other}
		}},
		{"stdin", func(_ *testing.T, fpath, _ string) []string {
			return []string{"--script", "-", "-o", fpath}
		}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fpath := writeScript(t, script)
			args := tc.args(t, fpath, filepath.Join(filepath.Dir(fpath), "other.sql"))
			tr := newScriptRun(t)
			if tc.name == "stdin" {
				f, err := os.Open(fpath)
				require.NoError(t, err)
				t.Cleanup(func() { _ = f.Close() }) // Windows can't delete an open file.
				tr.Run.Stdin = f
			}
			require.EqualError(t, tr.Exec(append([]string{"sql"}, args...)...), wantErr)
			got, err := os.ReadFile(fpath)
			require.NoError(t, err)
			require.Equal(t, script, string(got))
		})
	}

	t.Run("dev_fd", func(t *testing.T) {
		t.Parallel()
		tu.SkipWindows(t, "Windows has no /dev/fd")
		fpath := writeScript(t, script)
		f, err := os.Open(fpath)
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })
		devFd := fmt.Sprintf("/dev/fd/%d", f.Fd())
		require.EqualError(t, newScriptRun(t).Exec("sql", "--script", devFd, "-o", fpath), wantErr)
		got, err := os.ReadFile(fpath)
		require.NoError(t, err)
		require.Equal(t, script, string(got))
	})

	t.Run("other_file", func(t *testing.T) {
		t.Parallel()
		out := writeScript(t, "old content")
		require.NoError(t, newScriptRun(t).Exec("sql", "--csv", "--script", writeScript(t, script), "-o", out))
		got, err := os.ReadFile(out)
		require.NoError(t, err)
		require.Equal(t, "x\n1\n", string(got))
	})
}
