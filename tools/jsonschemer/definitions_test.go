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
	table := []string{
		"CheckConstraint", "Column", "ForeignKey", "ForeignKeyGroup", "Index", "KeyPart", "Layout",
		"Partitioning", "SortKeyPart", "TimeZone", "Trigger", "TypeInfo", "TypeParams", "UniqueConstraint",
	}
	for path, want := range map[string][]string{
		"config": {
			"Options", "Source", "SourceOptions", "BigQueryOptions", "CSVOptions", "MySQLOptions",
			"CassandraOptions", "DatabricksOptions",
		},
		"theme":                         {"color", "elementKey", "section", "style", "styles"},
		"cmd/config/config-get":         {"VerboseOption"},
		"cmd/config/config-ls":          {"VerboseOption"},
		"error":                         {"ErrorStack", "ParseError", "ParseIssue", "StackError"},
		"cmd/add/add":                   {"SourceOptions"},
		"cmd/mv/mv--source":             {"SourceOptions"},
		"cmd/mv/mv--group":              {"Group", "Source", "SourceOptions"},
		"cmd/rm/rm":                     {"Source", "SourceOptions"},
		"cmd/help/help":                 {"Argument", "ArgumentForm", "Command", "Flag", "JSONSchema", "Mode"},
		"cmd/src/src":                   {"SourceOptions"},
		"cmd/group/group":               {"Group", "Source", "SourceOptions"},
		"cmd/ls/ls":                     {"Source", "SourceOptions"},
		"cmd/ls/ls--group":              {"Group", "Source", "SourceOptions"},
		"cmd/tbl/tbl-copy":              nil,
		"cmd/tbl/tbl-truncate":          {"TruncatedTable"},
		"cmd/version/version":           {"Host", "JSONSchema"},
		"cmd/cache/cache-stat":          nil,
		"cmd/cache/cache-location":      nil,
		"cmd/config/config-location":    nil,
		"cmd/config/config-theme-ls":    {"ThemeInfo", "ThemeTerminal"},
		"cmd/config/config-theme-show":  {"ElementKey", "ThemeElement", "ThemeElementOrigin", "ThemeTerminal"},
		"cmd/driver/driver-ls":          {"Driver"},
		"cmd/inspect/inspect--catalogs": {"Catalog"},
		"cmd/inspect/inspect--schemata": {"Schema"},
		"cmd/inspect/inspect--table":    table,
		"cmd/inspect/inspect--source":   append(table, "Table", "Dialect"),
		"cmd/inspect/inspect--dbprops":  nil,
		"cmd/inspect/inspect--overview": {"Dialect"},
	} {
		var doc struct {
			Defs map[string]struct{ Description string } `json:"$defs"`
		}
		require.NoError(t, json.Unmarshal(files[path+".schema.json"], &doc))
		require.Len(t, doc.Defs, len(want), path)
		for _, name := range want {
			require.Contains(t, doc.Defs, name, path)
			require.NotEmpty(t, doc.Defs[name].Description, "%s: %s", path, name)
		}
	}
}
