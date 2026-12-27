package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestFlagActiveSchema_DocumentSource verifies that --src.schema on a
// document source is rejected with an error naming the source and the flag,
// for the query command, sql, inspect and db exec. See
// https://github.com/neilotoole/sq/issues/1803.
func TestFlagActiveSchema_DocumentSource(t *testing.T) {
	t.Parallel()

	handles := []string{sakila.CSVActor, sakila.XLSXSubset}
	// The map key is the subtest name; the value is the --src.schema value.
	vals := map[string]string{"main": "main", "foo": "foo", "default.main": "default.main", "empty": ""}
	cmds := map[string]func(handle, flagArg string) []string{
		"slq": func(handle, flagArg string) []string {
			return []string{"--src", handle, flagArg, ".data | .[0:1]"}
		},
		"sql": func(handle, flagArg string) []string {
			return []string{"sql", "--src", handle, flagArg, "SELECT 1"}
		},
		"inspect": func(handle, flagArg string) []string {
			return []string{"inspect", flagArg, handle}
		},
		"db_exec": func(handle, flagArg string) []string {
			return []string{"db", "exec", handle, flagArg, "--command", "SELECT 1", "--print"}
		},
	}

	for _, handle := range handles {
		for valName, val := range vals {
			for cmdName, argsFn := range cmds {
				t.Run(handle+"/"+valName+"/"+cmdName, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src := th.Source(handle)
					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

					err := tr.Exec(argsFn(src.Handle, "--src.schema="+val)...)
					require.Error(t, err)
					require.Equal(t,
						src.Handle+": driver {"+src.Type.String()+"} does not support --src.schema",
						err.Error())
				})
			}
		}
	}
}

// TestFlagActiveSchema_Stdin verifies which source --src.schema applies to
// when data is piped in: the --src source, else @stdin if the query reads the
// active source, else the source the query names.
func TestFlagActiveSchema_Stdin(t *testing.T) {
	t.Parallel()

	const csvErr = source.StdinHandle + ": driver {csv} does not support --src.schema"

	testCases := []struct {
		name string
		// active, if non-empty, is the handle of the configured active source.
		active string
		// fpath is the file piped on stdin, relative to the project root.
		fpath string
		args  []string
		// wantErr is the expected error, or empty if the command must succeed.
		wantErr string
	}{
		{
			name:    "csv/slq/no_active",
			fpath:   sakila.PathCSVActor,
			args:    []string{"--src.schema=main", ".data | .[0:1]", "--ingest.driver=csv"},
			wantErr: csvErr,
		},
		{
			name:    "csv/slq/sl3_active",
			active:  sakila.SL3,
			fpath:   sakila.PathCSVActor,
			args:    []string{"--src.schema=main", ".data | .[0:1]", "--ingest.driver=csv"},
			wantErr: csvErr,
		},
		{
			name:    "csv/slq/sl3_active_bad_schema",
			active:  sakila.SL3,
			fpath:   sakila.PathCSVActor,
			args:    []string{"--src.schema=nope", ".data", "--ingest.driver=csv"},
			wantErr: csvErr,
		},
		{
			name:    "csv/sql/no_active",
			fpath:   sakila.PathCSVActor,
			args:    []string{"sql", "--src.schema=main", "SELECT 1", "--ingest.driver=csv"},
			wantErr: csvErr,
		},
		{
			name:    "csv/sql/sl3_active",
			active:  sakila.SL3,
			fpath:   sakila.PathCSVActor,
			args:    []string{"sql", "--src.schema=main", "SELECT 1", "--ingest.driver=csv"},
			wantErr: csvErr,
		},
		{
			name:    "csv/inspect/no_active",
			fpath:   sakila.PathCSVActor,
			args:    []string{"inspect", "--src.schema=main", "--ingest.driver=csv"},
			wantErr: csvErr,
		},
		{
			// --src names the source, so --src.schema applies to it, not to @stdin.
			name:   "csv/slq/src_flag",
			active: sakila.SL3,
			fpath:  sakila.PathCSVActor,
			args: []string{
				"--src", sakila.SL3, "--src.schema=nope", ".actor", "--ingest.driver=csv",
			},
			wantErr: sakila.SL3 + ": schema {nope} doesn't exist or not referenceable",
		},
		{
			// With --src, the schema is checked before stdin detection, which
			// validates --ingest.driver, so the bad schema is reported, not the
			// bogus ingest driver.
			name:   "csv/slq/src_flag_before_stdin",
			active: sakila.SL3,
			fpath:  sakila.PathCSVActor,
			args: []string{
				"--src", sakila.SL3, "--src.schema=nope", ".actor", "--ingest.driver=bogus",
			},
			wantErr: sakila.SL3 + ": schema {nope} doesn't exist or not referenceable",
		},
		{
			// @stdin is the active source while data is piped in, but the
			// query reads only @sakila_sl3, so the flag applies to that.
			name:   "csv/slq/query_names_other_source",
			active: sakila.SL3,
			fpath:  sakila.PathCSVActor,
			args:   []string{"--src.schema=main", sakila.SL3 + ".actor | .[0:1]", "--ingest.driver=csv"},
		},
		{
			name:    "csv/slq/query_names_other_source_bad_schema",
			active:  sakila.SL3,
			fpath:   sakila.PathCSVActor,
			args:    []string{"--src.schema=nope", sakila.SL3 + ".actor | .[0:1]", "--ingest.driver=csv"},
			wantErr: sakila.SL3 + ": schema {nope} doesn't exist or not referenceable",
		},
		{
			name:  "sl3/slq/no_active",
			fpath: sakila.PathSL3,
			args:  []string{"--src.schema=main", ".actor | .[0:1]"},
		},
		{
			name:    "sl3/slq/no_active_bad_schema",
			fpath:   sakila.PathSL3,
			args:    []string{"--src.schema=nope", ".actor | .[0:1]"},
			wantErr: source.StdinHandle + ": schema {nope} doesn't exist or not referenceable",
		},
		{
			name:    "sl3/slq/sl3_active_bad_schema",
			active:  sakila.SL3,
			fpath:   sakila.PathSL3,
			args:    []string{"--src.schema=nope", ".actor | .[0:1]"},
			wantErr: source.StdinHandle + ": schema {nope} doesn't exist or not referenceable",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Files.AddStdin takes ownership of f, and Files.Close closes it.
			// The cleanup covers a failure before f is handed over.
			f, err := os.Open(proj.Abs(tc.fpath))
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })

			var tr *testrun.TestRun
			if tc.active == "" {
				tr = testrun.New(context.Background(), t, nil)
			} else {
				th := testh.New(t)
				tr = testrun.New(th.Context, t, nil).Add(*th.Source(tc.active))
			}
			tr.Hush()
			tr.Run.Stdin = f

			err = tr.Exec(tc.args...)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Equal(t, tc.wantErr, err.Error())
		})
	}
}

// TestIngestDriver_ClientServerDriverRejected verifies that --ingest.driver
// rejects a driver that can't read piped input, with an error that names the
// flag, in each command that takes it. Previously the input failed with an
// unrelated driver error, such as "invalid PostgreSQL connection string". See
// #1709.
func TestIngestDriver_ClientServerDriverRejected(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{".data", "--ingest.driver=postgres"},
		{"sql", "SELECT 1", "--ingest.driver=postgres"},
		{"inspect", "--ingest.driver=postgres"},
	} {
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()

			// Files.AddStdin takes ownership of f, and Files.Close closes it.
			// The cleanup covers a failure before f is handed over.
			f, err := os.Open(proj.Abs(sakila.PathCSVActor))
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })

			tr := testrun.New(context.Background(), t, nil).Hush()
			tr.Run.Stdin = f
			err = tr.Exec(args...)
			require.Error(t, err)
			require.Equal(t, "--ingest.driver: driver {postgres} can't read piped input", err.Error())
		})
	}
}

// TestFlagActiveSchema_NoActiveSourceSLQ verifies that an SLQ query naming
// @active, with --src.schema and no active source, reports the missing
// source, as it does without the flag.
func TestFlagActiveSchema_NoActiveSourceSLQ(t *testing.T) {
	t.Parallel()

	tr := testrun.New(context.Background(), t, nil).Hush().PipeStdin("")
	err := tr.Exec("--src.schema=main", "@active.actor")
	require.Error(t, err)
	require.Equal(t, "no active source", err.Error())
}

// TestFlagActiveSchema_NoActiveSource verifies that sq sql with --src.schema
// and no source at all reports the missing source, not the flag.
func TestFlagActiveSchema_NoActiveSource(t *testing.T) {
	t.Parallel()

	tr := testrun.New(context.Background(), t, nil).Hush().PipeStdin("")
	err := tr.Exec("sql", "--src.schema=main", "SELECT 1")
	require.Error(t, err)
	require.Equal(t, "no active data source", err.Error())
}

// TestFlagActiveSchema_QuerySource verifies that, without --src, --src.schema
// applies to the active source if the query reads it, and otherwise to the one
// source the query names. The error names the source the flag went to.
func TestFlagActiveSchema_QuerySource(t *testing.T) {
	t.Parallel()

	const (
		sl3Nope  = sakila.SL3 + ": schema {nope} doesn't exist or not referenceable"
		duckNope = sakila.Duck + ": schema {nope} doesn't exist or not referenceable"
	)

	testCases := []struct {
		name    string
		active  string
		query   string
		schema  string
		wantErr string
	}{
		{name: "active_no_handle", active: sakila.SL3, query: ".actor", schema: "nope", wantErr: sl3Nope},
		{name: "active_named", active: sakila.SL3, query: sakila.SL3 + ".actor", schema: "nope", wantErr: sl3Nope},
		{name: "active_reserved_handle", active: sakila.SL3, query: "@active.actor", schema: "nope", wantErr: sl3Nope},
		{name: "other_named", active: sakila.CSVActor, query: sakila.SL3 + ".actor", schema: "nope", wantErr: sl3Nope},
		{name: "other_named_ok", active: sakila.CSVActor, query: sakila.SL3 + ".actor | .[0:1]", schema: "main"},
		{name: "other_handle_no_table", active: sakila.CSVActor, query: sakila.SL3 + " | schema()", schema: "main"},
		{
			// The leftmost table has no handle, so the query reads the active
			// source, and the flag applies to it, not to the joined source.
			name:    "active_join_other",
			active:  sakila.SL3,
			query:   ".actor | join(" + sakila.Duck + ".film_actor, .actor_id)",
			schema:  "nope",
			wantErr: sl3Nope,
		},
		{
			// A join table without a handle belongs to the leftmost table's
			// source, so this query reads only @sakila_duck.
			name:    "other_join_same_source",
			active:  sakila.SL3,
			query:   sakila.Duck + ".actor | join(.film_actor, .actor_id)",
			schema:  "nope",
			wantErr: duckNope,
		},
		{
			// @active is named, but the query reads only the table's source.
			name:    "active_handle_unused",
			active:  sakila.SL3,
			query:   "@active | " + sakila.Duck + ".actor",
			schema:  "nope",
			wantErr: duckNope,
		},
		{
			name:    "ambiguous",
			active:  sakila.CSVActor,
			query:   sakila.SL3 + ".actor | join(" + sakila.Duck + ".film_actor, .actor_id)",
			schema:  "main",
			wantErr: "--src.schema is ambiguous: the query reads " + sakila.Duck + " and " + sakila.SL3,
		},
		{
			// An unknown source is reported even if the query doesn't read it.
			name:    "unknown_source_unread",
			active:  sakila.CSVActor,
			query:   "@nope | " + sakila.SL3 + ".actor | join(" + sakila.Duck + ".film_actor, .actor_id)",
			schema:  "main",
			wantErr: "unknown source @nope",
		},
		{
			// A join without a preceding table isn't ambiguous: the pipeline
			// rejects the query.
			name:    "join_without_table",
			active:  sakila.CSVActor,
			query:   sakila.SL3 + " | join(" + sakila.Duck + ".film_actor, .actor_id)",
			schema:  "main",
			wantErr: "invalid query: join doesn't have a preceding table selector",
		},
		{
			// The first unknown source in query order is reported, as without
			// the flag.
			name:    "unknown_sources_query_order",
			active:  sakila.SL3,
			query:   "@zz | @aa.actor",
			schema:  "main",
			wantErr: "unknown source @zz",
		},
		{
			// The pipeline rejects a join without a preceding table before it
			// looks at schemas, so the flag isn't checked against the CSV.
			name:    "join_without_table_csv_active",
			active:  sakila.CSVActor,
			query:   "join(" + sakila.Duck + ".film_actor, .actor_id)",
			schema:  "main",
			wantErr: "invalid query: join doesn't have a preceding table selector",
		},
		{
			// An unknown source is reported as such, not as an ambiguity.
			name:    "unknown_source",
			active:  sakila.CSVActor,
			query:   sakila.Duck + ".actor | join(@nope.film_actor, .actor_id)",
			schema:  "main",
			wantErr: "unknown source @nope",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			// The first source added is the active source.
			tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(tc.active))
			for _, h := range []string{sakila.SL3, sakila.Duck} {
				if h != tc.active {
					tr.Add(*th.Source(h))
				}
			}
			tr.PipeStdin("")

			err := tr.Exec("--src.schema="+tc.schema, tc.query)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Equal(t, tc.wantErr, err.Error())
		})
	}
}

// TestFlagActiveSchema_QuerySourceDuckDB verifies that --src.schema changes
// the schema that a query reads from a source it names, when that source isn't
// the active source.
func TestFlagActiveSchema_QuerySourceDuckDB(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := tu.TempDir(t)
	tr := testrun.New(ctx, t, nil).Hush()
	for _, handle := range []string{"@shop", "@p"} {
		src := source.Source{
			Handle:   handle,
			Type:     drivertype.DuckDB,
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(dir, handle[1:]+".duckdb")),
		}
		tr.Add(src)
		require.NoError(t, testrun.New(ctx, t, tr).Hush().Exec("sql", "--src", handle,
			"CREATE SCHEMA acme; "+
				"CREATE TABLE main.orders AS SELECT '"+handle+" main' AS label; "+
				"CREATE TABLE acme.orders AS SELECT '"+handle+" acme' AS label"))
	}

	// @shop is the active source, but the query reads only @p.
	tr = testrun.New(ctx, t, tr).Hush()
	tr.PipeStdin("")
	require.NoError(t, tr.Exec("--src.schema=acme", "--json", "@p.orders | .label"))
	require.Equal(t, "@p acme", tr.JQ(".[0].label"))
}

// TestFlagActiveSchema_ErrorsMatchWithoutFlag verifies that, for an SLQ query
// that fails for a reason other than --src.schema, adding --src.schema=main
// doesn't change the error. The flag's own checks must not hide the command's
// checks, such as those of --insert, or stdin detection.
func TestFlagActiveSchema_ErrorsMatchWithoutFlag(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		// active, if non-empty, is the handle of the configured active source,
		// and SL3 and Duck are also configured. If empty, there are no sources.
		active string
		// stdin, if non-empty, is piped on stdin.
		stdin string
		args  []string
	}{
		{name: "insert_unknown_dest", active: sakila.SL3, args: []string{"@zz.x", "--insert", "@nope.t"}},
		{name: "insert_bad_value", active: sakila.SL3, args: []string{"@zz.x", "--insert", "bad"}},
		{name: "insert_no_table", active: sakila.SL3, args: []string{"@zz.x", "--insert", "@nope"}},
		{
			name:   "insert_render_sql",
			active: sakila.SL3,
			args:   []string{"@zz.x", "--insert", "@nope.t", "--render-sql"},
		},
		{name: "unknown_sources", active: sakila.SL3, args: []string{"@zz | @aa.actor"}},
		{name: "parse_error_bad_stdin", active: sakila.SL3, stdin: "x\n", args: []string{".actor | join(.x"}},
		{name: "active_handle_no_active", args: []string{"@active.actor"}},
		{name: "table_no_active", args: []string{".actor"}},
		{name: "render_sql_unknown_source", active: sakila.SL3, args: []string{"--render-sql", "@missing.actor"}},
		{
			name:   "parse_error_bad_ingest_driver",
			active: sakila.SL3,
			stdin:  "id\n1\n",
			args:   []string{"--ingest.driver=bogus", "@1abc.actor"},
		},
		{
			name:   "join_without_table",
			active: sakila.CSVActor,
			args:   []string{"join(" + sakila.Duck + ".film_actor, .actor_id)"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exec := func(args ...string) error {
				th := testh.New(t)
				tr := testrun.New(th.Context, t, nil).Hush()
				if tc.active != "" {
					tr.Add(*th.Source(tc.active))
					for _, h := range []string{sakila.SL3, sakila.Duck} {
						if h != tc.active {
							tr.Add(*th.Source(h))
						}
					}
				}
				tr.PipeStdin(tc.stdin)
				return tr.Exec(args...)
			}

			errWithout := exec(tc.args...)
			require.Error(t, errWithout)
			errWith := exec(append([]string{"--src.schema=main"}, tc.args...)...)
			require.Error(t, errWith)
			require.Equal(t, errWithout.Error(), errWith.Error())
		})
	}
}

// TestStdinSource_LiteralPath checks that the path of the temp file that a
// database on stdin is copied to isn't treated as a template, even if it looks
// like one.
func TestStdinSource_LiteralPath(t *testing.T) {
	tu.SkipWindows(t, "a file name can't contain a colon")

	// tu.TempDir, and so the run, uses GOTMPDIR.
	const dirName = "a$$b${env:X}"
	dir := filepath.Join(tu.TempDir(t), dirName)
	require.NoError(t, os.Mkdir(dir, 0o700))
	t.Setenv("GOTMPDIR", dir)

	f, err := os.Open(proj.Abs(sakila.PathSL3)) // The run closes it.
	require.NoError(t, err)
	tr := testrun.New(context.Background(), t, nil).Hush()
	tr.Run.Stdin = f
	require.NoError(t, tr.Exec("--csv", "--no-header", ".actor | count"))
	require.Equal(t, strconv.Itoa(sakila.TblActorCount), tr.OutString())

	src, err := tr.Run.Config.Collection.Get(source.StdinHandle)
	require.NoError(t, err)
	require.True(t, src.Location.Resolved())
	require.Contains(t, src.Location.Reveal(), dirName)
}
