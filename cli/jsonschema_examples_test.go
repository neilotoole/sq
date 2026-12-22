package cli_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJSONSchemaInspectExamples(t *testing.T) {
	read := func(mode string) json.RawMessage {
		t.Helper()
		var doc struct {
			Examples []json.RawMessage `json:"examples"`
		}
		require.NoError(t, json.Unmarshal(schemaFile(t, "inspect/inspect--"+mode), &doc))
		require.NotEmpty(t, doc.Examples)
		return doc.Examples[0]
	}
	var src map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(read("source"), &src))
	var tables []json.RawMessage
	require.NoError(t, json.Unmarshal(src["tables"], &tables))
	require.Len(t, tables, 1)
	require.JSONEq(t, string(tables[0]), string(read("table")))
	require.JSONEq(t, "1", string(src["table_count"]))
	require.JSONEq(t, "0", string(src["view_count"]))
	for _, field := range []string{"table_count", "view_count", "tables"} {
		delete(src, field)
	}
	overview, err := json.Marshal(src)
	require.NoError(t, err)
	require.JSONEq(t, string(overview), string(read("overview")))
	for mode, field := range map[string]string{"catalogs": "catalog", "schemata": "schema"} {
		var rows []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(read(mode), &rows))
		count := 0
		for _, r := range rows {
			if string(r["active"]) == "true" {
				count++
				require.JSONEq(t, string(src[field]), string(r[field]))
			}
		}
		require.Equal(t, 1, count)
	}
}
