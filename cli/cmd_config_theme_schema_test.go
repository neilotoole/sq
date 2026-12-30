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
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/jsonschema"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/testh/tu"
)

func TestJSONSchemaConfigThemePreview(t *testing.T) {
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	cfg := filepath.Join(dir, "sq.yml")
	invalid := []byte("invalid: [\n")
	require.NoError(t, os.WriteFile(cfg, invalid, 0o600))

	list := previewConfigThemeSchema(t, "ls")
	show := previewConfigThemeSchema(t, "show")
	require.Equal(t, list, previewConfigThemeSchema(t, "list"))
	require.Equal(t, show, previewConfigThemeSchema(t, "show", "absent", "--mode", "light", "-v"))

	var doc struct {
		Defs map[string]struct {
			Enum       []string `json:"enum"`
			Properties map[string]struct {
				Ref string `json:"$ref"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(show, &doc))
	var want []string
	for _, key := range theme.AllKeys() {
		want = append(want, key.String())
	}
	require.Equal(t, want, doc.Defs["ElementKey"].Enum)
	for _, name := range []string{"ThemeElement", "ThemeElementOrigin"} {
		require.Equal(t, "#/$defs/ElementKey", doc.Defs[name].Properties["key"].Ref)
	}

	for _, tc := range []struct{ args, message string }{
		{"ls extra", "unknown command"},
		{"show one two", "accepts at most 1 arg"},
		{"show bad.yml", "is a file name"},
		{"show absent --mode auto", "--mode must be dark or light"},
		{"show absent --yaml", "incompatible"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			args := strings.Fields("config theme " + tc.args + " --jsonschema -M")
			require.ErrorContains(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, args), tc.message)
			require.Empty(t, out.String())
			require.Contains(t, stderr.String(), tc.message)
		})
	}
	data, err := os.ReadFile(cfg)
	require.NoError(t, err)
	require.Equal(t, invalid, data)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func previewConfigThemeSchema(t *testing.T, command string, rest ...string) []byte {
	t.Helper()
	var out, stderr bytes.Buffer
	args := append([]string{"config", "theme", command, "--jsonschema", "-M"}, rest...)
	require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, args), stderr.String())
	require.Empty(t, stderr.String())
	var id struct {
		ID string `json:"$id"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &id))
	if command == "list" {
		command = "ls"
	}
	wantID := "https://sq.io/jsonschema/" + jsonschema.Revision() + "/cmd/config/config-theme-" + command + ".schema.json"
	require.Equal(t, wantID, id.ID)
	return out.Bytes()
}

func testConfigThemeOutputSchemas(t *testing.T, v outputValidator) {
	t.Helper()
	base := testrun.New(t.Context(), t, nil).Hush()
	writeUserTheme(t, base, "nord", `styles:
  header: { fg: 16, bg: 255, attrs: [bold, faint, italic, underline, reverse, strikethrough] }
  number: { fg: "#ABCDEF", bg: bright-black }
`)
	writeUserTheme(t, base, "broken", "styles: [\n")
	writeUserTheme(t, base, "invalid name", "styles: {}\n")
	for _, command := range []string{"ls", "show"} {
		t.Run(command, func(t *testing.T) {
			t.Setenv(config.EnvarConfig, tu.TempDir(t))
			schema := previewConfigThemeSchema(t, command)
			validate := func(t *testing.T, data []byte, valid bool) {
				t.Helper()
				v.checkOutput(t, "config/config-theme-"+command, data, valid)
			}
			for _, fm := range []string{"--json", "--yaml"} {
				tr := testrun.New(t.Context(), t, base).Hush()
				args := []string{"config", "theme", command, fm, "-M"}
				if command == "show" {
					args = append(args, "nord", "-v", "--mode", "light")
				}
				require.NoError(t, tr.Exec(args...))
				data := tr.Out.Bytes()
				if fm == "--yaml" {
					var err error
					data, err = yaml.YAMLToJSON(data)
					require.NoError(t, err)
				}
				validate(t, data, true)
				if command == "show" {
					var shown output.ThemeShow
					require.NoError(t, json.Unmarshal(data, &shown))
					elements := make(map[output.ThemeElementKey]output.ThemeElement, len(shown.Elements))
					for _, el := range shown.Elements {
						elements[el.Key] = el
					}
					require.Equal(t, "16", elements["header"].Fg)
					require.Equal(t, "255", elements["header"].Bg)
					require.Equal(t, colorz.AttrNames(), elements["header"].Attrs)
					require.Equal(t, "#abcdef", elements["number"].Fg)
					require.Equal(t, "bright-black", elements["number"].Bg)
				}
			}
			var doc struct {
				Examples []json.RawMessage `json:"examples"`
			}
			require.NoError(t, json.Unmarshal(schema, &doc))
			require.Len(t, doc.Examples, 1)
			validate(t, doc.Examples[0], true)
			testInvalidThemeSchemaOutput(t, command, doc.Examples[0], validate)
		})
	}
}

func testInvalidThemeSchemaOutput(t *testing.T, command string, example json.RawMessage,
	validate func(*testing.T, []byte, bool),
) {
	t.Helper()
	type mutation struct {
		object, key string
		value       any // nil removes the property.
	}
	cases := []mutation{
		{"info", "active", nil},
		{"info", "builtin", nil},
		{"info", "coverage", "both"},
		{"info", "min_color_depth", "truecolor"},
		{"info", "shadows_builtin", false},
		{"terminal", "background_timed_out", false},
		{"terminal", "mode", "auto"},
		{"terminal", "mode_source", "unknown"},
		{"terminal", "color_depth", 256},
		{"terminal", "mode_source", nil},
	}
	if command == "show" {
		cases = append(cases,
			mutation{"info", "broken", "invalid YAML"}, mutation{"info", "coverage", nil},
			mutation{"element", "key", "table.not-an-element"}, mutation{"origin", "key", "not-an-element"},
			mutation{"element", "fg", "15"}, mutation{"element", "bg", "256"},
			mutation{"element", "fg", 16}, mutation{"element", "fg", "#123"},
			mutation{"element", "fg", "navy"}, mutation{"element", "attrs", []string{"blink"}},
			mutation{"element", "attrs", []string{"bold", "bold"}},
		)
	}
	for _, tc := range cases {
		t.Run(tc.object+"/"+tc.key, func(t *testing.T) {
			var output map[string]any
			require.NoError(t, json.Unmarshal(example, &output))
			objects := map[string]map[string]any{"terminal": output["terminal"].(map[string]any)}
			if command == "ls" {
				objects["info"] = output["themes"].([]any)[0].(map[string]any)
			} else {
				objects["info"] = output
				objects["element"] = output["elements"].([]any)[0].(map[string]any)
				objects["origin"] = objects["element"]["origin"].(map[string]any)
			}
			if tc.value == nil {
				delete(objects[tc.object], tc.key)
			} else {
				objects[tc.object][tc.key] = tc.value
			}
			data, err := json.Marshal(output)
			require.NoError(t, err)
			validate(t, data, false)
		})
	}
}
