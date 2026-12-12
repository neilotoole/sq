package cli_test

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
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
// when data is piped in: @stdin, unless --src names another source.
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
			// @stdin is the active source while data is piped in, so the
			// flag applies to it, even though the query names another source.
			// This pins the documented rule: determineSources doesn't read the
			// query.
			name:    "csv/slq/query_names_other_source",
			active:  sakila.SL3,
			fpath:   sakila.PathCSVActor,
			args:    []string{"--src.schema=main", sakila.SL3 + ".actor | .[0:1]", "--ingest.driver=csv"},
			wantErr: csvErr,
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

// TestFlagActiveSchema_NoActiveSource verifies that sq sql with --src.schema
// and no source at all reports the missing source, not the flag.
func TestFlagActiveSchema_NoActiveSource(t *testing.T) {
	t.Parallel()

	tr := testrun.New(context.Background(), t, nil).Hush().PipeStdin("")
	err := tr.Exec("sql", "--src.schema=main", "SELECT 1")
	require.Error(t, err)
	require.Equal(t, "no active data source", err.Error())
}
