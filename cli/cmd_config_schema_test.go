package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/jsonschema"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdConfigSchemaPreview(t *testing.T) {
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	path := filepath.Join(dir, "sq.yml")
	invalid := []byte("invalid: [\n")
	require.NoError(t, os.WriteFile(path, invalid, 0o600))

	preview := func(args string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		cmd := append([]string{"config"}, strings.Fields(args)...)
		cmd = append(cmd, "--jsonschema", "-M")
		require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, cmd), stderr.String())
		require.Empty(t, stderr.String())
		return out.String()
	}
	get := preview("get format")
	for _, args := range []string{
		"get conn.max-open -v",
		"get conn.max-open --src @active",
		"get driver.csv.delim --src missing",
	} {
		require.Equal(t, get, preview(args), args)
	}
	ls := preview("ls")
	require.Equal(t, ls, preview("ls --src @missing -v"))
	for name, data := range map[string]string{"get": get, "ls": ls} {
		var doc struct {
			ID      string                     `json:"$id"`
			AnyOf   []json.RawMessage          `json:"anyOf"`
			Defs    map[string]json.RawMessage `json:"$defs"`
			Samples []json.RawMessage          `json:"examples"`
		}
		require.NoError(t, json.Unmarshal([]byte(data), &doc))
		require.Equal(t, "https://sq.io/jsonschema/"+jsonschema.Revision()+"/cmd/config/config-"+name+".schema.json", doc.ID)
		require.Len(t, doc.AnyOf, 2)
		require.Contains(t, doc.Defs, "VerboseOption")
		require.NotEmpty(t, doc.Samples)
	}

	for _, tc := range []struct{ args, message string }{
		{"get", "accepts 1"},
		{"get format theme", "accepts 1"},
		{"get future.option", "invalid option key"},
		{"get format --src @missing", "does not apply to sources"},
		{"get conn.max-open --src=", "invalid --src handle"},
		{"ls --src @bad-handle", "invalid --src handle"},
		{"ls --yaml", "incompatible"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			cmd := append([]string{"config"}, strings.Fields(tc.args)...)
			cmd = append(cmd, "--jsonschema", "-M")
			require.ErrorContains(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, cmd), tc.message)
			require.Empty(t, out.String())
			require.True(t, json.Valid(stderr.Bytes()), stderr.String())
		})
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, invalid, data)
}

const configSchemaFixture = `options:
  verbose: true
  format: json
  future.option: extension
  conn.max-open: 5
  conn.max-idle-time: 30s
  tuning.scan-buffer-limit: 64KB
  tuning.buffer-spill-limit: 4096
collection:
  sources:
    - handle: '@fixture'
      driver: sqlite3
      location: sqlite3://fixture.db
      options:
        conn.max-open: 0
`

func TestCmdConfigOutputParity(t *testing.T) {
	for _, format := range []string{"--json", "--yaml"} {
		t.Run(format, func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush()
			read := func(args ...string) string {
				t.Helper()
				cmd := append([]string{"config"}, args...)
				cmd = append(cmd, format)
				require.NoError(t, tr.Reset().Exec(cmd...))
				if format == "--yaml" {
					data, err := yaml.YAMLToJSON(tr.Out.Bytes())
					require.NoError(t, err)
					return string(data)
				}
				return tr.Out.String()
			}
			require.JSONEq(t, `{}`, read("ls"))
			require.JSONEq(t, `{"conn.max-open":null}`, read("get", "conn.max-open"))

			path := filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml")
			require.NoError(t, os.WriteFile(path, []byte(configSchemaFixture), 0o600))
			require.JSONEq(t, `{"verbose":true,"format":"json","future.option":"extension",`+
				`"conn.max-open":5,"conn.max-idle-time":"30s","tuning.scan-buffer-limit":"64KB",`+
				`"tuning.buffer-spill-limit":"4KB"}`,
				read("ls", "--verbose=false"))
			require.JSONEq(t, `{"conn.max-idle-time":"30s","conn.max-open":0}`,
				read("ls", "--src=@fixture", "--verbose=false"))
			require.JSONEq(t, `{"conn.max-open":0}`,
				read("get", "conn.max-open", "--src=@fixture", "--verbose=false"))
			require.JSONEq(t, `{"conn.max-idle-time":"30s"}`,
				read("get", "conn.max-idle-time", "--src=@fixture", "--verbose=false"))

			// Both commands take verbosity from the saved config.
			var listed map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(read("ls", "--src=@fixture")), &listed))
			for _, tc := range []struct {
				key, origin, value string
				isSet              bool
			}{
				{"conn.max-open", "source", `0`, true},
				{"conn.max-idle-time", "base", `"30s"`, false},
				{"conn.max-lifetime", "default", `"10m0s"`, false},
			} {
				got := read("get", tc.key, "--src=@fixture")
				require.JSONEq(t, string(listed[tc.key]), got, tc.key)
				var fields map[string]any
				require.NoError(t, json.Unmarshal([]byte(got), &fields))
				require.Equal(t, tc.origin, fields["source"], tc.key)
				require.Equal(t, tc.isSet, fields["is_set"], tc.key)
				value, err := json.Marshal(fields["value"])
				require.NoError(t, err)
				require.JSONEq(t, tc.value, string(value), tc.key)
			}
		})
	}
}

func testConfigOptionSchemas(t *testing.T, v outputValidator) {
	t.Helper()
	const get, list = "config/config-get", "config/config-ls"
	tr := testrun.New(t.Context(), t, nil).Hush()
	run := func(schema string, args ...string) {
		t.Helper()
		cmd := append([]string{"config"}, args...)
		require.NoError(t, tr.Reset().Exec(append(cmd, "-jM")...))
		v.validate(t, schema, tr.Out.Bytes())
	}
	run(list, "ls")
	run(get, "get", "conn.max-open")
	path := filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml")
	require.NoError(t, os.WriteFile(path, []byte(configSchemaFixture), 0o600))
	for _, verbose := range []string{"--verbose=false", "--verbose=true"} {
		run(list, "ls", verbose)
		run(list, "ls", verbose, "--src=@fixture")
		for _, key := range []string{"conn.max-open", "conn.max-idle-time", "conn.max-lifetime"} {
			run(get, "get", key, verbose, "--src=@fixture")
		}
	}
	for _, schema := range []string{get, list} {
		// A consumer using this revision may encounter options added by a newer build.
		v.validate(t, schema, []byte(`{"future.option":true}`))
		for _, invalid := range []string{
			`{"conn.max-open":"5"}`, `{"format":0}`, `{"verbose":{"key":"verbose"}}`, `{"tuning.buffer-spill-limit":4096}`,
		} {
			v.checkOutput(t, schema, []byte(invalid), false)
		}
	}
	for _, invalid := range []string{"{}", `{"format":"json","verbose":true}`} {
		v.checkOutput(t, get, []byte(invalid), false)
	}
}
