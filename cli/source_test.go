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
	vals := []string{"main", "foo", "default.main", ""}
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
		for _, val := range vals {
			for cmdName, argsFn := range cmds {
				t.Run(handle+"/"+val+"/"+cmdName, func(t *testing.T) {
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

// TestFlagActiveSchema_DocumentSourceStdin verifies that --src.schema applies
// to the @stdin source when document data is piped in, rather than to the
// configured active source, which the query doesn't use.
func TestFlagActiveSchema_DocumentSourceStdin(t *testing.T) {
	t.Parallel()

	const wantErr = source.StdinHandle + ": driver {csv} does not support --src.schema"

	testCases := []struct {
		name string
		// active, if non-empty, is the handle of the configured active source.
		active string
		args   []string
	}{
		{name: "slq/no_active", args: []string{"--src.schema=main", ".data | .[0:1]"}},
		{name: "slq/sl3_active", active: sakila.SL3, args: []string{"--src.schema=main", ".data | .[0:1]"}},
		{name: "slq/sl3_active_bad_schema", active: sakila.SL3, args: []string{"--src.schema=nope", ".data"}},
		{name: "sql/no_active", args: []string{"sql", "--src.schema=main", "SELECT 1"}},
		{name: "sql/sl3_active", active: sakila.SL3, args: []string{"sql", "--src.schema=main", "SELECT 1"}},
		{name: "inspect/no_active", args: []string{"inspect", "--src.schema=main"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, err := os.Open(proj.Abs(sakila.PathCSVActor)) // Files.AddStdin takes ownership; Files.Close closes f
			require.NoError(t, err)

			var tr *testrun.TestRun
			if tc.active == "" {
				tr = testrun.New(context.Background(), t, nil)
			} else {
				th := testh.New(t)
				tr = testrun.New(th.Context, t, nil).Add(*th.Source(tc.active))
			}
			tr.Hush()
			tr.Run.Stdin = f

			err = tr.Exec(append(tc.args, "--ingest.driver=csv")...)
			require.Error(t, err)
			require.Equal(t, wantErr, err.Error())
		})
	}
}
