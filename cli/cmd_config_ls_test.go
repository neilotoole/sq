package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdConfig_SrcDriverOptions verifies which driver options sq config ls
// and sq config get list for a source, and the default that they and sq config
// set show for the CSV delimiter. A TSV source lists the CSV options, with a
// default delimiter of "tab". See #2100.
func TestCmdConfig_SrcDriverOptions(t *testing.T) {
	type optJSON struct {
		DefaultValue any  `json:"default_value"`
		Value        any  `json:"value"`
		IsSet        bool `json:"is_set"`
	}

	testCases := []struct {
		name      string
		loc       func(t *testing.T) string
		addArgs   []string
		wantCSV   bool // whether the driver.csv.* options are listed
		wantDelim optJSON
	}{
		{
			name:      "csv",
			loc:       func(*testing.T) string { return proj.Abs(sakila.PathCSVActor) },
			wantCSV:   true,
			wantDelim: optJSON{DefaultValue: "comma", Value: "comma"},
		},
		{
			name:      "tsv",
			loc:       func(*testing.T) string { return proj.Abs(sakila.PathTSVActor) },
			wantCSV:   true,
			wantDelim: optJSON{DefaultValue: "tab", Value: "tab"},
		},
		{
			name: "tsv_delim_set",
			loc: func(t *testing.T) string {
				t.Helper()
				fp := filepath.Join(tu.TempDir(t), "data.tsv")
				require.NoError(t, os.WriteFile(fp, []byte("a|b\n1|2\n"), 0o600))
				return fp
			},
			addArgs:   []string{"--driver.csv.delim=pipe"},
			wantCSV:   true,
			wantDelim: optJSON{DefaultValue: "tab", Value: "pipe", IsSet: true},
		},
		{
			name:    "xlsx",
			loc:     func(*testing.T) string { return proj.Abs(sakila.PathXLSX) },
			wantCSV: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tr := testrun.New(ctx, t, nil).Hush()
			args := append([]string{"add", tc.loc(t), "--handle=@src"}, tc.addArgs...)
			require.NoError(t, tr.Exec(args...))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "ls", "--src=@src", "-v", "--json"))
			var got map[string]optJSON
			tr.Bind(&got)

			gotDelim, ok := got[csv.OptDelim.Key()]
			require.Equal(t, tc.wantCSV, ok)
			_, ok = got[csv.OptEmptyAsNull.Key()]
			require.Equal(t, tc.wantCSV, ok)
			if !tc.wantCSV {
				return
			}
			require.Equal(t, tc.wantDelim, gotDelim)

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "get", "--src=@src", csv.OptDelim.Key(), "-v", "--json"))
			var gotOne optJSON
			tr.Bind(&gotOne)
			// Don't compare IsSet: sq config get --json reports is_set as true
			// for an unset option. See #2102.
			require.Equal(t, tc.wantDelim.DefaultValue, gotOne.DefaultValue)
			require.Equal(t, tc.wantDelim.Value, gotOne.Value)

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "set", "--src=@src", csv.OptDelim.Key(), "semi", "-v", "--json"))
			gotOne = optJSON{}
			tr.Bind(&gotOne)
			require.Equal(t, tc.wantDelim.DefaultValue, gotOne.DefaultValue)
			require.Equal(t, "semi", gotOne.Value)

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "set", "--src=@src", csv.OptDelim.Key(), "-D", "-v", "--json"))
			gotOne = optJSON{}
			tr.Bind(&gotOne)
			// As with config get, don't compare IsSet. See #2102.
			require.Equal(t, tc.wantDelim.DefaultValue, gotOne.DefaultValue)
			require.Equal(t, tc.wantDelim.DefaultValue, gotOne.Value)

			// Verify that the option was removed from the saved source.
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("src", "-j"))
			src, err := tr.Run.Config.Collection.Get("@src")
			require.NoError(t, err)
			require.NotContains(t, src.Options, csv.OptDelim.Key())
		})
	}
}
