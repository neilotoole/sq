package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/jsonschema"
	"github.com/neilotoole/sq/testh/tu"
)

func TestJSONSchemaHelp(t *testing.T) {
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	t.Setenv("FORCE_COLOR", "")
	invalid := []byte("invalid: [\n")
	cfg := filepath.Join(dir, "sq.yml")
	require.NoError(t, os.WriteFile(cfg, invalid, 0o600))
	type flagInfo struct {
		Short       string
		Description string
		Default     any
		Inherited   bool
		Deprecated  string
		ConfigKey   string   `json:"config_key"`
		Conflicts   []string `json:"conflicts_with"`
		Values      []string `json:"supported_values"`
	}
	type form struct{ Syntax string }
	type argument struct {
		Name     string
		Required bool
		Forms    []form
	}
	type command struct {
		Runnable      bool
		Documentation string
		Subcommands   []string
		Flags         map[string]flagInfo
		Arguments     []argument
		Modes         map[string]struct {
			URL      string `json:"jsonschema"`
			Argument string
		}
	}
	read := func(args ...string) map[string]command {
		t.Helper()
		var out, stderr bytes.Buffer
		require.NoError(t,
			cli.Execute(t.Context(), nil, nil, &out, &stderr, append([]string{"help"}, args...)),
			stderr.String())
		require.Empty(t, stderr.String())
		var doc struct {
			JSONSchema buildinfo.JSONSchema `json:"jsonschema"`
			Commands   map[string]command   `json:"commands"`
		}
		require.NoError(t, json.Unmarshal(out.Bytes(), &doc))
		require.Equal(t, buildinfo.JSONSchemaFor(jsonschema.Revision()), doc.JSONSchema)
		require.NotEmpty(t, doc.Commands)
		return doc.Commands
	}
	all := read("--json")
	require.False(t, all["jsonschema"].Runnable)
	require.Equal(t, []string{"jsonschema config", "jsonschema error", "jsonschema theme"}, all["jsonschema"].Subcommands)
	for _, hidden := range []string{"x", "x progress", "slq", "man"} {
		require.NotContains(t, all, hidden)
	}
	for _, path := range []string{"sq", "driver ls", "config keyring ls", "completion bash", "help", "inspect"} {
		require.Contains(t, all, path)
	}
	driver := read("driver", "-jMc")
	require.Len(t, driver, 2)
	require.Equal(t, all["driver ls"], driver["driver ls"])
	alias := read("skills", "ls", "-f", "json")
	require.Len(t, alias, 1)
	require.Equal(t, all["skill ls"], alias["skill ls"])
	require.False(t, all["driver"].Runnable)
	require.False(t, all["config theme"].Runnable)
	require.Equal(t, "https://sq.io/docs/cmd/config-theme", all["config theme"].Documentation)
	require.Contains(t, all["diff"].Flags["format"].Values, "json")
	require.NotContains(t, all["diff"].Flags["format"].Values, "xlsx")
	require.True(t, all["driver ls"].Runnable)
	require.True(t, all["sq"].Runnable)
	require.Len(t, all["sq"].Arguments, 1)
	require.Equal(t, "query", all["sq"].Arguments[0].Name)
	require.True(t, all["sq"].Arguments[0].Required)
	require.Equal(t, []argument{{Name: "theme", Required: true}}, all["config theme set"].Arguments)
	require.Equal(t, []argument{{Name: "theme"}}, all["config theme show"].Arguments)
	args := read("explore", "--json")["explore"].Arguments
	require.Len(t, args, 1)
	require.Equal(t, "target", args[0].Name)
	require.False(t, args[0].Required)
	require.Equal(t, []form{{"@HANDLE"}, {"@HANDLE.TABLE"}, {".TABLE"}}, args[0].Forms)
	require.Equal(t, []string{"driver ls"}, all["driver"].Subcommands)
	flags := all["inspect"].Flags
	require.NotContains(t, flags, "input")
	require.True(t, flags["verbose"].Inherited)
	require.Equal(t, "compact", flags["compact"].ConfigKey)
	require.Equal(t, "O", flags["overview"].Short)
	require.Equal(t, false, flags["overview"].Default)
	require.Contains(t, flags["overview"].Description, "tables")
	require.NotContains(t, flags["format"].Description, "csv")
	require.Equal(t, []any{}, all["sq"].Flags["arg"].Default)
	require.Equal(t, []string{"catalogs", "dbprops", "schemata"}, flags["overview"].Conflicts)
	require.Contains(t, flags["format"].Values, "json")
	require.Len(t, all["inspect"].Modes, 6)
	require.Equal(t, []string{"html", "markdown", "output", "text", "yaml"}, flags["jsonschema"].Conflicts)
	for _, name := range flags["jsonschema"].Conflicts {
		require.Contains(t, flags[name].Conflicts, "jsonschema")
	}
	require.Contains(t, flags["jsonschema"].Description, "without running")
	require.Empty(t, flags["no-progress"].Description)
	require.Equal(t, "secrets.reveal", flags["reveal"].ConfigKey)
	require.Equal(t, "secrets.reveal", flags["no-redact"].ConfigKey)
	require.Contains(t, flags["no-redact"].Deprecated, "--reveal")
	require.Equal(t, "secrets.store", all["add"].Flags["store"].ConfigKey)
	require.Equal(t, []string{"inline", "keyring"}, all["add"].Flags["store"].Values)
	require.Len(t, all["mv"].Modes, 2)
	for _, name := range []string{"source", "group"} {
		require.Equal(t, name, all["mv"].Modes[name].Argument)
	}
	require.Contains(t, all["rm"].Modes, "default")
	contracts, err := cli.OutputContracts()
	require.NoError(t, err)
	globals := make(map[string]string)
	for _, c := range contracts {
		if c.Global != "" {
			name := "jsonschema " + c.Global
			require.True(t, all[name].Runnable)
			require.Empty(t, all[name].Modes)
			require.Equal(t, all[name], read("jsonschema", "-j")[name])
			globals[c.Global] = c.URL(jsonschema.Revision())
			continue
		}
		key := c.Mode
		if key == "" {
			key = "default"
		}
		require.Equal(t, c.URL(jsonschema.Revision()), all[c.Command].Modes[key].URL)
	}
	require.Equal(t, buildinfo.JSONSchemaFor(jsonschema.Revision()).Global, globals)
	for _, args := range [][]string{
		{"help", "driver", "missing", "--json"},
		{"help", "driver", "ls", "extra", "-j"},
		{"help", "config", "keyring", "list", "-j"},
		{"help", "skill", "list", "-j"},
		{"help", "-f", "csv"},
		{"help", "-j", "-f", "text"},
	} {
		var out, stderr bytes.Buffer
		require.Error(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, args))
		require.Empty(t, out.String())
		require.True(t, json.Valid(stderr.Bytes()))
	}
	data, err := os.ReadFile(cfg)
	require.NoError(t, err)
	require.Equal(t, invalid, data)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestCmdHelp_ConfigSet(t *testing.T) {
	for _, args := range [][]string{
		{"help", "config", "set"},
		{"help", "config", "set", "--format", "text"},
		{"config", "set", "--help"},
	} {
		tr := testrun.New(t.Context(), t, nil)
		require.NoError(t, tr.Exec(args...))
		require.Empty(t, tr.ErrOut.String())
		require.Contains(t, tr.Out.String(), "sq config set OPTION VALUE")
	}

	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("config", "set", "conn.max-open", "--help"))
	require.Contains(t, tr.Out.String(), "sq config set conn.max-open 0")
}

func TestCmdHelp_ErrorFormat(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	for _, tc := range []struct {
		args     []string
		wantJSON bool
	}{
		{[]string{"--bogus"}, false},
		{[]string{"--yaml"}, false},
		{[]string{"--format", "text", "missing"}, false},
		{[]string{"--json", "--bogus"}, true},
		{[]string{"--format", "json", "--bogus"}, true},
		{[]string{"--jsonschema", "--bogus"}, true},
		{[]string{"--error.format=json", "--bogus"}, true},
		{[]string{"--error.format=text", "-j", "--bogus"}, false},
	} {
		var out, stderr bytes.Buffer
		args := append([]string{"help"}, tc.args...)
		require.Error(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, args))
		require.Empty(t, out.String())
		if tc.wantJSON {
			require.True(t, json.Valid(stderr.Bytes()), "args %v: %s", args, stderr.String())
		} else {
			require.Contains(t, stderr.String(), "sq: unknown", "args %v", args)
		}
	}
}

func TestCmdHelp_UnknownTopic(t *testing.T) {
	for _, args := range [][]string{
		{"help", "driver", "missing", "--error.format=json"},
		{"help", "driver", "missing", "--json"},
		{"help", "driver", "missing", "--jsonschema"},
	} {
		tr := testrun.New(t.Context(), t, nil).Hush()
		require.ErrorContains(t, tr.Exec(args...), `unknown help topic "driver missing"`)
		require.JSONEq(t, `{"error":"unknown help topic \"driver missing\""}`, tr.ErrOut.String())
	}
}

func TestCmdHelp_Hidden(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("help", "man", "--format=table"))
	require.Contains(t, tr.Out.String(), "sq man")
	for _, flag := range []string{"--json", "--jsonschema"} {
		tr = tr.Reset().Hush()
		require.ErrorContains(t, tr.Exec("help", "man", flag), "unknown help topic")
		require.Empty(t, tr.Out.String())
	}
	require.NotContains(t, testComplete(t, nil, "help", "ma").stdout, "man")
}

// TestCmdHelp_Hidden_db checks that nothing lists the db commands, but that
// they still have help and completion for anyone who uses them.
func TestCmdHelp_Hidden_db(t *testing.T) {
	const short = "Useful database actions"
	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("help", "--all"))
	require.NotContains(t, tr.Out.String(), short)

	tr = tr.Reset()
	require.NoError(t, tr.Exec("help"))
	require.NotRegexp(t, `(?m)^  Data .* db\b`, tr.Out.String())

	tr = tr.Reset()
	require.NoError(t, tr.Exec("help", "--json"))
	require.NotContains(t, tr.Out.String(), short)
	require.NotContains(t, testComplete(t, nil, "d").stdout, short)
	require.NotContains(t, testComplete(t, nil, "help", "d").stdout, short)

	tr = tr.Reset()
	require.NoError(t, tr.Exec("help", "db"))
	require.Contains(t, tr.Out.String(), short)
	require.Contains(t, testComplete(t, nil, "db", "").stdout, "exec")
}

func TestCmdHelp_Completion(t *testing.T) {
	c := testComplete(t, nil, "help", "driver", "")
	require.Contains(t, c.stdout, "ls")
	globals := testComplete(t, nil, "jsonschema", "").stdout
	require.Contains(t, globals, "config")
	require.Contains(t, globals, "error")
	require.Contains(t, globals, "theme")
}
