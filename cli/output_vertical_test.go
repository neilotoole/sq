package cli_test

import (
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
		config bool
		args   []string
		want   string
	}{
		{name: "flag", args: []string{"--vertical"}, want: want},
		{name: "short_flag", args: []string{"-G"}, want: want},
		{name: "format", args: []string{"--format", "vertical"}, want: want},
		{name: "config", config: true, want: want},
		{name: "no_header", args: []string{"-GH"}, want: "1\nPENELOPE\n\n2\nNICK\n"},
		{
			name:   "flag_overrides_config",
			config: true,
			args:   []string{"--csv"},
			want:   "actor_id,first_name\n1,PENELOPE\n2,NICK\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.SL3))
			if tc.config {
				require.NoError(t, tr.Exec("config", "set", "format", "vertical"))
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
// for a script in which a result has no rows.
func TestVertical_Script(t *testing.T) {
	t.Parallel()
	tr := newScriptRun(t)
	require.NoError(t, tr.Exec("sql", "--vertical", "SELECT 1 AS a, 2 AS a"))
	require.Equal(t, "a    1\na_1  2\n", tr.Out.String())

	require.NoError(t, tr.Reset().Exec("sql", "--vertical",
		"SELECT 1 AS a; SELECT 2 AS b WHERE false; SELECT 3 AS c"))
	require.Equal(t, "a  1\n\n\nc  3\n", tr.Out.String())
}
