package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/cobraz"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// testComplete is a helper for testing cobra completion.
func testComplete(tb testing.TB, from *testrun.TestRun, args ...string) completion {
	tb.Helper()
	var ctx context.Context
	if from == nil {
		ctx = lg.NewContext(context.Background(), lgt.New(tb))
	} else {
		ctx = from.Context
	}

	ctx = enableCompletionLog(ctx)
	tr := testrun.New(ctx, tb, from)
	args = append([]string{cobra.ShellCompRequestCmd}, args...)

	err := tr.Exec(args...)
	require.NoError(tb, err)

	c := parseCompletion(tr)
	return c
}

// parseCompletion parses the output of cobra "__complete".
// Example output:
//
//	@active
//	@sakila
//	:4
//	Completion ended with directive: ShellCompDirectiveNoFileComp
//
// The tr.T test will fail on any error.
func parseCompletion(tr *testrun.TestRun) completion {
	c := completion{
		stdout: tr.Out.String(),
		stderr: tr.ErrOut.String(),
	}

	lines := strings.Split(strings.TrimSpace(c.stdout), "\n")
	require.True(tr.T, len(lines) >= 1)
	c.values = lines[:len(lines)-1]

	result, err := strconv.Atoi(lines[len(lines)-1][1:])
	require.NoError(tr.T, err)
	c.result = cobra.ShellCompDirective(result)

	c.directives = cobraz.ParseDirectivesLine(c.stderr)
	return c
}

// completion models the result returned from the cobra "__complete" command.
type completion struct {
	stdout     string
	stderr     string
	values     []string
	result     cobra.ShellCompDirective
	directives []cobra.ShellCompDirective
}

// sourceCompletionTimeout is the shell-completion timeout used by tests whose
// completion opens a source, such as to list its schemas or tables. The 500ms
// default is a UX budget, not a correctness property, and these tests assert
// what completion returns, not how fast it returns it. A cold source open on a
// loaded CI runner can exceed 500ms, which surfaces as a partial or empty
// result. See gh #595.
const sourceCompletionTimeout = time.Second * 10

// setCompletionTimeout sets cli.OptShellCompletionTimeout to
// sourceCompletionTimeout in tr's config store. The store is what
// testComplete's run loads from, so the value must be persisted, not just set
// on tr's in-memory config.
func setCompletionTimeout(tb testing.TB, tr *testrun.TestRun) {
	tb.Helper()
	tr.Run.Config.Options[cli.OptShellCompletionTimeout.Key()] = sourceCompletionTimeout
	require.NoError(tb, tr.Run.ConfigStore.Save(tr.Context, tr.Run.Config))
}

// TestCompleteFlagActiveSchema_query_cmds tests flag.ActiveSchema
// behavior for the query commands (slq, sql).
//
// See also: TestCompleteFlagActiveSchema_inspect.
func TestCompleteFlagActiveSchema_query_cmds(t *testing.T) { //nolint:tparallel
	const wantDirective = cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder

	testCases := []struct {
		handles           []string
		arg               string
		withFlagActiveSrc string
		wantContains      []string
		wantDirective     cobra.ShellCompDirective
	}{
		{
			handles:       []string{sakila.Pg},
			arg:           "saki",
			wantContains:  []string{"sakila."},
			wantDirective: wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "",
			wantContains:  []string{"public", "sakila."},
			wantDirective: wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "sakila",
			wantContains:  []string{"sakila."},
			wantDirective: wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "sakila.pub",
			wantContains:  []string{"sakila.public"},
			wantDirective: wantDirective,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "pub",
			wantContains:  []string{"public"},
			wantDirective: wantDirective,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "public",
			wantContains:  []string{"public"},
			wantDirective: wantDirective,
		},
		{
			// The flag selects Duck, whose catalog "sakila" completes. SL3
			// offers no such catalog, so the case fails if the flag is ignored.
			handles:           []string{sakila.SL3, sakila.Duck},
			withFlagActiveSrc: sakila.Duck,
			arg:               "sak",
			wantContains:      []string{"sakila."},
			wantDirective:     wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			// The flag selects SL3, which offers only the "main" schema, and so
			// no NoSpace directive. Duck would also offer its catalog.
			handles:           []string{sakila.Duck, sakila.SL3},
			withFlagActiveSrc: sakila.SL3,
			arg:               "",
			wantContains:      []string{"main"},
			wantDirective:     wantDirective,
		},
		{
			handles:           []string{sakila.SL3, sakila.Duck},
			withFlagActiveSrc: sakila.MS,
			arg:               "ma",
			// Should error because sakila.MS isn't a loaded source (via "handles").
			wantDirective: cobra.ShellCompDirectiveError,
		},
	}

	for _, cmdName := range []string{"slq", "sql"} {
		t.Run(cmdName, func(t *testing.T) {
			t.Parallel()

			for i, tc := range testCases {
				t.Run(tu.Name(i, tc.handles, tc.withFlagActiveSrc, tc.arg), func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					tr := testrun.New(th.Context, t, nil)
					setCompletionTimeout(t, tr)
					for _, handle := range tc.handles {
						tr.Add(*th.Source(handle))
					}

					args := []string{cmdName}
					if tc.withFlagActiveSrc != "" {
						args = append(args, "--"+flag.ActiveSrc, tc.withFlagActiveSrc)
					}
					args = append(args, "--"+flag.ActiveSchema, tc.arg)

					got := testComplete(t, tr, args...)
					assert.Equal(t, tc.wantDirective, got.result,
						"wanted: %v\ngot   : %v",
						cobraz.MarshalDirective(tc.wantDirective),
						cobraz.MarshalDirective(got.result))

					if tc.wantDirective == cobra.ShellCompDirectiveError {
						require.Empty(t, got.values)
					} else {
						for j := range tc.wantContains {
							assert.Contains(t, got.values, tc.wantContains[j])
						}
					}
				})
			}
		})
	}
}

// TestCompleteFlagActiveSchema_inspect tests flag.ActiveSchema
// behavior for the inspect command.
//
// See also: TestCompleteFlagActiveSchema_query_cmds.
func TestCompleteFlagActiveSchema_inspect(t *testing.T) {
	t.Parallel()

	const wantDirective = cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder

	testCases := []struct {
		handles          []string
		arg              string
		withArgActiveSrc string
		wantContains     []string
		wantDirective    cobra.ShellCompDirective
	}{
		{
			handles:       []string{sakila.Pg},
			arg:           "saki",
			wantContains:  []string{"sakila."},
			wantDirective: wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "",
			wantContains:  []string{"public", "sakila."},
			wantDirective: wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "sakila",
			wantContains:  []string{"sakila."},
			wantDirective: wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "sakila.pub",
			wantContains:  []string{"sakila.public"},
			wantDirective: wantDirective,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "pub",
			wantContains:  []string{"public"},
			wantDirective: wantDirective,
		},
		{
			handles:       []string{sakila.Pg},
			arg:           "public",
			wantContains:  []string{"public"},
			wantDirective: wantDirective,
		},
		{
			// The arg selects Duck, whose catalog "sakila" completes. SL3
			// offers no such catalog, so the case fails if the arg is ignored.
			handles:          []string{sakila.SL3, sakila.Duck},
			withArgActiveSrc: sakila.Duck,
			arg:              "sak",
			wantContains:     []string{"sakila."},
			wantDirective:    wantDirective | cobra.ShellCompDirectiveNoSpace,
		},
		{
			// The arg selects SL3, which offers only the "main" schema, and so
			// no NoSpace directive. Duck would also offer its catalog.
			handles:          []string{sakila.Duck, sakila.SL3},
			withArgActiveSrc: sakila.SL3,
			arg:              "",
			wantContains:     []string{"main"},
			wantDirective:    wantDirective,
		},
		{
			handles:          []string{sakila.SL3, sakila.Duck},
			withArgActiveSrc: sakila.MS,
			arg:              "ma",
			// Should error because sakila.MS isn't a loaded source (via "handles").
			wantDirective: cobra.ShellCompDirectiveError,
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.handles, tc.withArgActiveSrc, tc.arg), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			setCompletionTimeout(t, tr)
			for _, handle := range tc.handles {
				tr.Add(*th.Source(handle))
			}

			args := []string{"inspect"}
			if tc.withArgActiveSrc != "" {
				args = append(args, tc.withArgActiveSrc)
			}
			args = append(args, "--"+flag.ActiveSchema, tc.arg)

			got := testComplete(t, tr, args...)
			assert.Equal(t, tc.wantDirective, got.result,
				"wanted: %v\ngot   : %v",
				cobraz.MarshalDirective(tc.wantDirective),
				cobraz.MarshalDirective(got.result))

			if tc.wantDirective == cobra.ShellCompDirectiveError {
				require.Empty(t, got.values)
			} else {
				for j := range tc.wantContains {
					assert.Contains(t, got.values, tc.wantContains[j])
				}
			}
		})
	}
}

// TestCompleteFilterActiveGroup tests completion behavior
// wrt [cli.OptShellCompletionGroupFilter].
func TestCompleteFilterActiveGroup(t *testing.T) {
	t.Parallel()

	const (
		prodInv   = "@prod/inventory"
		prodSales = "@prod/sales"
		devInv    = "@dev/inventory"
		devSales  = "@dev/sales"
	)

	allSrcs := []string{prodInv, prodSales, devInv, devSales}
	prodSrcs := []string{prodInv, prodSales}
	devSrcs := []string{devInv, devSales}

	testCases := []struct {
		name          string
		srcs          []string
		activeSrc     string
		activeGroup   string
		args          []string
		wantEquals    []string
		wantDirective cobra.ShellCompDirective
	}{
		{
			name:          "src_prod_@",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"src", "@"},
			wantEquals:    prodSrcs,
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "src_prod_@dev",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"src", "@d"},
			wantEquals:    devSrcs,
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "src_prod_@dev_slash",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"src", "@dev/"},
			wantEquals:    devSrcs,
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "src_dev_@",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "dev",
			args:          []string{"src", "@"},
			wantEquals:    devSrcs,
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "inspect_prod_@",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"inspect", "@"},
			wantEquals:    prodSrcs,
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			name:          "inspect_prod_@prod/sal",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"inspect", "@prod/sal"},
			wantEquals:    []string{prodSales, prodSales + ".data"},
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "inspect_prod_no_active.dat",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"inspect", ".dat"},
			wantEquals:    []string{},
			wantDirective: cobra.ShellCompDirectiveError,
		},
		{
			name:          "inspect_prod_active.dat",
			srcs:          allSrcs,
			activeSrc:     devInv,
			activeGroup:   "prod",
			args:          []string{"inspect", ".dat"},
			wantEquals:    []string{".data"},
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "inspect_prod_root_@",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"@"},
			wantEquals:    prodSrcs,
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			name:          "inspect_prod_root_@",
			srcs:          allSrcs,
			activeSrc:     "",
			activeGroup:   "prod",
			args:          []string{"@d"},
			wantEquals:    devSrcs,
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tr := testrun.New(context.Background(), t, nil).Hush()

			for _, handle := range tc.srcs {
				src := testh.NewActorSource(t, handle)
				tr.Add(*src)
			}

			_, err := tr.Run.Config.Collection.SetActive(tc.activeSrc, false)
			require.NoError(t, err)

			require.NoError(t, tr.Run.Config.Collection.SetActiveGroup(tc.activeGroup))
			// Cases such as "inspect @prod/sal" complete table names, which
			// opens the source.
			setCompletionTimeout(t, tr)

			got := testComplete(t, tr, tc.args...)
			assert.Equal(t, tc.wantDirective, got.result,
				"wanted: %v\ngot   : %v",
				cobraz.MarshalDirective(tc.wantDirective),
				cobraz.MarshalDirective(got.result))

			if tc.wantDirective == cobra.ShellCompDirectiveError {
				require.Empty(t, got.values)
			} else {
				require.Equal(t, tc.wantEquals, got.values)
			}
		})
	}
}

// TestCompleteAllCobraRequestCmds verifies that completion
// works with both cobra.ShellCompRequestCmd and
// cobra.ShellCompNoDescRequestCmd.
func TestCompleteAllCobraRequestCmds(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name          string
		args          []string
		wantContains  []string
		wantDirective cobra.ShellCompDirective
	}{
		{
			name:          "slq_empty",
			args:          []string{"@"},
			wantContains:  []string{source.ActiveHandle, sakila.SL3},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			name:          "slq_@",
			args:          []string{"@"},
			wantContains:  []string{source.ActiveHandle, sakila.SL3},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			name:          "src_empty",
			args:          []string{"src", ""},
			wantContains:  []string{sakila.SL3},
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "src_@",
			args:          []string{"src", "@"},
			wantContains:  []string{sakila.SL3},
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "inspect_empty",
			args:          []string{"inspect", ""},
			wantContains:  []string{sakila.SL3},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			name:          "inspect_@",
			args:          []string{"inspect", "@"},
			wantContains:  []string{sakila.SL3},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
	}

	for _, cobraCmd := range []string{cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd} {
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				t.Run(cobraCmd, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					th.Context = options.NewContext(th.Context, options.Options{cli.OptShellCompletionLog.Key(): true})
					tr := testrun.New(th.Context, t, nil)
					tr.Add(*th.Source(sakila.SL3))
					setCompletionTimeout(t, tr)

					args := append([]string{cobraCmd}, tc.args...)
					err := tr.Exec(args...)
					require.NoError(t, err)

					got := parseCompletion(tr)
					assert.Equal(t, cobraz.MarshalDirective(tc.wantDirective), cobraz.MarshalDirective(got.result))
					for j := range tc.wantContains {
						assert.Contains(t, got.values, tc.wantContains[j])
					}
				})
			})
		}
	}
}

// hostWorkers accepts "auto" in addition to integers, even though its
// displayed type is the same as pflag's built-in integer flag.
type hostWorkers struct {
	calls int
}

func (*hostWorkers) Type() string   { return "int" }
func (*hostWorkers) String() string { return "auto" }
func (w *hostWorkers) Set(s string) error {
	w.calls++
	if s == "auto" {
		return nil
	}
	_, err := strconv.Atoi(s)
	return errz.Err(err)
}

// Cobra inherits pflag.CommandLine from applications that embed sq (#1932).
func TestCompleteHostFlags(t *testing.T) {
	// This test replaces a process-wide flag set, so it must run serially.
	original := pflag.CommandLine
	t.Cleanup(func() { pflag.CommandLine = original })

	for _, mode := range []string{cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd} {
		t.Run(mode, func(t *testing.T) {
			debugFile := filepath.Join(tu.TempDir(t), "completion.log")
			t.Setenv("BASH_COMP_DEBUG_FILE", debugFile)
			pflag.CommandLine = pflag.NewFlagSet("host", pflag.ContinueOnError)
			pflag.CommandLine.Uint("host-workers", 0, "")
			pflag.CommandLine.StringSliceP("host-tags", "T", nil, "")
			pflag.CommandLine.Time("host-since", time.Time{}, []string{time.DateOnly}, "")
			workers := &hostWorkers{}
			pflag.CommandLine.VarP(workers, "host-pool", "W", "")

			complete := func(args ...string) completion {
				t.Helper()
				tr := testrun.New(t.Context(), t, nil)
				require.NoError(t, tr.Exec(append([]string{mode, "inspect"}, args...)...))
				return parseCompletion(tr)
			}

			want := complete("--log.level=D")
			require.Contains(t, want.values, "DEBUG")
			require.Equal(t, want, complete("--host-workers=2", "--log.level=D"))
			require.Equal(t, want, complete("-T", "one,two", "--log.level=D"))
			require.Equal(t, want, complete("--host-since=2026-12-15", "--log.level=D"))
			require.Equal(t, want, complete("--host-pool=auto", "--log.level=D"))
			require.Equal(t, 1, workers.calls, "only the live parse should call the host setter")
			require.Equal(t, want, complete("-W", "auto", "--log.level", "D"))
			require.Equal(t, want, complete("user", "--host-pool=auto", "--log.level=D"))
			require.Equal(t, complete("--", "--literal", "--lo"),
				complete("--host-pool=auto", "--", "--literal", "--lo"))
			require.Equal(t, 4, workers.calls)
			complete("--host-pool", "au")
			require.Equal(t, 4, workers.calls, "leave the unfinished flag alone")
			require.NoFileExists(t, debugFile)

			got := complete("--host-pool=auto", "--monochrome=invalid-sentinel", "--log.level=D")
			require.Empty(t, got.values)
			require.Equal(t, 4, workers.calls, "the probe must not call the host setter")
			for _, name := range []string{"host-workers", "host-since", "host-pool"} {
				got := complete("operand-sentinel", "--"+name+"=invalid-sentinel", "--log.level=D")
				require.Empty(t, got.values)
				require.Equal(t, cobra.ShellCompDirectiveDefault, got.result)
				debugLog, err := os.ReadFile(debugFile)
				require.NoError(t, err)
				require.Contains(t, string(debugLog), "invalid value for --"+name)
				require.NotContains(t, string(debugLog), "sentinel")
			}
		})
	}
}

// TestCompleteFlagValues_afterPositional is a regression test for flag value
// completion being suppressed once the command already has a positional arg.
// The bug: completion helpers capped on len(args) (the positional args), which
// is correct for positional completion but wrongly gated flag value completion,
// since a flag takes a single value regardless of how many positionals precede
// it. The fix split the helpers: completeStrings no longer caps (flag-only), and
// completeHandle's positional cap is used only via the positional ValidArgsFunc,
// with completeHandleFlag for flag values. See the formerly broken --store /
// --src / --log.* / --error.format cases.
func TestCompleteFlagValues_afterPositional(t *testing.T) {
	t.Parallel()

	// completeStrings flags suppress file completion and keep the listed order;
	// the &-vs-| regression (NoFileComp & KeepOrder == 0 == Default) would
	// re-enable file completion and drop order, so assert the directive too.
	const stringsDirective = cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder
	// completeHandleFlag suppresses file completion but sorts handles.
	const handleDirective = cobra.ShellCompDirectiveNoFileComp

	testCases := []struct {
		name          string
		args          []string
		wantContains  []string
		wantEmpty     bool // assert no candidates at all (free-form value)
		wantDirective cobra.ShellCompDirective
	}{
		{
			name:          "add_store",
			args:          []string{"add", "postgres://x", "--" + flag.AddStore, ""},
			wantContains:  []string{flag.AddStoreInline, flag.AddStoreKeyring},
			wantDirective: stringsDirective,
		},
		{
			name:          "log_level",
			args:          []string{".data", "--log.level", ""},
			wantContains:  []string{"DEBUG", "INFO", "WARN", "ERROR"},
			wantDirective: stringsDirective,
		},
		{
			name:          "log_format",
			args:          []string{".data", "--log.format", ""},
			wantContains:  []string{"text", "json"},
			wantDirective: stringsDirective,
		},
		{
			name:          "error_format",
			args:          []string{".data", "--error.format", ""},
			wantContains:  []string{"text", "json"},
			wantDirective: stringsDirective,
		},
		{
			name:          "config_get_src",
			args:          []string{"config", "get", "format", "--" + flag.ConfigSrc, ""},
			wantContains:  []string{sakila.Pg},
			wantDirective: handleDirective,
		},
		{
			name:          "config_set_src",
			args:          []string{"config", "set", "format", "json", "--" + flag.ConfigSrc, ""},
			wantContains:  []string{sakila.Pg},
			wantDirective: handleDirective,
		},
		{
			// --arg NAME slot is free-form (a variable name): no candidates,
			// but file completion is suppressed rather than left as default.
			name:          "arg_name",
			args:          []string{".actor", "--" + flag.Arg, ""},
			wantEmpty:     true,
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			// --arg VALUE slot ("sq --arg first <TAB>"): cobra consumes the
			// name as the flag value and would otherwise offer query/table
			// completions for the trailing positional. The value is free-form,
			// so suppress them.
			name:          "arg_value",
			args:          []string{"--" + flag.Arg, "first", ""},
			wantEmpty:     true,
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			name:          "arg_colon_form_completes_query",
			args:          []string{"--" + flag.Arg, "name:TOM", "@"},
			wantContains:  []string{sakila.Pg},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			// The "=" form "--arg=NAME:VALUE" is a self-contained token, so the
			// next word is a real query positional that must still complete (it
			// is not the dangling VALUE slot of the space form).
			name:          "arg_equals_form_completes_query",
			args:          []string{"--" + flag.Arg + "=name:TOM", "@"},
			wantContains:  []string{sakila.Pg},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			// A complete NAME VALUE pair leaves the next word available
			// for query completion.
			name:          "arg_space_form_complete_pair_completes_query",
			args:          []string{"--" + flag.Arg, "first", "TOM", "@"},
			wantContains:  []string{sakila.Pg},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
		{
			// Two space-form pairs, second one mid-VALUE ("--arg a A --arg b
			// <TAB>"): the second VALUE slot is still open, so suppress.
			name:          "arg_two_pairs_mid_value",
			args:          []string{"--" + flag.Arg, "a", "A", "--" + flag.Arg, "b", ""},
			wantEmpty:     true,
			wantDirective: cobra.ShellCompDirectiveNoFileComp,
		},
		{
			// Two complete space-form pairs ("--arg a A --arg b B @<TAB>"): both
			// VALUE slots are filled, so the current word is a real query
			// positional that must still complete.
			name:          "arg_two_pairs_complete_completes_query",
			args:          []string{"--" + flag.Arg, "a", "A", "--" + flag.Arg, "b", "B", "@"},
			wantContains:  []string{sakila.Pg},
			wantDirective: cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			tr.Add(*th.Source(sakila.Pg))
			setCompletionTimeout(t, tr)

			got := testComplete(t, tr, tc.args...)
			assert.Equal(t, tc.wantDirective, got.result,
				"wanted: %v\ngot   : %v",
				cobraz.MarshalDirective(tc.wantDirective),
				cobraz.MarshalDirective(got.result))
			if tc.wantEmpty {
				assert.Empty(t, got.values)
			}
			for j := range tc.wantContains {
				assert.Contains(t, got.values, tc.wantContains[j])
			}
		})
	}
}

func enableCompletionLog(ctx context.Context) context.Context {
	o := options.FromContext(ctx)
	if o == nil {
		return options.NewContext(ctx, options.Options{cli.OptShellCompletionLog.Key(): true})
	}

	o[cli.OptShellCompletionLog.Key()] = true
	return ctx
}

// TestCompleteFlagActiveSchema_querySource verifies that, for an SLQ query
// that doesn't read the active source, --src.schema completion offers the
// schemas of the source the query names, which is the source the flag
// applies to.
func TestCompleteFlagActiveSchema_querySource(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		args []string
	}{
		{name: "slq", args: []string{"slq", sakila.Duck + ".actor"}},
		{name: "no_slq", args: []string{sakila.Duck + ".actor"}},
		{name: "arg_after_query", args: []string{sakila.Duck + ".actor", "--arg", "name", "TOM"}},
		{name: "arg_before_query", args: []string{"--arg", "name", "TOM", sakila.Duck + ".actor"}},
		{name: "arg_before_slq", args: []string{"--arg", "name", "TOM", "slq", sakila.Duck + ".actor"}},
		// Regression test for https://github.com/neilotoole/sq/issues/1834.
		{name: "leading_flag", args: []string{"--monochrome", "slq", sakila.Duck + ".actor"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			setCompletionTimeout(t, tr)
			// SL3 is the active source. It offers no catalog, so the case
			// fails if the query is ignored.
			tr.Add(*th.Source(sakila.SL3), *th.Source(sakila.Duck))

			args := append(slices.Clone(tc.args), "--"+flag.ActiveSchema, "sak")
			got := testComplete(t, tr, args...)
			require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveKeepOrder|
				cobra.ShellCompDirectiveNoSpace, got.result)
			require.Contains(t, got.values, "sakila.")
		})
	}
}

// TestCompleteFlagActiveSchema_invalidQuery verifies that --src.schema completion
// offers the schemas of the active source, not of a source that the query names, if
// the query fails the checks that are made before a source is opened.
func TestCompleteFlagActiveSchema_invalidQuery(t *testing.T) {
	t.Parallel()

	for _, query := range []string{
		sakila.Duck + ".actor, .film_actor",
		sakila.Duck + ".actor, unique",
		"@active | " + sakila.Duck + ".actor",
		// The query names two sources other than the active one, but it's invalid, so
		// that isn't reported as ambiguous.
		sakila.Duck + ".actor, .film | join(" + sakila.CSVActor + ".data, .actor_id)",
		// Likewise, an unknown source isn't reported.
		sakila.Duck + ".actor, .film | join(@nope.film_actor, .actor_id)",
		sakila.Duck + ".actor, .film | join(@stdin.data, .actor_id)",
	} {
		t.Run(tu.Name(query), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			setCompletionTimeout(t, tr)
			tr.Add(*th.Source(sakila.SL3), *th.Source(sakila.Duck), *th.Source(sakila.CSVActor))

			got := testComplete(t, tr, "slq", query, "--"+flag.ActiveSchema, "")
			require.Contains(t, got.values, "main")
			// DuckDB offers its catalog. SQLite has none.
			require.NotContains(t, got.values, "sakila.")
		})
	}
}

// TestCompleteFlagActiveSchema_unknownSource verifies that --src.schema completion
// offers nothing for a query that reads an unknown source, such as @stdin, which
// exists only when the query runs.
func TestCompleteFlagActiveSchema_unknownSource(t *testing.T) {
	t.Parallel()

	for _, query := range []string{
		"@nope.actor",
		"@stdin.data",
		"@stdin | .data",
		sakila.Duck + ".actor | join(@nope.film_actor, .actor_id)",
	} {
		t.Run(tu.Name(query), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			setCompletionTimeout(t, tr)
			tr.Add(*th.Source(sakila.SL3), *th.Source(sakila.Duck))

			got := testComplete(t, tr, "slq", query, "--"+flag.ActiveSchema, "")
			require.Empty(t, got.values)
			require.Equal(t, cobra.ShellCompDirectiveError, got.result)
		})
	}
}

func TestComplete_argValue(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.SL3))
	setCompletionTimeout(t, tr)
	want := testComplete(t, tr, "--arg", "name:-M", "@")
	require.Contains(t, want.values, sakila.SL3)

	for _, value := range []string{"-M", "--", "--config", "completion"} {
		require.Equal(t, want, testComplete(t, tr, "--arg", "name", value, "@"))
	}
	require.Equal(t, want, testComplete(t, tr, "--arg", "name", "-M", "--arg", "name", "TOM", "@"))
	require.Equal(t, want, testComplete(t, tr, "--argjson", "n", "-1", "@"))
	require.Equal(t, want, testComplete(t, tr, "--argjson", "n:-1", "@"))
	require.Equal(t, want, testComplete(t, tr, "--argjson=n:-1", "@"))
	require.Equal(t, want, testComplete(t, tr, "--argjson", "n", "-1", "--arg", "name", "TOM", "@"))

	for _, args := range [][]string{
		{"--arg", "-"},
		{"--arg", "name", "-"},
		{"--arg", "name", "@"},
		{"slq", sakila.SL3 + ".actor", "--arg", "name", ""},
		{"--argjson", ""},
		{"--argjson", "n", "-"},
		{"--argjson", "n", "@"},
		{"slq", sakila.SL3 + ".actor", "--argjson", "n", ""},
	} {
		got := testComplete(t, tr, args...)
		require.Empty(t, got.values)
		require.Equal(t, cobra.ShellCompDirectiveNoFileComp, got.result)
	}
}

func TestComplete_argValueInDiagnostics(t *testing.T) {
	const value = "binding-value-sentinel"
	debugFile := filepath.Join(tu.TempDir(t), "completion.log")
	t.Setenv("BASH_COMP_DEBUG_FILE", debugFile)

	for _, args := range [][]string{
		{"--arg", "name", value, "slq", "--unknown", ""},
		{"slq", "--arg", "name:" + value, "--unknown", ""},
		{"slq", "--arg=name:" + value, "--unknown", ""},
		{"slq", "--unknown", "--arg", "name", value},
		{"slq", "--unknown", "--arg=name:" + value},
		{"inspect", "--arg=name:" + value, ""},
		{"--argjson", "name", value, "slq", "--unknown", ""},
		{"slq", "--argjson=name:" + value, "--unknown", ""},
		{"slq", "--unknown", "--argjson", "name", value},
		{"slq", "--unknown", "--argjson=name:" + value},
	} {
		got := testComplete(t, nil, args...)
		require.Empty(t, got.values)
	}
	debugLog, err := os.ReadFile(debugFile)
	require.NoError(t, err)
	require.Contains(t, string(debugLog), "unknown flag")
	require.NotContains(t, string(debugLog), value)
}

func TestComplete_help(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"ins"}, want: "inspect"},
		{args: []string{"he"}, want: "help"},
		{args: []string{"slq"}},
		{args: []string{"config", "keyr"}, want: "keyring"},
		{args: []string{"config", "keyring", "li"}},
		{args: []string{"config", "keyring", "ls"}, want: "ls"},
		{args: []string{"skill", "li"}},
		{args: []string{"skill", "ls"}, want: "ls"},
		{args: []string{"completion", "za"}},
		{args: []string{"unknown", ""}},
	} {
		got := testComplete(t, nil, append([]string{"help"}, tc.args...)...)
		require.Equal(t, cobra.ShellCompDirectiveNoFileComp, got.result)
		if tc.want == "" {
			require.Empty(t, got.values)
		} else {
			require.Len(t, got.values, 1)
			name, _, _ := strings.Cut(got.values[0], "\t")
			require.Equal(t, tc.want, name)
		}
	}
}

// TestComplete_leadingFlags is a regression test for
// https://github.com/neilotoole/sq/issues/1834: completion must find the
// subcommand when flags come before it, as in "sq --config X inspect @". For
// each case, completion with flags before the args must give the same result
// as completion without them.
func TestComplete_leadingFlags(t *testing.T) {
	t.Parallel()

	leadingFlags := [][]string{
		{"--monochrome"},
		{"-M"},
		{"--error.format", "text"},
		{"--error.format=text"},
		{"--monochrome", "--error.format", "text"},
		{"-M=false"},
		{"-vM=false"},
	}

	testCases := []struct {
		name string
		args []string
		// wantPrefixes holds a prefix for each value that must be present.
		wantPrefixes []string
	}{
		{name: "inspect", args: []string{"inspect", "@"}, wantPrefixes: []string{sakila.SL3}},
		{name: "nested_cmd", args: []string{"config", "get", "error.f"}, wantPrefixes: []string{"error.format"}},
		{name: "cmd_name", args: []string{"insp"}, wantPrefixes: []string{"inspect"}},
		{name: "cmd_name_empty", args: []string{""}, wantPrefixes: []string{"inspect", "ls"}},
		{name: "completion_cmd", args: []string{"completion", ""}, wantPrefixes: []string{"bash", "zsh"}},
		{name: "slq_handle", args: []string{"@"}, wantPrefixes: []string{source.ActiveHandle, sakila.SL3}},
		{name: "slq_table", args: []string{sakila.SL3 + ".act"}, wantPrefixes: []string{sakila.SL3 + ".actor"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			tr.Add(*th.Source(sakila.SL3))
			setCompletionTimeout(t, tr)

			want := testComplete(t, tr, tc.args...)
			for _, prefix := range tc.wantPrefixes {
				require.True(t, slices.ContainsFunc(want.values, func(v string) bool {
					return strings.HasPrefix(v, prefix)
				}), "want a value with prefix %q, got: %v", prefix, want.values)
			}

			for _, flags := range leadingFlags {
				args := append(slices.Clone(flags), tc.args...)
				got := testComplete(t, tr, args...)
				require.Equal(t, want.values, got.values, "args: %q", args)
				require.Equal(t, want.result, got.result, "args: %q", args)
			}
		})
	}
}

func TestComplete_groupedOutputFlag(t *testing.T) {
	t.Chdir(tu.TempDir(t))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.SL3))
	require.NoError(t, os.WriteFile("out", []byte("keep"), 0o600))
	want := testComplete(t, tr, "-M", "-o", "out", "inspect", "@")
	require.Contains(t, want.values, sakila.SL3)
	for _, path := range []string{"out", "inspect", "completion", "--", ""} {
		require.Equal(t, want, testComplete(t, tr, "-Mo", path, "inspect", "@"), "path: %q", path)
	}
	for _, args := range [][]string{
		{"-co", "db", "exec", "@"},
		{"-c", "-Mo", "db", "exec", "@"},
	} {
		got := testComplete(t, tr, args...)
		require.Contains(t, got.values, sakila.SL3, "args: %q", args)
	}
	out, err := os.ReadFile("out")
	require.NoError(t, err)
	require.Equal(t, "keep", string(out))
	for _, path := range []string{"inspect", "completion", "--"} {
		require.NoFileExists(t, path)
	}
}

// TestComplete_leadingQueryFlags verifies that when a query flag, such as
// --json, or "--" comes before the word being completed, the word completes
// as part of a query, and not as a command name, because only the query
// command accepts those flags. The result must be the same as with "slq"
// written out before the flags. See
// https://github.com/neilotoole/sq/issues/1834.
func TestComplete_leadingQueryFlags(t *testing.T) {
	t.Parallel()

	leadingFlags := [][]string{
		{"--json"},
		{"-j"},
		{"--" + flag.ActiveSchema, "main"},
		{"--monochrome", "--json"},
		{"--"},
		{"--" + flag.Arg, "first"},
		{"--" + flag.Arg, "first", "TOM"},
		// The --arg value is a command name.
		{"--" + flag.Arg, "first", "ls"},
		{"--" + flag.Arg, "first", "completion"},
		// --arg before a command name: only the query command accepts --arg.
		{"--" + flag.Arg, "first", "TOM", "inspect"},
	}

	for _, word := range []string{"", "@", "ins", ".act"} {
		t.Run(strconv.Quote(word), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			tr.Add(*th.Source(sakila.SL3))
			setCompletionTimeout(t, tr)

			for _, flags := range leadingFlags {
				args := append(slices.Clone(flags), word)
				want := testComplete(t, tr, append([]string{"slq"}, args...)...)
				got := testComplete(t, tr, args...)
				require.Equal(t, want.values, got.values, "args: %q", args)
				require.Equal(t, want.result, got.result, "args: %q", args)
			}
		})
	}

	// Check that the comparison above is with query completion.
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.Add(*th.Source(sakila.SL3))
	setCompletionTimeout(t, tr)
	got := testComplete(t, tr, "--json", "")
	require.Contains(t, got.values, ".actor")
	require.NotContains(t, got.values, "inspect")

	// A binding before slq must leave the query and any unfinished
	// binding after slq available for completion.
	for _, value := range []string{"TOM", "ls"} {
		got = testComplete(t, tr, "--arg", "first", value, "slq", "@")
		require.Contains(t, got.values, sakila.SL3)
		got = testComplete(t, tr, "--arg", "first", value, "slq", "--arg", "last", "")
		require.Empty(t, got.values)
		require.Equal(t, cobra.ShellCompDirectiveNoFileComp, got.result)
	}
}

// TestCompletionCmd_leadingFlags verifies that cobra's built-in "completion"
// command runs when a flag comes before it.
func TestCompletionCmd_leadingFlags(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"completion", "bash"},
		{"--monochrome", "completion", "bash"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			require.NoError(t, tr.Exec(args...))
			require.Contains(t, tr.Out.String(), "bash completion")
		})
	}
}

// TestCompleteOptValue_csvDelim checks that "sq config set" completes the
// delimiter aliases of driver.csv.delim, in order, with prefix matching, globally
// and with --src for a CSV or TSV source.
func TestCompleteOptValue_csvDelim(t *testing.T) {
	t.Parallel()

	tr := testrun.New(context.Background(), t, nil)
	full := testComplete(t, tr, "config", "set", "driver.csv.delim", "")
	require.Equal(t, []string{"comma", "tab", "semi", "colon", "space", "pipe", "period"}, full.values)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveKeepOrder, full.result)

	prefix := testComplete(t, tr, "config", "set", "driver.csv.delim", "pe")
	require.Equal(t, []string{"period"}, prefix.values)
	require.Equal(t, full.result, prefix.result)

	// An unmatched prefix completes nothing.
	none := testComplete(t, tr, "config", "set", "driver.csv.delim", "zz")
	require.Empty(t, none.values)
	require.Equal(t, full.result, none.result)

	// With --src, a source of another driver gets no values: sq config set
	// rejects the option for it (#2103).
	xtr := testrun.New(context.Background(), t, nil).Add(source.Source{
		Handle:   "@xlsx",
		Location: location.Parse(drivertype.XLSX, proj.Abs(sakila.PathXLSX)),
	})
	got := testComplete(t, xtr, "config", "set", "--"+flag.ConfigSrc, "@xlsx", "driver.csv.delim", "")
	require.Empty(t, got.values)
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, got.result)

	// Nor does a base-only option, such as format, which sq config set also
	// rejects with --src. Without --src, its values are offered.
	got = testComplete(t, xtr, "config", "set", "--"+flag.ConfigSrc, "@xlsx", "format", "")
	require.Empty(t, got.values)
	got = testComplete(t, xtr, "config", "set", "format", "")
	require.NotEmpty(t, got.values)

	// With --src, the values are the same for a CSV or TSV source.
	for _, typ := range []drivertype.Type{drivertype.CSV, drivertype.TSV} {
		tr := testrun.New(context.Background(), t, nil).Add(source.Source{
			Handle:   "@data",
			Location: location.Parse(typ, proj.Abs(sakila.PathCSVActor)),
		})
		got := testComplete(t, tr, "config", "set", "--"+flag.ConfigSrc, "@data", "driver.csv.delim", "")
		require.Equal(t, full.values, got.values, typ)
		require.Equal(t, full.result, got.result, typ)
	}
}

// TestCompleteOptValue_tinyint1As checks that "sq config set" completes the
// values of driver.mysql.tinyint1-as, globally and for a source.
func TestCompleteOptValue_tinyint1As(t *testing.T) {
	t.Parallel()

	key := mysql.OptTinyint1As.Key()
	for _, args := range [][]string{
		{"config", "set", key, ""},
		{"config", "set", "--" + flag.ConfigSrc, "@my", key, ""},
	} {
		tr := testrun.New(context.Background(), t, nil).Add(source.Source{
			Handle:   "@my",
			Location: location.Parse(drivertype.MySQL, "mysql://sakila:p_ssW0rd@localhost:3306/sakila"),
		})
		got := testComplete(t, tr, args...)
		require.Equal(t, cobra.ShellCompDirectiveNoFileComp, got.result,
			cobraz.MarshalDirective(got.result))
		require.Equal(t, mysql.Tinyint1AsValues(), got.values, args)
	}
}

// TestComplete_configSetSrcDriverOptKeys verifies that sq config set --src
// completes the CSV driver options for a CSV or TSV source, but not for a
// source of another driver. See #2100.
func TestComplete_configSetSrcDriverOptKeys(t *testing.T) {
	testCases := []struct {
		loc  string
		want bool
	}{
		{loc: sakila.PathCSVActor, want: true},
		{loc: sakila.PathTSVActor, want: true},
		{loc: sakila.PathXLSX, want: false},
	}

	for _, tc := range testCases {
		t.Run(filepath.Ext(tc.loc), func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil).Hush()
			require.NoError(t, tr.Exec("add", proj.Abs(tc.loc), "--handle=@src"))

			got := testComplete(t, tr, "config", "set", "--src", "@src", "driver.")
			for _, key := range []string{csv.OptDelim.Key(), csv.OptEmptyAsNull.Key()} {
				if tc.want {
					require.Contains(t, got.values, key)
				} else {
					require.NotContains(t, got.values, key)
				}
			}
		})
	}
}

// TestCompleteFlagIngestDriver verifies that --ingest.driver completion
// offers only the drivers that can read piped input: the document drivers,
// and SQLite and DuckDB. A client/server driver, such as postgres, can't.
// See #1709.
func TestCompleteFlagIngestDriver(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"--ingest.driver", ""},
		{"sql", "--ingest.driver", ""},
		{"inspect", "--ingest.driver", ""},
	} {
		t.Run(strings.Join(args[:len(args)-1], "_"), func(t *testing.T) {
			t.Parallel()

			got := testComplete(t, nil, args...)
			require.Equal(t, cobra.ShellCompDirectiveNoFileComp, got.result)
			for _, want := range []drivertype.Type{
				drivertype.SQLite, drivertype.DuckDB, drivertype.CSV, drivertype.TSV,
				drivertype.JSON, drivertype.JSONA, drivertype.JSONL, drivertype.XLSX,
			} {
				require.Contains(t, got.values, string(want))
			}
			for _, notWant := range []drivertype.Type{
				drivertype.Pg, drivertype.MSSQL, drivertype.MySQL, drivertype.ClickHouse,
				drivertype.Oracle, drivertype.Rqlite, drivertype.Databricks, drivertype.Cassandra,
				drivertype.BigQuery,
			} {
				require.NotContains(t, got.values, string(notWant))
			}
		})
	}
}

// TestComplete_configFlag verifies that the shell offers only directories for
// --config, because it takes the path of the config dir, not of sq.yml.
func TestComplete_configFlag(t *testing.T) {
	got := testComplete(t, nil, "ls", "--"+flag.Config, "")
	require.Equal(t, cobra.ShellCompDirectiveFilterDirs, got.result)
	require.Empty(t, got.values)
}
