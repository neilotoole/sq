package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

const oldOutput = "old report\n"

// writeOldOutput writes a file for --output to replace, in its own dir.
func writeOldOutput(t *testing.T) string {
	t.Helper()
	fpath := filepath.Join(tu.TempDir(t), "out.csv")
	require.NoError(t, os.WriteFile(fpath, []byte(oldOutput), 0o600))
	return fpath
}

// requireOnlyFile requires that fpath has the wanted content, and is the only
// file in its dir: that is, there's no temp file left.
func requireOnlyFile(t *testing.T, fpath, want string) {
	t.Helper()
	got, err := os.ReadFile(fpath)
	require.NoError(t, err)
	require.Equal(t, want, string(got))
	entries, err := os.ReadDir(filepath.Dir(fpath))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

// TestOutputFile_CommandFails verifies that --output leaves an existing file
// unchanged, and creates no file, if the command fails.
func TestOutputFile_CommandFails(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name string
		args []string
	}{
		{"syntax_error", []string{"slq", sakila.SL3 + ".actor | nope("}},
		{"no_such_table", []string{"slq", sakila.SL3 + ".actr"}},
		{"fails_partway", []string{
			"sql", "SELECT abs(CASE WHEN actor_id=150 THEN -9223372036854775807-1 ELSE actor_id END) AS n FROM actor",
		}},
		{"unknown_theme", []string{"slq", sakila.SL3 + ".actor", "--theme", "no_such_theme"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.SL3))

			fpath := writeOldOutput(t)
			require.Error(t, tr.Exec(append(tc.args, "--csv", "-o", fpath)...))
			requireOnlyFile(t, fpath, oldOutput)

			dir := tu.TempDir(t)
			require.Error(t, tr.Reset().Exec(append(tc.args, "--csv", "-o", filepath.Join(dir, "new.csv"))...))
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
}

func TestOutputFile_Canceled(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.SL3))
	ctx, cancel := context.WithCancel(tr.Context)
	cancel()
	tr.Context = ctx

	fpath := writeOldOutput(t)
	require.ErrorIs(t, tr.Exec("slq", ".actor", "--csv", "-o", fpath), context.Canceled)
	requireOnlyFile(t, fpath, oldOutput)
}

// TestOutputFile_IsInput verifies that --output can be a file that the command
// reads, as with "sort -o".
func TestOutputFile_IsInput(t *testing.T) {
	t.Parallel()
	const people = "name,age\nalice,40\nbob,50\n"
	const query = `.data | where(.age > 45)`
	const want = "name,age\nbob,50\n"

	t.Run("source", func(t *testing.T) {
		t.Parallel()
		fpath := writeOldOutput(t)
		require.NoError(t, os.WriteFile(fpath, []byte(people), 0o600))
		tr := testrun.New(t.Context(), t, nil).Hush().Add(source.Source{
			Handle:   "@people",
			Location: location.Parse(drivertype.CSV, fpath),
		})
		require.NoError(t, tr.Exec("slq", "@people"+query, "--csv", "-o", fpath))
		requireOnlyFile(t, fpath, want)

		// Read it back, to check that the ingest cache notices the change.
		require.NoError(t, tr.Reset().Exec("slq", "@people.data", "--csv"))
		require.Equal(t, want, tr.Out.String())
	})

	t.Run("stdin", func(t *testing.T) {
		t.Parallel()
		tu.SkipWindows(t, "Windows can't replace a file that the shell has open")
		fpath := writeOldOutput(t)
		require.NoError(t, os.WriteFile(fpath, []byte(people), 0o600))
		f, err := os.Open(fpath)
		require.NoError(t, err)
		defer f.Close()
		tr := testrun.New(t.Context(), t, nil).Hush()
		tr.Run.Stdin = f
		require.NoError(t, tr.Exec("slq", query, "--ingest.driver", "csv", "--csv", "-o", fpath))
		requireOnlyFile(t, fpath, want)
	})
}

// TestOutputFile_IsDatabase verifies that --output can't replace a SQLite or
// DuckDB database, whether or not it's a source.
func TestOutputFile_IsDatabase(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	csvSrc := th.Source(sakila.CSVActor)

	for _, tc := range []struct {
		typ     drivertype.Type
		file    string
		prefix  string
		wantErr string
	}{
		{drivertype.SQLite, sakila.PathSL3, "sqlite3://", "--output is an existing SQLite database"},
		{drivertype.DuckDB, sakila.PathDuck, "duckdb://", "--output is an existing DuckDB database"},
	} {
		t.Run(tc.typ.String(), func(t *testing.T) {
			t.Parallel()
			want, err := os.ReadFile(proj.Abs(tc.file))
			require.NoError(t, err)
			db := filepath.Join(tu.TempDir(t), "data.db")
			require.NoError(t, os.WriteFile(db, want, 0o600))
			src := source.Source{Handle: "@db", Location: location.Parse(tc.typ, tc.prefix+db)}

			requireRefused := func(t *testing.T, tr *testrun.TestRun, args ...string) {
				t.Helper()
				require.EqualError(t, tr.Exec(args...), tc.wantErr)
				got, err := os.ReadFile(db)
				require.NoError(t, err)
				require.True(t, bytes.Equal(want, got), "database changed")
			}
			newRun := func(t *testing.T, srcs ...source.Source) *testrun.TestRun {
				t.Helper()
				return testrun.New(th.Context, t, nil).Hush().Add(srcs...)
			}

			t.Run("source", func(t *testing.T) {
				requireRefused(t, newRun(t, src), "slq", "@db.actor", "--csv", "-o", db)
			})
			t.Run("not_source", func(t *testing.T) {
				requireRefused(t, newRun(t, *csvSrc), "slq", ".data", "--csv", "-o", db)
				requireRefused(t, newRun(t, *csvSrc), "inspect", "-o", db)
			})
			t.Run("config_export", func(t *testing.T) {
				requireRefused(t, newRun(t, *csvSrc), "config", "export", "-o", db)
				// The command trims the path.
				requireRefused(t, newRun(t, *csvSrc), "config", "export", "-o", db+" ")
			})
			t.Run("stdin", func(t *testing.T) {
				f, err := os.Open(db)
				require.NoError(t, err)
				defer f.Close()
				tr := newRun(t)
				tr.Run.Stdin = f
				requireRefused(t, tr, "slq", ".actor", "--csv", "-o", db)
			})
			t.Run("symlink", func(t *testing.T) {
				link := filepath.Join(tu.TempDir(t), "link.csv")
				if err := os.Symlink(db, link); err != nil {
					t.Skipf("can't create symlink: %v", err)
				}
				requireRefused(t, newRun(t, src), "slq", "@db.actor", "--csv", "-o", link)
			})
			t.Run("created_by_command", func(t *testing.T) {
				newDB := filepath.Join(tu.TempDir(t), "new.db")
				newSrc := source.Source{Handle: "@new", Location: location.Parse(tc.typ, tc.prefix+newDB)}
				tr := newRun(t, *csvSrc, newSrc)
				err := tr.Exec("slq", csvSrc.Handle+".data", "--insert", "@new.actor", "-o", newDB)
				require.EqualError(t, err, tc.wantErr)
				require.NoError(t, tr.Reset().Exec("slq", "@new.actor | count", "--csv", "--no-header"))
				require.Equal(t, strconv.Itoa(sakila.TblActorCount), strings.TrimSpace(tr.Out.String()))
			})
		})
	}
}

// TestConfigExport_OutputSymlink verifies that "config export" replaces the file
// that a symlink points to, and not the symlink.
func TestConfigExport_OutputSymlink(t *testing.T) {
	t.Parallel()
	fpath := writeOldOutput(t)
	link := filepath.Join(tu.TempDir(t), "link.yml")
	if err := os.Symlink(fpath, link); err != nil {
		t.Skipf("can't create symlink: %v", err)
	}
	require.NoError(t, testrun.New(t.Context(), t, nil).Hush().Exec("config", "export", "-o", link))
	fi, err := os.Lstat(link)
	require.NoError(t, err)
	require.NotZero(t, fi.Mode()&os.ModeSymlink)
	got, err := os.ReadFile(fpath)
	require.NoError(t, err)
	require.Contains(t, string(got), "config.version")
}

// TestCmdDBDump_OutputFile verifies that a failed dump leaves the --output file
// unchanged, and a successful one replaces it.
func TestCmdDBDump_OutputFile(t *testing.T) {
	tu.SkipWindows(t, "uses shell scripts as the dump tools")
	tu.IsolatePostgres(t)

	// Both tools write to the file named by the arg after -f, as pg_dump does,
	// whether or not they then fail.
	bin := tu.TempDir(t)
	setExitCode := func(code string) {
		script := "#!/bin/sh\nwhile [ $# -gt 0 ]; do [ \"$1\" = -f ] && out=$2; shift; done\n" +
			"echo dump > \"$out\"\nexit " + code + "\n"
		for _, name := range []string{"pg_dump", "pg_dumpall"} {
			require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700))
		}
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))

	src := source.Source{
		Handle:   "@pg",
		Location: location.Parse(drivertype.Pg, "postgres://alice:pw@localhost/sakila"),
	}
	for _, name := range []string{"catalog", "cluster"} {
		t.Run(name, func(t *testing.T) {
			fpath := writeOldOutput(t)
			setExitCode("1")
			tr := testrun.New(t.Context(), t, nil).Hush().Add(src)
			require.ErrorContains(t, tr.Exec("db", "dump", name, "@pg", "-o", fpath), "exit status 1")
			requireOnlyFile(t, fpath, oldOutput)

			setExitCode("0")
			require.NoError(t, tr.Reset().Exec("db", "dump", name, "@pg", "-o", fpath))
			requireOnlyFile(t, fpath, "dump\n")

			// The tool follows "link/..", so the check must too.
			dir := tu.TempDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
			link := filepath.Join(tu.TempDir(t), "link")
			require.NoError(t, os.Symlink(filepath.Join(dir, "sub"), link))
			db := filepath.Join(dir, "x.db")
			const header = "SQLite format 3\x00"
			require.NoError(t, os.WriteFile(db, []byte(header), 0o600))
			err := tr.Reset().Exec("db", "dump", name, "@pg", "-o", link+"/../x.db")
			require.EqualError(t, err, "--output is an existing SQLite database")
			got, err := os.ReadFile(db)
			require.NoError(t, err)
			require.Equal(t, header, string(got))

			// A failed dump doesn't remove a named pipe.
			pipe := filepath.Join(dir, "pipe")
			require.NoError(t, exec.Command("mkfifo", pipe).Run())
			f, err := os.OpenFile(pipe, os.O_RDWR, 0) // So that the tool doesn't block.
			require.NoError(t, err)
			defer f.Close()
			setExitCode("1")
			require.ErrorContains(t, tr.Reset().Exec("db", "dump", name, "@pg", "-o", pipe), "exit status 1")
			fi, err := os.Lstat(pipe)
			require.NoError(t, err)
			require.NotZero(t, fi.Mode()&os.ModeNamedPipe)

			// The printed command has the user's path.
			require.NoError(t, tr.Reset().Exec("db", "dump", name, "@pg", "-o", fpath, "--print"))
			require.Contains(t, tr.Out.String(), fpath)
		})
	}
}

// TestOutputFile_CanceledAfterWrite verifies that if the user interrupts sq too late to
// stop a write, but before the --output file is in place, the error doesn't suggest that
// nothing was saved.
func TestOutputFile_CanceledAfterWrite(t *testing.T) {
	t.Parallel()
	const canceled, maybeSaved = "canceled", "canceled: the write may have been saved"
	for _, tc := range []struct {
		typ   drivertype.Type
		query string
		want  string
	}{
		{drivertype.SQLite, "SELECT 1", canceled},
		{drivertype.SQLite, "CREATE TABLE a (b INT)", maybeSaved},
		{drivertype.SQLite, "INSERT INTO t VALUES (1) RETURNING a", maybeSaved},
		{drivertype.SQLite, "PRAGMA busy_timeout = 5000", canceled},
		{drivertype.SQLite, "PRAGMA journal_mode(WAL)", maybeSaved},
		{drivertype.SQLite, `PRAGMA main."optimize"`, maybeSaved},
		// The comment isn't closed, so sq can't split it into statements.
		{drivertype.SQLite, "SELECT 1; CREATE TABLE a (b INT) /* c", maybeSaved},
		{drivertype.SQLite, "WITH x AS (SELECT 1 AS a) INSERT INTO t SELECT a FROM x RETURNING a /* c", maybeSaved},

		{drivertype.DuckDB, "EXPLAIN ANALYZE SELECT 1", canceled},
		{drivertype.DuckDB, "SELECT CAST(copy AS VARCHAR) FROM (SELECT 1 AS copy)", canceled},
		{drivertype.DuckDB, "EXPLAIN ANALYSE INSERT INTO t VALUES (1)", maybeSaved},
		{drivertype.DuckDB, "WITH x AS (INSERT INTO t VALUES (1) RETURNING a) SELECT a FROM x", maybeSaved},
	} {
		t.Run(tc.typ.String()+"/"+tc.query, func(t *testing.T) {
			t.Parallel()
			src := newFileSource(t, "@new", tc.typ)
			require.NoError(t, testrun.New(t.Context(), t, nil).Add(*src).Exec("sql", "CREATE TABLE t (a INT)"))
			requireCanceledOutput(t, src, tc.query, tc.want)
		})
	}
}

// newFileSource returns a source of type typ, SQLite or DuckDB, whose file doesn't exist.
func newFileSource(t *testing.T, handle string, typ drivertype.Type) *source.Source {
	t.Helper()
	fpath := filepath.ToSlash(filepath.Join(tu.TempDir(t), "new.db"))
	return &source.Source{Handle: handle, Location: location.Parse(typ, typ.String()+"://"+fpath)}
}

// TestCmdSQL_Insert_CanceledAfterWrite verifies that if the query of an --insert also
// writes, and the user interrupts sq while it's still inserting the rows, the error says
// that the write may have been saved. The rows are gone from the source then.
func TestCmdSQL_Insert_CanceledAfterWrite(t *testing.T) {
	t.Parallel()
	for query, want := range map[string]string{
		"SELECT a FROM t":           "canceled",
		"DELETE FROM t RETURNING a": "canceled: the write may have been saved",
	} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			src, dest := newFileSource(t, "@src", drivertype.SQLite), newFileSource(t, "@dest", drivertype.SQLite)
			exec := func(ctx context.Context, args ...string) (*testrun.TestRun, error) {
				tr := testrun.New(ctx, t, nil).Hush().Add(*src, *dest)
				return tr, tr.Exec(args...)
			}
			const numbers = "WITH RECURSIVE x(a) AS (SELECT 1 UNION ALL SELECT a + 1 FROM x WHERE a < 300) "
			for handle, stmts := range map[string][]string{
				"@src": {"CREATE TABLE t (a INT)", numbers + "INSERT INTO t SELECT a FROM x"},
				// Each insert takes several milliseconds or more, so all of them take long.
				"@dest": {
					"CREATE TABLE t (a INT)", "CREATE TABLE n (a INT)", numbers + "INSERT INTO n SELECT a FROM x",
					"CREATE TRIGGER slow BEFORE INSERT ON t BEGIN " +
						"SELECT COUNT(*) FROM n x, n y, n z WHERE x.a + y.a + z.a = 1 AND z.a < 50; END",
				},
			} {
				for _, stmt := range stmts {
					_, err := exec(t.Context(), "sql", "--src", handle, stmt)
					require.NoError(t, err)
				}
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			errCh := make(chan error, 1)
			go func() {
				_, err := exec(ctx, "sql", "--src", "@src", "--insert", "@dest.t", query)
				errCh <- err
			}()
			srcPath := strings.TrimPrefix(src.Location.Reveal(), "sqlite3://")
			destPath := strings.TrimPrefix(dest.Location.Reveal(), "sqlite3://")
			require.Eventually(t, func() bool {
				_, err := os.Stat(destPath + "-journal") // It exists while rows are inserted.
				return err == nil
			}, time.Minute, 5*time.Millisecond)
			if strings.HasPrefix(query, "DELETE") {
				// SQLite commits the DELETE once sq has read all of its rows.
				db, err := sql.Open("sqlite3", "file:"+srcPath+"?mode=ro")
				require.NoError(t, err)
				defer func() { require.NoError(t, db.Close()) }()
				require.Eventually(t, func() bool {
					n := -1
					return db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM t").Scan(&n) == nil && n == 0
				}, time.Minute, 20*time.Millisecond)
				time.Sleep(100 * time.Millisecond) // Let sq notice that the query has completed.
			}
			cancel()
			err := <-errCh
			require.ErrorIs(t, err, context.Canceled)
			require.EqualError(t, cli.HumanizeError(err), want)

			tr, err := exec(t.Context(), "sql", "--src", "@dest", "--csv", "--no-header", "SELECT COUNT(*) FROM t")
			require.NoError(t, err)
			require.Equal(t, "0", strings.TrimSpace(tr.Out.String()), "it was interrupted too late")
		})
	}
}

// TestOutputFile_CanceledAfterResults is like TestOutputFile_CanceledAfterWrite, for
// statements that return results, and can change something without a count of it. These
// don't change anything that lasts.
func TestOutputFile_CanceledAfterResults(t *testing.T) {
	t.Parallel()
	// These look like writes, but aren't.
	reads := map[string][]string{
		sakila.My: {"EXPLAIN FORMAT=JSON UPDATE actor SET first_name = 'a' WHERE actor_id = 1"},
		sakila.Pg: {
			"EXPLAIN UPDATE actor SET first_name = 'a' WHERE actor_id = 1",
			"SELECT x.update AS delete FROM (SELECT 1 AS update) x",
		},
		sakila.Ora: {"WITH FUNCTION f(a INT) RETURN INT IS BEGIN RETURN a; END; SELECT f(1) AS a FROM dual"},
	}
	for handle, queries := range map[string][]string{
		sakila.Maria: {
			"CALL film_in_stock(1, 1, @a)",
			"BEGIN NOT ATOMIC CREATE TEMPORARY TABLE tmp(a INT); INSERT INTO tmp VALUES (1); SELECT a FROM tmp; END",
		},
		sakila.My: {"CALL film_in_stock(1, 1, @a)"},
		sakila.Pg: {
			"WITH x AS (DELETE FROM actor WHERE false RETURNING actor_id) SELECT COUNT(*) FROM x",
			`EXPLAIN ("analyze") DELETE FROM actor WHERE false`,
		},
		sakila.MS:  {"EXEC sp_executesql N'SELECT 1 AS a'"},
		sakila.Ora: {"DECLARE c SYS_REFCURSOR; BEGIN OPEN c FOR SELECT 1 AS a FROM dual; DBMS_SQL.RETURN_RESULT(c); END;"},
	} {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			src := testh.New(t).Source(handle)
			for _, query := range queries {
				requireCanceledOutput(t, src, query, "canceled: the write may have been saved")
			}
			for _, query := range append(reads[handle], "SELECT actor_id FROM actor") {
				requireCanceledOutput(t, src, query, "canceled")
			}
		})
	}
}

// requireCanceledOutput requires that "sq sql query" fails with the wanted error if the
// user interrupts it just before its --output file is put in place.
func requireCanceledOutput(t *testing.T, src *source.Source, query, want string) {
	t.Helper()
	fpath := writeOldOutput(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tr := testrun.New(ctx, t, nil).Add(*src)
	tr.Run.Cleanup.Add(cancel) // It runs just before the file is put in place.

	err := tr.Exec("sql", "--output", fpath, query)
	require.ErrorIs(t, err, context.Canceled)
	require.EqualError(t, cli.HumanizeError(err), want)
	requireOnlyFile(t, fpath, oldOutput)
}
