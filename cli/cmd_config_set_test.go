package cli_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestCmdConfigSet verifies that setting config options actually takes effect.
// In this test, we use driver.OptResultColRename, setting that template such
// that the column name is transformed to uppercase.
func TestCmdConfigSet(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	err := tr.Exec(".actor | .[0]")
	require.NoError(t, err)

	got := tr.Out.String()
	require.Contains(t, got, "actor_id")
	require.NotContains(t, got, "ACTOR_ID")

	tr = testrun.New(th.Context, t, tr)
	const tpl = `{{.Name | upper}}_{{.Alpha}}`
	err = tr.Exec("config", "set", driver.OptResultColRename.Key(), stringz.ShellEscape(tpl))
	require.NoError(t, err)

	tr = testrun.New(th.Context, t, tr)
	err = tr.Exec(".actor | .[0]")
	require.NoError(t, err)
	got = tr.Out.String()
	require.Contains(t, got, "ACTOR_ID_A")
	require.NotContains(t, got, "actor_id")
}

// TestCmdConfigSet_YAMLQuoting verifies that sq can still read its config file
// after an option is set to a value that YAML requires to be quoted, and that
// the value is unchanged.
func TestCmdConfigSet_YAMLQuoting(t *testing.T) {
	for _, want := range []string{"? %H", "?\t%H", "\t%H", "at\r\n%H"} {
		t.Run(strconv.Quote(want), func(t *testing.T) {
			ctx := context.Background()
			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("config", "set", cli.OptTimeFormat.Key(), want))

			// Load the config from the file, as the next sq command does.
			cfg, err := tr.Run.ConfigStore.Load(ctx)
			require.NoError(t, err)
			require.Equal(t, want, cli.OptTimeFormat.Get(cfg.Options))
		})
	}
}

// TestConfigSetSrcOtherDriverOpt verifies that sq config set --src rejects an
// option of another driver, such as driver.mysql.tinyint1-as on a CSV source,
// but still deletes one that is already saved on the source, which config ls
// --src lists. See #2103.
func TestConfigSetSrcOtherDriverOpt(t *testing.T) {
	const handle = "@actor"
	key := mysql.OptTinyint1As.Key()

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle="+handle))

	tr = testrun.New(ctx, t, tr)
	err := tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, key, "int")
	require.Error(t, err)
	require.Contains(t, err.Error(), "option {"+key+"} does not apply to csv source "+handle)

	// The CSV driver's own option still applies.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, csv.OptDelim.Key(), "pipe"))

	// Save the other driver's option on the source, as an earlier version
	// of sq config set did.
	tr = testrun.New(ctx, t, tr)
	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.NotContains(t, src.Options, key)
	src.Options[key] = "int"
	require.NoError(t, tr.Run.ConfigStore.Save(ctx, tr.Run.Config))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "ls", "--"+flag.ConfigSrc, handle))
	require.Contains(t, tr.Out.String(), key)

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, key, "-D"))

	src, err = testrun.New(ctx, t, tr).Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.NotContains(t, src.Options, key)
	require.Equal(t, "pipe", src.Options[csv.OptDelim.Key()])
}

// TestConfigSet_deleteFalse verifies that sq config set --delete=false sets
// the option rather than deleting it, and still rejects an option of another
// driver on a source. See #2103.
func TestConfigSet_deleteFalse(t *testing.T) {
	const handle = "@actor"
	key := csv.OptDelim.Key()

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle="+handle))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, key, "pipe", "--delete=false"))

	// Without a value, --delete=false doesn't delete.
	tr = testrun.New(ctx, t, tr)
	require.Error(t, tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, key, "--delete=false"))

	src, err := testrun.New(ctx, t, tr).Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.Equal(t, "pipe", src.Options[key])

	tr = testrun.New(ctx, t, tr)
	err = tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, mysql.OptTinyint1As.Key(), "--delete=false")
	require.Error(t, err)
	require.Contains(t, err.Error(), "does not apply to csv source "+handle)
}

func TestConfigSetBaseOptOnSourceIsError(t *testing.T) {
	const handle = "@actor"

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()

	fp := proj.Abs("drivers/csv/testdata/sakila-csv/actor.csv")
	require.NoError(t, tr.Exec("add", fp, "--handle="+handle))

	// Note that driver.OptResultColRename is not a source tag.
	require.False(t, driver.OptResultColRename.HasTag(options.TagSource))

	const tpl = "{{.Name}}"
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec(
		"config", "set",
		driver.OptResultColRename.Key(), tpl,
	), "should work for base config")

	tr = testrun.New(ctx, t, tr)
	err := tr.Exec(
		"config", "set",
		"--"+flag.ConfigSrc, handle,
		driver.OptResultColRename.Key(), tpl,
	)
	require.Error(t, err, "should NOT work for source config")
}

// TestSourceOptOverridesBaseOpt tests that source-specific opts override base opts.
func TestSourceOptOverridesBaseOpt(t *testing.T) {
	t.Parallel()

	const handle = "@actor"

	opt := driver.OptIngestColRename
	require.True(t, opt.HasTag(options.TagSource),
		"verify that the opt applies to sources")

	testCases := []struct {
		fp      string
		tblName string
	}{
		{sakila.PathXLSXActorHeader, ".actor"},
		{sakila.PathCSVActor, ".data"},
	}

	for _, tc := range testCases {
		t.Run(tc.fp, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			tr := testrun.New(ctx, t, nil).Hush()

			fp := proj.Abs(tc.fp)
			require.NoError(t, tr.Exec("add", fp, "--handle="+handle))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", tc.tblName))
			defaultHeaders := sakila.TblActorCols()
			data := tr.BindCSV()
			require.Equal(t, defaultHeaders, data[0])

			const baseTpl = "base_{{.Name}}"
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec(
				"config", "set",
				opt.Key(), baseTpl,
			))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", tc.tblName))
			wantBaseHeaders := stringz.PrefixSlice(sakila.TblActorCols(), "base_")
			data = tr.BindCSV()
			require.Equal(t, wantBaseHeaders, data[0])

			const srcTpl = "src_{{.Name}}"
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec(
				"config", "set",
				"--"+flag.ConfigSrc, handle,
				opt.Key(), srcTpl,
			))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", tc.tblName))
			wantSrcHeaders := stringz.PrefixSlice(sakila.TblActorCols(), "src_")
			data = tr.BindCSV()
			require.Equal(t, wantSrcHeaders, data[0])

			// Unset base opt
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec(
				"config", "set",
				opt.Key(), "",
			))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", tc.tblName))
			data = tr.BindCSV()
			require.Equal(t, wantSrcHeaders, data[0], "should still show src headers")

			// Unset src opt
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec(
				"config", "set",
				"--"+flag.ConfigSrc, handle,
				opt.Key(), "",
			))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", tc.tblName))
			data = tr.BindCSV()
			require.Equal(t, defaultHeaders, data[0], "should be back to default headers")
		})
	}
}

// TestColRenameOptsInteraction tests the interaction of
// driver.OptIngestColRename and driver.OptResultColRename.
func TestColRenameOptsInteraction(t *testing.T) {
	testCases := []struct {
		fp      string
		tblName string
	}{
		{sakila.PathXLSXActorHeader, ".actor"},
		{sakila.PathCSVActor, ".data"},
	}

	for _, tc := range testCases {
		t.Run(tc.fp, func(t *testing.T) {
			ctx := context.Background()
			tr := testrun.New(ctx, t, nil)

			fp := proj.Abs(tc.fp)
			err := tr.Exec("add", fp)
			require.NoError(t, err)

			const ingestTpl = "x_{{.Name}}"
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec(
				"config", "set",
				driver.OptIngestColRename.Key(), ingestTpl,
			))

			const resultTpl = "{{.Name}}_y"
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec(
				"config", "set",
				driver.OptResultColRename.Key(), resultTpl,
			))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", tc.tblName))
			wantHeaders := []string{"x_actor_id_y", "x_first_name_y", "x_last_name_y", "x_last_update_y"}
			data := tr.BindCSV()
			require.Equal(t, wantHeaders, data[0])
		})
	}
}

// TestCmdConfigSetIngestSampleSizeInvalid verifies that ingest.sample-size
// rejects a value below 1, both in base config and on a source.
func TestCmdConfigSetIngestSampleSizeInvalid(t *testing.T) {
	const handle = "@actor"

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()

	fp := proj.Abs("drivers/csv/testdata/sakila-csv/actor.csv")
	require.NoError(t, tr.Exec("add", fp, "--handle="+handle))

	key := driver.OptIngestSampleSize.Key()
	for _, val := range []string{"0", "-1"} {
		tr = testrun.New(ctx, t, tr)
		require.Error(t, tr.Exec("config", "set", key, "--", val), "base config: %s", val)

		tr = testrun.New(ctx, t, tr)
		require.Error(t, tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, key, "--", val),
			"source config: %s", val)
	}

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", key, "1"))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--"+flag.ConfigSrc, handle, key, "1"))
}
