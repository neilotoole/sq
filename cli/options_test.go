package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

func TestRegisterDefaultOpts(t *testing.T) {
	reg := &options.Registry{}
	cli.RegisterDefaultOpts(reg)
	lgt.New(t).Debug("options.Registry (after)", "reg", reg)

	keys := reg.Keys()
	require.Len(t, keys, 71)

	for _, opt := range reg.Opts() {
		t.Run(opt.Key(), func(t *testing.T) {
			require.NotNil(t, opt)
			require.NotEmpty(t, opt.Key())
			require.NotNil(t, opt.GetAny(nil))
			require.NotNil(t, opt.DefaultAny())
			require.Equal(t, opt.GetAny(nil), opt.DefaultAny())
			require.NotEmpty(t, opt.Usage())
			require.NotEmpty(t, opt.Flag().Usage)
			require.True(t, opt.Flag().Short >= 0)
			require.Equal(t, opt.Key(), opt.String())
			require.NotEmpty(t, opt.Help())
		})
	}
}

// TestDriverOptsTaggedWithDriverType verifies that each driver option, with
// key "driver.TYPE.*", is tagged with its driver type, because that tag decides
// which sources the option applies to. A CSV option applies to TSV sources too,
// so it must also be tagged "tsv". See #2100.
func TestDriverOptsTaggedWithDriverType(t *testing.T) {
	reg := &options.Registry{}
	cli.RegisterDefaultOpts(reg)

	var count int
	for _, opt := range reg.Opts() {
		parts := strings.Split(opt.Key(), ".")
		if parts[0] != "driver" {
			continue
		}
		count++
		require.True(t, len(parts) >= 3, opt.Key())
		require.True(t, opt.HasTag(parts[1]), "%s: missing tag %q", opt.Key(), parts[1])
		if parts[1] == string(drivertype.CSV) {
			require.True(t, opt.HasTag(string(drivertype.TSV)), "%s: missing tag %q", opt.Key(), drivertype.TSV)
		}
	}
	require.NotZero(t, count)
}

// TestInvalidConfigOptionUsesDefault verifies that an invalid option value
// already saved in the config file, which load keeps rather than rejecting,
// doesn't reach query execution: the option's default is used instead. The
// value is written to the file directly, because sq config set refuses it.
func TestInvalidConfigOptionUsesDefault(t *testing.T) {
	const badTpl = "{{not_a_func .Name}}"

	testCases := []struct {
		name    string
		editCfg func(t *testing.T, data string) string
	}{
		{
			name: "base",
			editCfg: func(t *testing.T, data string) string {
				t.Helper()
				require.Contains(t, data, "options: {}\n")
				return strings.Replace(data, "options: {}\n",
					"options:\n  "+driver.OptResultColRename.Key()+": \""+badTpl+"\"\n", 1)
			},
		},
		{
			name: "source",
			editCfg: func(t *testing.T, data string) string {
				t.Helper()
				// The source's options block already holds ingest.header.
				anchor := "      " + driver.OptIngestHeader.Key() + ": true\n"
				require.Contains(t, data, anchor)
				return strings.Replace(data, anchor,
					anchor+"      "+driver.OptIngestColRename.Key()+": \""+badTpl+"\"\n", 1)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), "data.csv")
			require.NoError(t, os.WriteFile(fp, []byte("a,b\n1,2\n"), 0o600))

			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("add", fp, "--handle", "@data", "--ingest.header"))

			store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
			require.True(t, ok)
			cfgPath := store.Path
			data, err := os.ReadFile(cfgPath)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(cfgPath, []byte(tc.editCfg(t, string(data))), 0o600))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "@data.data"))
			require.Equal(t, [][]string{{"a", "b"}, {"1", "2"}}, tr.BindCSV())
		})
	}
}
