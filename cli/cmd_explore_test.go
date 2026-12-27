package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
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
	require.Contains(t, out, "--emit-handle")
	require.Contains(t, out, "--no-tui")
	require.Contains(t, out, "--preview-rows")
}

func TestCmdExplore_NoArg_NoActiveSource(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	err := tr.Exec("explore")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no data source specified")
}

func TestCmdExplore_NoTUI_PrintsOverview(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	err := tr.Exec("explore", "--no-tui", src.Handle)
	require.NoError(t, err)
	require.Contains(t, tr.Out.String(), src.Handle)
}

func TestCmdExplore_NoTUI_VerboseOverview(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	for _, fm := range []format.Format{format.JSON, format.YAML} {
		t.Run(fm.String(), func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			tr.Run.Config.Options[cli.OptFormat.Key()] = fm
			require.NoError(t, tr.Exec("explore", "--no-tui", src.Handle, "-v", "-M"))
			got := tr.Out.String()
			require.Contains(t, got, "db_properties")

			tr.Reset()
			require.NoError(t, tr.Exec("inspect", src.Handle, "--overview", "-v", "--"+fm.String(), "-M"))
			require.Equal(t, tr.Out.String(), got)
		})
	}
}

func TestCmdExplore_ParseTableHandle(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	err := tr.Exec("explore", "--no-tui", src.Handle+".actor")
	require.NoError(t, err, "context-aware table argument should be accepted")
}

func TestCmdExplore_EmitHandle_WithNoTUI(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	err := tr.Exec("explore", "--no-tui", "--emit-handle", src.Handle+".actor")
	require.NoError(t, err)
	require.Equal(t, src.Handle+".actor\n", tr.Out.String())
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
	th := testh.New(t)
	src := source.Source{
		Handle: "@mixed", Type: drivertype.SQLite,
		Location: "sqlite3://" + filepath.ToSlash(filepath.Join(tu.TempDir(t), "mixed.db")),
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
		require.NoError(t, tr.Exec("explore", "--no-tui", "-q", arg))
		require.Equal(t, "@mixed"+strings.TrimPrefix(arg, "@mixed")+"\n", tr.Out.String())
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
		Location: "sqlite3://" + filepath.ToSlash(filepath.Join(tu.TempDir(t), "missing.db")),
	}
	tr = testrun.New(th.Context, t, nil).Add(offline, *src)
	for _, target := range []string{src.Handle, src.Handle + ".actor", src.Handle + `."odd name"`} {
		require.Contains(t, testComplete(t, tr, "explore", target, "--src.schema", "").values, "main", target)
	}
}

func TestCmdExplore_InvalidRowLimit(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	require.ErrorContains(t, tr.Exec("explore", "--preview-rows=-1", src.Handle), "--preview-rows")
}
