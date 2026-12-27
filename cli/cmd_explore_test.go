package cli_test

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/explore"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdExplore_HelpFlag(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	err := tr.Exec("explore", "--help")
	require.NoError(t, err)
	out := tr.Out.String()
	require.Contains(t, out, "EARLY BETA")
	require.Contains(t, out, "Browse sources")
	require.Contains(t, out, "--preview-rows")
}

func TestCmdExplore_NoArg_NoActiveSource(t *testing.T) {
	stubExplore(t)
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	err := tr.Exec("explore")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no data source specified")
}

// stubExplore replaces the terminal check and the browser. It returns the
// config that the browser is started with.
func stubExplore(t *testing.T) *explore.Config {
	t.Helper()
	got := &explore.Config{}
	restore := cli.SetExploreForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ *run.Run, cfg explore.Config, _ io.Reader, _ io.Writer) error {
			*got = cfg
			return nil
		})
	t.Cleanup(restore)
	return got
}

// TestCmdExplore_NeedsTerminal checks that sq explore fails without a terminal,
// before it looks for a source.
func TestCmdExplore_NeedsTerminal(t *testing.T) {
	browser := func(context.Context, *run.Run, explore.Config, io.Reader, io.Writer) error {
		t.Error("the browser shouldn't start")
		return nil
	}
	for _, name := range []string{"stdout", "stdin"} {
		t.Run(name, func(t *testing.T) {
			tr := testrun.New(testh.New(t).Context, t, nil)
			restore := cli.SetExploreForTest(func(w io.Writer) bool {
				// Stdout is checked first.
				isStdout := w == tr.Run.Stdout
				return isStdout && name == "stdin"
			}, browser)
			defer restore()
			require.ErrorContains(t, tr.Exec("explore", "@missing"), name+" isn't a terminal")
			require.Empty(t, tr.Out.String())
		})
	}
}

func TestCmdExplore_StartTable(t *testing.T) {
	cfg := stubExplore(t)
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	require.NoError(t, tr.Exec("explore", src.Handle+".actor"))
	require.Equal(t, src.Handle, cfg.FocusedSrc.Handle)
	require.Equal(t, "actor", cfg.FocusedTable)
	require.True(t, cfg.OpenTables)
	require.Empty(t, tr.Out.String())
}

func TestCmdExplore_Completion(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	require.Contains(t, testComplete(t, tr, "exp").stdout, "explore\tEARLY BETA")
	require.Contains(t, testComplete(t, tr, "explore", "@").values, src.Handle)
	require.Contains(t, testComplete(t, tr, "explore", src.Handle+".act").values, src.Handle+".actor")
}

func TestCmdExplore_TableSelectors(t *testing.T) {
	cfg := stubExplore(t)
	th := testh.New(t)
	src := source.Source{
		Handle: "@mixed", Type: drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "mixed.db"))),
	}
	for _, name := range []string{"odd name", "a.b", "007bond"} {
		th.ExecSQL(&src, `CREATE TABLE "`+name+`" (id INTEGER)`)
	}
	tr := testrun.New(th.Context, t, nil).Add(src)
	for prefix, addr := range map[string]string{
		"": `."odd name"`, ".o": `."odd name"`, "@mix": `@mixed."a.b"`,
		`@mixed."a.`: `@mixed."a.b"`, "@mixed.0": "@mixed.007bond",
	} {
		require.Contains(t, testComplete(t, tr, "explore", prefix).values, addr, prefix)
	}
	for _, arg := range []string{`."odd name"`, `@mixed."a.b"`, ".007bond"} {
		tr := testrun.New(th.Context, t, nil).Add(src)
		require.NoError(t, tr.Exec("explore", arg))
		require.Equal(t, "@mixed"+strings.TrimPrefix(arg, "@mixed"),
			explore.Address(cfg.FocusedSrc.Handle, cfg.FocusedTable))
	}
}

func TestCmdExplore_SchemaCompletion(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	require.Contains(t, testComplete(t, tr, "explore", ".actor", "--src.schema", "").values, "main")
	// An explicit handle must work even when the active source is offline.
	offline := source.Source{
		Handle: "@offline", Type: drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite,
			"sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "missing.db"))),
	}
	tr = testrun.New(th.Context, t, nil).Add(offline, *src)
	for _, target := range []string{src.Handle, src.Handle + ".actor", src.Handle + `."odd name"`} {
		require.Contains(t, testComplete(t, tr, "explore", target, "--src.schema", "").values, "main", target)
	}
}

func TestCmdExplore_InvalidRowLimit(t *testing.T) {
	stubExplore(t)
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	require.ErrorContains(t, tr.Exec("explore", "--preview-rows=-1", src.Handle), "--preview-rows")
}
