package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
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
	tr.Add(source.Source{Handle: "@c", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "data.csv")},
		source.Source{Handle: "@t", Type: drivertype.TSV, Location: location.Parse(drivertype.TSV, "data.tsv")},
		source.Source{Handle: "@db", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, "data.db")})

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

// TestConfigSourceInvalidOptions checks that users can see and repair
// invalid settings, including ones inherited from the base config.
func TestConfigSourceInvalidOptions(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil).Hush()
	tr.Run.Config.Options["conn.max-open"] = 5
	tr.Add(source.Source{
		Handle: "@c", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "data.csv"),
		Options: options.Options{"conn.max-open": 7},
	}, source.Source{Handle: "@t", Type: drivertype.TSV, Location: location.Parse(drivertype.TSV, "data.tsv")})

	// Edit the file directly because config set rejects invalid values.
	path := filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	edited := strings.Replace(string(data), "conn.max-open: 5", "conn.max-open: bad-base", 1)
	edited = strings.Replace(edited, "conn.max-open: 7", "conn.max-open: nonsense", 1)
	require.NoError(t, os.WriteFile(path, []byte(edited), 0o600))

	for _, tc := range []struct{ handle, value, origin string }{
		{"@c", "nonsense", "source"},
		{"@t", "bad-base", "base"},
	} {
		run := func(args ...string) *testrun.TestRun {
			t.Helper()
			require.NoError(t, tr.Reset().Exec(append(args, "--src", tc.handle)...))
			return tr
		}
		require.Equal(t, tc.value+"\n", run("config", "get", "conn.max-open").Out.String())
		require.Equal(t, []string{"KEY", "VALUE", "DEFAULT", "SOURCE", "conn.max-open", tc.value, "0", tc.origin},
			strings.Fields(run("config", "get", "conn.max-open", "-v").Out.String()))
		require.Regexp(t, `(?m)^conn\.max-open\s+`+tc.value+`\s+0\s+`+tc.origin+`$`,
			run("config", "ls", "-v").Out.String())

		got := run("config", "get", "conn.max-open", "-jv").BindMap()
		require.Equal(t, tc.value, got["value"])
		require.Equal(t, tc.origin, got["source"])
		require.Equal(t, tc.origin == "source", got["is_set"])
		require.EqualValues(t, 0, got["default_value"])

		var all map[string]map[string]any
		run("config", "ls", "-yv").BindYAML(&all)
		require.Equal(t, tc.value, all["conn.max-open"]["value"])
		require.Equal(t, tc.origin, all["conn.max-open"]["source"])
	}
}

// TestConfigSourceNull distinguishes a saved null from an absent option.
// The source's null masks the base value of 5.
func TestConfigSourceNull(t *testing.T) {
	const cfg = `options:
  conn.max-open: 5
  conn.max-idle: null
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: sqlite3://test.db
      options:
        conn.max-open: null
`
	tr := testrun.New(t.Context(), t, nil).Hush()
	path := filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml")
	require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))

	run := func(args ...string) *testrun.TestRun {
		t.Helper()
		require.NoError(t, tr.Reset().Exec(append(args, "--src", "@src")...))
		return tr
	}
	require.Equal(t, "NULL\n", run("config", "get", "conn.max-open").Out.String())
	list := run("config", "ls", "-v").Out.String()
	require.Regexp(t, `(?m)^conn\.max-open\s+NULL\s+0\s+source$`, list)
	require.Regexp(t, `(?m)^conn\.max-idle\s+NULL\s+2\s+base$`, list)

	var all map[string]map[string]any
	run("config", "ls", "-yv").BindYAML(&all)
	for _, tc := range []struct{ key, origin string }{
		{"conn.max-open", "source"},
		{"conn.max-idle", "base"},
	} {
		one := run("config", "get", tc.key, "-jv").BindMap()
		for _, opt := range []map[string]any{one, all[tc.key]} {
			require.Contains(t, opt, "value")
			require.Nil(t, opt["value"])
			require.Equal(t, tc.origin, opt["source"])
			require.Equal(t, tc.origin == "source", opt["is_set"])
		}
	}
}

// TestConfigSourceNonFiniteJSON verifies that a non-finite YAML number
// doesn't prevent inspection of the rest of the config.
func TestConfigSourceNonFiniteJSON(t *testing.T) {
	const cfg = `options:
  conn.max-idle-time: -.inf
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: sqlite3://test.db
      options:
        conn.open-timeout: .inf
        conn.max-lifetime: .nan
        conn.max-open: 5
        http.request.timeout: {invalid: [.inf, 1.5]}
`
	tr := testrun.New(t.Context(), t, nil).Hush()
	path := filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml")
	require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))
	require.NoError(t, tr.Reset().Exec("config", "get", "--src", "@src", "conn.open-timeout", "-j"))
	require.JSONEq(t, `{"conn.open-timeout":"+Inf"}`, tr.Out.String())
	require.NoError(t, tr.Reset().Exec("config", "ls", "--src", "@src", "-j"))
	values := tr.BindMap()
	require.Equal(t, "+Inf", values["conn.open-timeout"])
	require.Equal(t, "-Inf", values["conn.max-idle-time"])
	require.Equal(t, "NaN", values["conn.max-lifetime"])
	require.EqualValues(t, 5, values["conn.max-open"])
	require.Equal(t, map[string]any{"invalid": []any{"+Inf", 1.5}}, values["http.request.timeout"])

	require.NoError(t, tr.Reset().Exec("config", "get", "--src", "@src", "conn.open-timeout", "-jv"))
	one := tr.BindMap()
	require.Equal(t, "source", one["source"])
	require.Equal(t, "10s", one["default_value"])
	require.NoError(t, tr.Reset().Exec("config", "ls", "--src", "@src", "-jv"))
	var all map[string]map[string]any
	tr.Bind(&all)
	require.Equal(t, one, all["conn.open-timeout"])
	for key, value := range values {
		require.Equal(t, value, all[key]["value"], key)
	}
}
