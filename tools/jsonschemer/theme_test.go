package main

import (
	"path/filepath"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/schematest"
	"github.com/neilotoole/sq/themes"
)

func TestThemeSchema(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	check := schematest.Sourcemeta(t, root)
	path := filepath.Join(root, "jsonschema", "theme.schema.json")
	entries, err := themes.FS.ReadDir(".")
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	for _, entry := range entries {
		t.Run(entry.Name(), func(t *testing.T) {
			data, err := themes.FS.ReadFile(entry.Name())
			require.NoError(t, err)
			require.Contains(t, string(data), "# yaml-language-server: $schema=../jsonschema/theme.schema.json\n")
			input, err := yaml.YAMLToJSON(data)
			require.NoError(t, err)
			checkInstance(t, check, path, input, true)
		})
	}
	for _, invalid := range []string{
		"styles: { unknown-element: { fg: blue } }",
		"light: { styles: { header: { fg: 256 } } }",
		"styles: { header: { fg: 15 } }",
		"styles: { header: { fg: nope } }",
		"styles: { header: { attrs: [bold, bold] } }",
		"styles: { header: { attrs: [invalid] } }",
		"dark: { styles: { header: { color: blue } } }",
		"extends: '../other'",
	} {
		t.Run(invalid, func(t *testing.T) {
			input, err := yaml.YAMLToJSON([]byte(invalid))
			require.NoError(t, err)
			checkInstance(t, check, path, input, false)
		})
	}
}
