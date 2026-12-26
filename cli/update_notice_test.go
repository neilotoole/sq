package cli_test

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/cli/updatecheck"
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

	testCases := []struct {
		name  string
		args  []string
		setup func(t *testing.T)
		// fetches is true if the command may look up the latest release.
		fetches bool
		// wantErr is true if the command fails.
		wantErr bool
	}{
		{name: "failed_command", args: []string{"inspect", "@does_not_exist"}, fetches: true, wantErr: true},
		// sq version makes its own lookup in a terminal, but shows no notice.
		{name: "version", args: []string{"version"}, fetches: true},
		{name: "version_flag", args: []string{"--version"}, fetches: true},
		{name: "help", args: []string{"help"}},
		{name: "completion", args: []string{"__complete", "ls", ""}},
		{name: "turn_off", args: []string{"config", "set", "update.check", "false"}},
		{name: "ci", args: []string{"ls"}, setup: func(t *testing.T) {
			t.Helper()
			t.Setenv("CI", "true")
		}},
		{
			name: "envar", args: []string{"ls"},
			setup: func(t *testing.T) {
				t.Helper()
				t.Setenv(updatecheck.EnvarNoUpdateCheck, "1")
			},
		},
		{
			name: "not_terminal", args: []string{"ls"},
			setup: func(t *testing.T) {
				t.Helper()
				t.Cleanup(cli.SetNoticeIsTerminalForTest(func(io.Writer) bool { return false }))
			},
		},
		{
			name: "nix", args: []string{"ls"},
			setup: func(t *testing.T) {
				t.Helper()
				t.Cleanup(cli.SetVersionChannelForTest(updatecheck.ChannelNix, false))
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setupUpdateNotice(t)
			if tc.setup != nil {
				tc.setup(t)
			}

			// The default testrun fetch fails the test if it's called, so
			// the other cases also verify that no request was made.
			tr := testrun.New(ctx, t, nil)
			if tc.fetches {
				fetch, _ := fakeFetch("0.60.0")
				tr.Run.UpdateChecker.Fetch = fetch
			}

			err := tr.Exec(tc.args...)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.NotContains(t, tr.ErrOut.String(), "is available")
			require.NotContains(t, tr.OutString(), "is available")
		})
	}
}
