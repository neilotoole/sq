package cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// TestConfigSourceOptions verifies that config get and ls show inherited
// values without reporting them as set on the source. See #2112.
func TestConfigSourceOptions(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil).Hush()
	tr.Run.Config.Options = options.Options{
		"driver.csv.delim": "pipe",
		"conn.max-open":    5,
		"format":           "text",
	}
	tr.Add(source.Source{Handle: "@c", Type: drivertype.CSV, Location: "data.csv"},
		source.Source{Handle: "@t", Type: drivertype.TSV, Location: "data.tsv"},
		source.Source{Handle: "@db", Type: drivertype.SQLite, Location: "data.db"})

	run := func(args ...string) *testrun.TestRun {
		t.Helper()
		require.NoError(t, tr.Reset().Exec(append([]string{"config"}, args...)...))
		return tr
	}

	require.Equal(t, "pipe\n", run("get", "--src", "@active", "driver.csv.delim").Out.String())
	require.JSONEq(t, `{"driver.csv.delim":"pipe","conn.max-open":5}`,
		run("ls", "--src", "@c", "-j").Out.String())
	require.JSONEq(t, `{"conn.max-open":5}`, run("ls", "--src", "@db", "-j").Out.String())
	require.JSONEq(t, `{"conn.max-open":5}`, run("get", "--src", "@db", "conn.max-open", "-j").Out.String())
	require.JSONEq(t, `{"driver.csv.empty-as-null":null}`,
		run("get", "--src", "@c", "driver.csv.empty-as-null", "-j").Out.String())

	// The TSV driver inherits the CSV delimiter but has its own default.
	tsv := run("get", "--src", "@t", "driver.csv.delim", "-jv").BindMap()
	require.Equal(t, "tab", tsv["default_value"])
	require.Equal(t, "pipe", tsv["value"])
	require.Equal(t, "base", tsv["source"])
	require.Equal(t, false, tsv["is_set"])
	require.Equal(t, tsv, run("ls", "--src", "@t", "-jv").BindMap()["driver.csv.delim"])

	// An explicit zero overrides the base even though it equals the default.
	run("set", "--src", "@c", "conn.max-open", "0")
	require.Equal(t, []string{"KEY", "VALUE", "DEFAULT", "SOURCE", "conn.max-open", "0", "0", "source"},
		strings.Fields(run("get", "--src", "@c", "conn.max-open", "-v").Out.String()))
	list := run("ls", "--src", "@c", "-v").Out.String()
	require.Regexp(t, `(?m)^driver\.csv\.delim\s+pipe\s+comma\s+base$`, list)
	require.Regexp(t, `(?m)^driver\.csv\.empty-as-null\s+true\s+true\s+default$`, list)

	for _, format := range []string{"-jv", "-yv"} {
		read := func(args ...string) map[string]any {
			t.Helper()
			run(append(args, "--src", "@c", format)...)
			if format == "-jv" {
				return tr.BindMap()
			}
			var m map[string]any
			tr.BindYAML(&m)
			return m
		}
		all := read("ls")
		require.NotContains(t, all, "format")
		for _, tc := range []struct {
			key, origin string
			value, def  any
		}{
			{"driver.csv.delim", "base", "pipe", "comma"},
			{"conn.max-open", "source", 0, 0},
			{"driver.csv.empty-as-null", "default", true, true},
		} {
			one := read("get", tc.key)
			require.Equal(t, all[tc.key], one, tc.key)
			require.Equal(t, tc.origin, one["source"], tc.key)
			require.EqualValues(t, tc.value, one["value"], tc.key)
			require.EqualValues(t, tc.def, one["default_value"], tc.key)
			require.Equal(t, tc.origin == "source", one["is_set"], tc.key)
		}
	}

	run("set", "--src", "@c", "-D", "conn.max-open")
	require.Equal(t, "5\n", run("get", "--src", "@c", "conn.max-open").Out.String())
	base := run("get", "conn.max-open", "-jv").BindMap()
	require.NotContains(t, base, "source")
	require.Equal(t, true, base["is_set"])
	require.EqualValues(t, 5, base["value"])
}
