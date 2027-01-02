package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/cli/versioncheck"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

const wantNotice = "sq v0.60.0 is available (you have v0.50.0). To upgrade: see https://sq.io/docs/install#upgrade\n" +
	"Check the CHANGELOG first: https://sq.io/changelog. To turn off these notices: " +
	"sq config set version.notify false\n"

// setupUpdateNotice makes commands behave as in a release build v0.50.0,
// run by a person at a terminal. Like setupVersionUpdateCheck, callers
// can't run in parallel.
func setupUpdateNotice(t *testing.T) {
	t.Helper()
	setupVersionUpdateCheck(t, "v0.50.0", true)
	t.Cleanup(cli.SetNoticeIsTerminalForTest(func(io.Writer) bool { return true }))
	t.Cleanup(cli.SetNoticeGroupLeaderForTest(true))
}

// cacheRelease makes v0.60.0 the latest known release for tr, as after a lookup
// by an earlier command, so that a test doesn't depend on how fast a background
// lookup is.
func cacheRelease(t *testing.T, tr *testrun.TestRun) {
	t.Helper()
	checker := *tr.Run.UpdateChecker
	checker.Fetch, _ = fakeFetch("0.60.0")
	latest, err := checker.Latest(tr.Context, versioncheck.ModeFetch, "v0.50.0", time.Minute)
	require.NoError(t, err)
	require.Equal(t, "v0.60.0", latest)
}

// addSL3 adds the SQLite Sakila source to tr.
func addSL3(t *testing.T, tr *testrun.TestRun) {
	t.Helper()
	tr.Add(*testh.New(t).Source(sakila.SL3))
}

func TestUpdateNotice(t *testing.T) {
	setupUpdateNotice(t)

	// The testrun's default fetch fails the test if it's called.
	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	cacheRelease(t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.Equal(t, "\n"+wantNotice, tr.ErrOut.String())
	require.NotContains(t, tr.OutString(), "available")

	// The notice has been shown, so the next command doesn't repeat it.
	tr.Reset()
	require.NoError(t, tr.Exec("ls"))
	require.Empty(t, tr.ErrOut.String())
}

// TestUpdateNotice_nix verifies that a Nix install gets a notice, without an
// upgrade hint.
func TestUpdateNotice_nix(t *testing.T) {
	setupUpdateNotice(t)
	t.Cleanup(cli.SetVersionChannelForTest(versioncheck.ChannelNix))

	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	cacheRelease(t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.Contains(t, tr.ErrOut.String(), "\nsq v0.60.0 is available (you have v0.50.0).\n")
}

// TestUpdateNotice_script verifies that a command in a script, which isn't its
// process group's leader, doesn't check or show a notice that's due, and that
// "sq version" still does.
func TestUpdateNotice_script(t *testing.T) {
	setupUpdateNotice(t)
	t.Cleanup(cli.SetNoticeGroupLeaderForTest(false))

	// The testrun's default fetch fails the test if it's called.
	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.Nil(t, tr.Run.UpdateSession)

	tr.Reset()
	cacheRelease(t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.Nil(t, tr.Run.UpdateSession)
	require.Empty(t, tr.ErrOut.String())

	tr.Reset()
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, "sq v0.50.0    Update available: v0.60.0\n", tr.Out.String())

	// With no cached release, "sq version" makes a request.
	tr2 := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr2)
	fetch, calls := fakeFetch("0.60.0")
	tr2.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr2.Exec("version", "--text"))
	require.Equal(t, 1, calls())

	// The script didn't use up the notice.
	t.Cleanup(cli.SetNoticeGroupLeaderForTest(true))
	tr.Reset()
	require.NoError(t, tr.Exec("ls"))
	require.Equal(t, "\n"+wantNotice, tr.ErrOut.String())
}

// TestUpdateNotice_error verifies that a command that fails doesn't show a
// notice that's due, and leaves it for the next command.
func TestUpdateNotice_error(t *testing.T) {
	setupUpdateNotice(t)

	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	cacheRelease(t, tr)
	require.Error(t, tr.Exec("inspect", "@does_not_exist"))
	require.NotNil(t, tr.Run.UpdateSession)
	require.NotContains(t, tr.ErrOut.String(), "is available")

	tr.Reset()
	require.NoError(t, tr.Exec("ls"))
	require.Equal(t, "\n"+wantNotice, tr.ErrOut.String())
}

// panicWriter panics when written to.
type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) {
	panic("write")
}

// TestUpdateNotice_panic verifies that a command that panics doesn't show a
// notice that's due.
func TestUpdateNotice_panic(t *testing.T) {
	setupUpdateNotice(t)

	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	cacheRelease(t, tr)
	tr.Run.Stdout = panicWriter{}
	require.Panics(t, func() { _ = tr.Exec("driver", "ls", "--json") })
	require.NotNil(t, tr.Run.UpdateSession)
	require.NotContains(t, tr.ErrOut.String(), "is available")
}

func TestUpdateNotice_none(t *testing.T) {
	ctx := context.Background()
	outFile := filepath.Join(tu.TempDir(t), "out.txt")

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
		{name: "x_command_group", args: []string{"x"}},
		{name: "completion", args: []string{"__complete", "inspect", ""}, setup: addSL3},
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
		{name: "dev_build", args: []string{"ls"}, setup: func(t *testing.T, _ *testrun.TestRun) {
			t.Helper()
			setupVersionUpdateCheck(t, "v0.50.0-7-gabc1234", true)
		}},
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
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setupUpdateNotice(t)
			tr := testrun.New(ctx, t, nil)
			turnOnNotices(t, tr)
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

// TestUpdateNotice_default verifies that there's no lookup and no notice unless
// the user turns on notices, even if sq knows of a new release.
func TestUpdateNotice_default(t *testing.T) {
	setupUpdateNotice(t)

	// The testrun's default fetch fails the test if it's called.
	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("ls"))
	require.Nil(t, tr.Run.UpdateSession)

	tr.Reset()
	cacheRelease(t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.Nil(t, tr.Run.UpdateSession)
	require.Empty(t, tr.ErrOut.String())
}

// TestUpdateNotice_turnOff verifies that after the user turns off notices, sq
// doesn't mention a new release that it already knows of.
func TestUpdateNotice_turnOff(t *testing.T) {
	setupUpdateNotice(t)

	// The testrun's default fetch fails the test if it's called.
	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	cacheRelease(t, tr)
	require.NoError(t, tr.Exec("config", "set", "version.notify", "false"))
	require.Nil(t, tr.Run.UpdateSession)
	require.Empty(t, tr.ErrOut.String())

	tr.Reset()
	require.NoError(t, tr.Exec("ls"))
	require.Nil(t, tr.Run.UpdateSession)
	require.Empty(t, tr.ErrOut.String())

	tr.Reset()
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, "sq v0.50.0\n", tr.Out.String())
}

// TestUpdateNotice_oldEnvar verifies that the envar that used to turn off
// notices has no effect.
func TestUpdateNotice_oldEnvar(t *testing.T) {
	setupUpdateNotice(t)
	t.Setenv("SQ_NO_UPDATE_CHECK", "1")

	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	cacheRelease(t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.Equal(t, "\n"+wantNotice, tr.ErrOut.String())

	// With no cached release, sq makes a request.
	tr = testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	fetch, calls := fakeFetch("0.60.0")
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, 1, calls())
	requireBackgroundLookup(t)
}

// TestUpdateNotice_stop verifies that a command makes its lookup in the
// background, and that a command that fails during its lookup stops it.
func TestUpdateNotice_stop(t *testing.T) {
	setupUpdateNotice(t)
	requireBackgroundLookup(t)
}

// requireBackgroundLookup runs a command that fails during its lookup, and
// requires that the lookup was made, and then stopped.
func requireBackgroundLookup(t *testing.T) {
	t.Helper()

	// The command reads its script from stdin, and the lookup writes the script,
	// so the command can't fail until the lookup has started. If there's no
	// lookup, the command ends at the deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tr := testrun.New(ctx, t, nil)
	turnOnNotices(t, tr)
	addSL3(t, tr)

	stdin, script, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = script.Close()
		_ = stdin.Close()
	})
	tr.Run.Stdin = stdin

	// Longer than the command's deadline, so that on a slow machine the lookup
	// doesn't time out before the command fails.
	tr.Run.UpdateChecker.BackgroundTimeout = time.Minute
	fetchErr := make(chan error, 1)
	tr.Run.UpdateChecker.Fetch = func(ctx context.Context) (string, error) {
		_, _ = script.WriteString("SELECT * FROM does_not_exist;")
		_ = script.Close()
		<-ctx.Done()
		fetchErr <- context.Cause(ctx)
		return "", ctx.Err()
	}

	require.ErrorContains(t, tr.Exec("sql", "--script", "-"), "does_not_exist")
	select {
	case err = <-fetchErr:
		// Without the stop, the lookup would end at the deadline, with DeadlineExceeded.
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(10 * time.Second):
		require.Fail(t, "no lookup, or it wasn't stopped")
	}
}
