package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublicDefinitions(t *testing.T) {
	var warnings bytes.Buffer
	files, err := generate("rev1", &warnings)
	require.NoError(t, err)
	require.NotContains(t, warnings.String(), "unused JSON Schema definition")
	table := []string{"CheckConstraint", "Column", "ForeignKey", "ForeignKeyGroup", "Index", "Trigger", "UniqueConstraint"}
	for path, want := range map[string][]string{
		"add/add":                   {"SourceOptions"},
		"mv/mv--source":             {"SourceOptions"},
		"mv/mv--group":              {"Group", "Source", "SourceOptions"},
		"rm/rm":                     {"Source", "SourceOptions"},
		"help/help":                 {"Argument", "ArgumentForm", "Command", "Flag", "Mode"},
		"src/src":                   {"SourceOptions"},
		"group/group":               {"Group", "Source", "SourceOptions"},
		"ls/ls":                     {"Source", "SourceOptions"},
		"ls/ls--group":              {"Group", "Source", "SourceOptions"},
		"version/version":           {"Host", "JSONSchema"},
		"cache/cache-stat":          nil,
		"cache/cache-location":      nil,
		"config/config-location":    nil,
		"driver/driver-ls":          {"Driver"},
		"inspect/inspect--catalogs": {"Catalog"},
		"inspect/inspect--schemata": {"Schema"},
		"inspect/inspect--table":    table,
		"inspect/inspect--source":   append(table, "Table"),
		"inspect/inspect--dbprops":  nil,
		"inspect/inspect--overview": nil,
	} {
		var doc struct {
			Defs map[string]struct{ Description string } `json:"$defs"`
		}
		require.NoError(t, json.Unmarshal(files["cmd/"+path+".schema.json"], &doc))
		require.Len(t, doc.Defs, len(want), path)
		for _, name := range want {
			require.Contains(t, doc.Defs, name, path)
			require.NotEmpty(t, doc.Defs[name].Description, "%s: %s", path, name)
		}
	}
}
