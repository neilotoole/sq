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
		"driver/ls":         {"Driver"},
		"inspect--catalogs": {"Catalog"},
		"inspect--schemata": {"Schema"},
		"inspect--table":    table,
		"inspect--source":   append(table, "Table"),
		"inspect--dbprops":  nil,
		"inspect--overview": nil,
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
