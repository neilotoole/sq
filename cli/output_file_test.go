package cli_test

import (
	"context"
	"os"
	"path/filepath"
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

// TestOutputFile_IsDatabase verifies that --output can't replace the database of
// a source in the config.
func TestOutputFile_IsDatabase(t *testing.T) {
	const envar = "SQ_TEST_OUTPUT_DB"
	th := testh.New(t)
	csvSrc := th.Source(sakila.CSVActor)

	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		typ, prefix, name := drivertype.SQLite, "sqlite3://", "sakila.db"
		if handle == sakila.Duck {
			typ, prefix, name = drivertype.DuckDB, "duckdb://", "sakila.duckdb"
		}

		t.Run(typ.String(), func(t *testing.T) {
			// Each test case returns the source's location, and the output path.
			testCases := []struct {
				name string
				fn   func(t *testing.T, db string) (loc, out string)
			}{
				{"same_path", func(_ *testing.T, db string) (string, string) {
					return prefix + db, db
				}},
				{"params", func(_ *testing.T, db string) (string, string) {
					return prefix + db + "?x=y", db
				}},
				{"symlink", func(t *testing.T, db string) (string, string) {
					t.Helper()
					link := filepath.Join(tu.TempDir(t), "link.csv")
					if err := os.Symlink(db, link); err != nil {
						t.Skipf("can't create symlink: %v", err)
					}
					return prefix + db, link
				}},
				{"placeholder", func(t *testing.T, db string) (string, string) {
					t.Helper()
					t.Setenv(envar, db)
					return "${env:" + envar + "}", db
				}},
				{"uri", func(t *testing.T, db string) (string, string) {
					t.Helper()
					if typ != drivertype.SQLite {
						t.Skip("only for SQLite")
					}
					return prefix + "file:" + filepath.ToSlash(db), db
				}},
			}
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					db := filepath.Join(tu.TempDir(t), name)
					// The check doesn't open the database.
					require.NoError(t, os.WriteFile(db, []byte("database"), 0o600))
					loc, out := tc.fn(t, db)
					src := source.Source{Handle: "@db", Location: location.Parse(typ, loc)}
					const wantErr = "--output is the database file of source @db"

					for _, args := range [][]string{
						{"slq", "@db.actor", "--csv"},
						{"slq", csvSrc.Handle + ".data", "--csv"}, // Doesn't read @db.
						{"inspect", csvSrc.Handle},
						{"config", "export"},
					} {
						tr := testrun.New(th.Context, t, nil).Hush().Add(src, *csvSrc)
						require.EqualError(t, tr.Exec(append(args, "-o", out)...), wantErr)
						requireOnlyFile(t, db, "database")
					}
				})
			}
		})
	}
}

// TestCmdDBDump_OutputFile verifies that a failed dump leaves the --output file
// unchanged, and a successful one replaces it.
func TestCmdDBDump_OutputFile(t *testing.T) {
	tu.SkipWindows(t, "uses shell scripts as the dump tools")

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
			require.Error(t, tr.Exec("db", "dump", name, "@pg", "-o", fpath))
			requireOnlyFile(t, fpath, oldOutput)

			setExitCode("0")
			require.NoError(t, tr.Reset().Exec("db", "dump", name, "@pg", "-o", fpath))
			requireOnlyFile(t, fpath, "dump\n")

			// The printed command has the user's path.
			require.NoError(t, tr.Reset().Exec("db", "dump", name, "@pg", "-o", fpath, "--print"))
			require.Contains(t, tr.Out.String(), fpath)
		})
	}
}
