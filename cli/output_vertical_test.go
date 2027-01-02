package cli_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestVertical verifies each way to select the vertical format, for SLQ and
// SQL.
func TestVertical(t *testing.T) {
	t.Parallel()
	const want = `actor_id    1
first_name  PENELOPE

actor_id    2
first_name  NICK
`

	testCases := []struct {
		name   string
		config []string // config has the key and value of each option to set.
		args   []string
		want   string
	}{
		{name: "flag", args: []string{"--vertical"}, want: want},
		{name: "format", args: []string{"--format", "vertical"}, want: want},
		{name: "config", config: []string{"format", "vertical"}, want: want},
		// The names are always printed.
		{name: "no_header", args: []string{"--vertical", "--no-header"}, want: want},
		{
			name:   "no_header_config",
			config: []string{"format", "vertical", "header", "false"},
			want:   want,
		},
		{
			name:   "flag_overrides_config",
			config: []string{"format", "vertical"},
			args:   []string{"--csv"},
			want:   "actor_id,first_name\n1,PENELOPE\n2,NICK\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.SL3))
			for kv := range slices.Chunk(tc.config, 2) {
				require.NoError(t, tr.Exec("config", "set", kv[0], kv[1]))
				tr.Reset()
			}

			require.NoError(t, tr.Exec(append(tc.args, ".actor | .actor_id, .first_name | .[0:2]")...))
			require.Equal(t, tc.want, tr.Out.String())

			require.NoError(t, tr.Reset().Exec(append([]string{"sql"}, append(tc.args,
				"SELECT actor_id, first_name FROM actor ORDER BY actor_id LIMIT 2")...)...))
			require.Equal(t, tc.want, tr.Out.String())
		})
	}
}

// TestVertical_Conflict verifies that --vertical can't be used with another
// format flag.
func TestVertical_Conflict(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"--json", "--text", "--format=csv"} {
		t.Run(arg, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.SL3))
			require.ErrorContains(t, tr.Exec("--vertical", arg, ".actor"), "none of the others can be")
		})
	}
}

// TestVertical_Fallback verifies that a command without vertical output prints
// text if the format is set in the config.
func TestVertical_Fallback(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.SL3))
	require.NoError(t, tr.Exec("inspect", ".actor"))
	want := tr.Out.String()
	require.NotEmpty(t, want)

	require.NoError(t, tr.Reset().Exec("config", "set", "format", "vertical"))
	require.NoError(t, tr.Reset().Exec("inspect", ".actor"))
	require.Equal(t, want, tr.Out.String())
}

// TestVertical_Script verifies the output for columns with the same name, and
// that only results with rows are separated by a blank line.
func TestVertical_Script(t *testing.T) {
	t.Parallel()
	tr := newScriptRun(t)
	require.NoError(t, tr.Exec("sql", "--vertical", "SELECT 1 AS a, 2 AS a"))
	require.Equal(t, "a    1\na_1  2\n", tr.Out.String())

	const none = "SELECT 0 AS z WHERE false; "
	testCases := []struct{ script, want string }{
		{"SELECT 1 AS a; SELECT 2 AS b", "a  1\n\nb  2\n"},
		{"SELECT 1 AS a; " + none + "SELECT 2 AS b", "a  1\n\nb  2\n"},
		{none + "SELECT 1 AS a; " + none, "a  1\n"},
		{none + none, ""},
	}
	for _, tc := range testCases {
		require.NoError(t, tr.Reset().Exec("sql", "--vertical", tc.script), tc.script)
		require.Equal(t, tc.want, tr.Out.String(), tc.script)
	}
}
