package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/cli/updatecheck"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

const wantNotice = "sq v0.60.0 is available (you have v0.50.0). To upgrade: see https://sq.io/docs/install#upgrade\n" +
	"Check the CHANGELOG first: https://sq.io/changelog. To turn off these notices: SQ_NO_UPDATE_CHECK=1\n"

// setupUpdateNotice makes commands behave as in a release build v0.50.0,
// run by a person at a terminal. Like setupVersionUpdateCheck, callers
// can't run in parallel.
func setupUpdateNotice(t *testing.T) {
	t.Helper()
	setupVersionUpdateCheck(t, "v0.50.0", true)
	t.Cleanup(cli.SetNoticeIsTerminalForTest(func(io.Writer) bool { return true }))
}

func TestUpdateNotice(t *testing.T) {
	setupUpdateNotice(t)
	ctx := context.Background()

	tr := testrun.New(ctx, t, nil)
	fetch, calls := fakeFetch("0.60.0")
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("ls"))
	require.Equal(t, 1, calls())
	require.Equal(t, "\n"+wantNotice, tr.ErrOut.String())
	require.NotContains(t, tr.OutString(), "available")

	// The next command uses the cached result, and the notice has been
	// shown, so there's no request and no notice.
	tr = testrun.New(ctx, t, tr)
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("ls"))
	require.Equal(t, 1, calls())
	require.Empty(t, tr.ErrOut.String())
}

func TestUpdateNotice_none(t *testing.T) {
	ctx := context.Background()
	outFile := filepath.Join(tu.TempDir(t), "out.txt")
	addSL3 := func(t *testing.T, tr *testrun.TestRun) {
		t.Helper()
		tr.Add(*testh.New(t).Source(sakila.SL3))
	}

	testCases := []struct {
		name  string
		args  []string
		setup func(t *testing.T, tr *testrun.TestRun)
		// wantCalls is the number of lookups. In the other cases, a lookup fails
		// the test.
		wantCalls int
		// wantErr is true if the command fails.
		wantErr bool
	}{
		// sq version makes its own lookup in a terminal, but shows no notice.
		{name: "version", args: []string{"version"}, wantCalls: 1},
		{name: "version_flag", args: []string{"--version"}, wantCalls: 1},
		{name: "help", args: []string{"help"}},
		{name: "command_group", args: []string{"tbl"}},
		{name: "completion", args: []string{"__complete", "ls", ""}},
		{name: "cache_clear", args: []string{"cache", "clear"}},
		{name: "output", args: []string{"sql", "SELECT 1", "--output", outFile}, setup: addSL3},
		// This command handles --output itself. It fails because SQLite has no
		// dump tool, but only after sq decides whether to check.
		{
			name: "dump_output", args: []string{"db", "dump", "catalog", sakila.SL3, "--output", outFile},
			setup: addSL3, wantErr: true,
		},
		{name: "ci", args: []string{"ls"}, setup: func(t *testing.T, _ *testrun.TestRun) {
			t.Helper()
			t.Setenv("CI", "true")
		}},
		{
			name: "envar", args: []string{"ls"},
			setup: func(t *testing.T, _ *testrun.TestRun) {
				t.Helper()
				t.Setenv(updatecheck.EnvarNoUpdateCheck, "1")
			},
		},
		{
			name: "stdout_not_terminal", args: []string{"ls"},
			setup: func(t *testing.T, tr *testrun.TestRun) {
				t.Helper()
				stderr := tr.Run.Stderr
				t.Cleanup(cli.SetNoticeIsTerminalForTest(func(w io.Writer) bool { return w == stderr }))
			},
		},
		{
			name: "stderr_not_terminal", args: []string{"ls"},
			setup: func(t *testing.T, tr *testrun.TestRun) {
				t.Helper()
				stdout := tr.Run.Stdout
				t.Cleanup(cli.SetNoticeIsTerminalForTest(func(w io.Writer) bool { return w == stdout }))
			},
		},
		{
			name: "nix", args: []string{"ls"},
			setup: func(t *testing.T, _ *testrun.TestRun) {
				t.Helper()
				t.Cleanup(cli.SetVersionChannelForTest(updatecheck.ChannelNix, false))
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setupUpdateNotice(t)
			tr := testrun.New(ctx, t, nil)
			if tc.setup != nil {
				tc.setup(t, tr)
			}

			var calls func() int
			if tc.wantCalls > 0 {
				tr.Run.UpdateChecker.Fetch, calls = fakeFetch("0.60.0")
			}

			err := tr.Exec(tc.args...)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if calls != nil {
				require.Equal(t, tc.wantCalls, calls())
			}
			// A failed command stops its lookup, maybe before the fetch, so
			// also check that no lookup was started.
			require.Nil(t, tr.Run.UpdateSession)
			require.NotContains(t, tr.ErrOut.String(), "is available")
			require.NotContains(t, tr.OutString(), "is available")
		})
	}
}

// TestUpdateNotice_turnOff verifies that turning checks off makes no lookup,
// and neither does the next command.
func TestUpdateNotice_turnOff(t *testing.T) {
	setupUpdateNotice(t)

	// The testrun's default fetch fails the test if it's called.
	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("config", "set", "update.check", "false"))
	require.Nil(t, tr.Run.UpdateSession)

	tr.Reset()
	require.NoError(t, tr.Exec("ls"))
	require.Nil(t, tr.Run.UpdateSession)
	require.Empty(t, tr.ErrOut.String())
}

// TestUpdateNotice_failedCommand verifies that a command that fails during its
// lookup stops the lookup, and shows only the error.
func TestUpdateNotice_failedCommand(t *testing.T) {
	setupUpdateNotice(t)

	tr := testrun.New(context.Background(), t, nil)
	tr.Add(*testh.New(t).Source(sakila.SL3))

	// The command reads its script from stdin, so it can't fail until the
	// lookup has started.
	stdin, script, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stdin.Close() })
	tr.Run.Stdin = stdin

	fetchErr := make(chan error, 1)
	tr.Run.UpdateChecker.Fetch = func(ctx context.Context) (string, error) {
		_, _ = script.WriteString("SELECT * FROM does_not_exist;")
		_ = script.Close()
		<-ctx.Done()
		fetchErr <- context.Cause(ctx)
		return "", ctx.Err()
	}

	require.Error(t, tr.Exec("sql", "--script", "-"))
	// Without the stop, the lookup would end later, with DeadlineExceeded.
	require.ErrorIs(t, <-fetchErr, context.Canceled)
	require.NotContains(t, tr.ErrOut.String(), "is available")
}
