package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/schematest"
	"github.com/neilotoole/sq/testh/tu"
)

func TestInspect(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	files, err := generate("dev", io.Discard)
	require.NoError(t, err)
	dir := tu.TempDir(t)
	require.NoError(t, files.write(dir))
	check := schematest.Sourcemeta(t, root)
	const col = `{"name":"x","position":1,"primary_key":false,"base_type":"text",
 "column_type":"text","kind":"null","nullable":true}`
	const table = `{"name":"t","row_count":0,"size":0,"columns":[` + col + `]}`
	const overview = `{"handle":"@x","location":"x","name":"x","name_fq":"x","driver":"x",
 "db_driver":"x","db_product":"x","db_version":"x"}`
	const index = `"indexes":[{"name":"x","table":"t","columns":["x"],"unique":false,"primary":false}]`
	const flags = `"position":1,"identity":true,"generated":true,"auto_increment":true`
	const empty = `{"name":"t","row_count":0,"columns":[]}`
	const nested = `"layout":{"partitioning":{"method":"range","keys":[{"column":"x"}],
 "subpartitioning":{"method":"hash","keys":[{"expr":"x+1"}]}}}`
	withLayout := func(layout string) string {
		return strings.Replace(table, `"size":0`, layout, 1)
	}
	withParams := func(params string) string {
		return strings.Replace(table, `"position":1`, `"position":1,"type_params":`+params, 1)
	}
	prefix := overview[:len(overview)-1] + `,"table_count":0,"view_count":0,"tables":`
	cases := []struct {
		mode, input string
		valid       bool
	}{
		{"table", table, true},
		{"table", empty, true},
		{"table", strings.Replace(empty, "[]", "null", 1), false},
		{"table", strings.Replace(table, `"row_count":0`, `"row_count":null`, 1), true},
		{"table", strings.Replace(table, `"row_count":0`, `"row_count":-1`, 1), false},
		{"table", strings.Replace(table, `"size":0`, `"size":-1`, 1), false},
		{"table", strings.Replace(table, `"size":0`, `"comment":""`, 1), false},
		{"table", strings.Replace(table, `"size":0`, `"comment":" "`, 1), true},
		{"table", strings.Replace(table, `"size":0`, `"triggers":[{"name":"x","table":"t","enabled":false}]`, 1), true},
		{"table", strings.Replace(table, `"size":0`, index, 1), false},
		{"table", strings.Replace(table, `"position":1`, flags, 1), true},
		{"table", strings.Replace(table, `"size":0`, `"size":null`, 1), false},
		{"table", strings.Replace(table, `"size":0`, `"fk":{}`, 1), false},
		{"table", withLayout(`"layout":{}`), false},
		{"table", withLayout(`"layout":{"sort_order":[{"column":"x","direction":"desc","nulls":"first"}]}`), true},
		{"table", withLayout(`"layout":{"sort_order":[{"column":"x","expr":"x","direction":"asc"}]}`), false},
		{"table", withLayout(nested), true},
		{"table", withLayout(strings.Replace(nested, "hash", "invalid", 1)), false},
		{"table", withParams(`{"scale":0}`), true},
		{"table", withParams(`{"time_zone":{"name":"UTC"}}`), true},
		{"table", withParams(`{"time_zone":{"clause":"with_time_zone"}}`), true},
		{"table", withParams(`{"time_zone":{"clause":"invalid"}}`), false},
		{"table", withParams(`{"time_zone":{"clause":"with_time_zone","name":"UTC"}}`), false},
		{"table", strings.Replace(table, `"size":0`, `"indexes":[]`, 1), false},
		{"table", strings.Replace(table, `"null"`, `null`, 1), false},
		{"table", strings.Replace(table, `"null"`, `"bogus"`, 1), false},
		{"table", strings.Replace(table, `"position":1`, `"position":1.5`, 1), false},
		{"table", strings.Replace(table, `"position":1`, `"position":0`, 1), false},
		{"table", strings.Replace(table, `"position":1`, `"position":-1`, 1), false},
		{"source", prefix + "null}", false},
		{"source", prefix + "[" + strings.Replace(empty, "[]", "null", 1) + "]}", false},
		{"source", strings.Replace(prefix, `"view_count":0`, `"view_count":-1`, 1) + "[]}", false},
		{"source", strings.Replace(prefix, `"table_count":0`, `"table_count":-1`, 1) + "[]}", false},
		{"source", strings.Replace(prefix, `"tables":`, `"size":-1,"tables":`, 1) + "[]}", false},
		{"source", prefix + "[]}", true},
		{"source", prefix + "[" + empty + "]}", true},
		{"source", overview, false},
		{"overview", overview, true},
		{"overview", strings.Replace(overview, "}", `,"size":-1}`, 1), false},
		{"overview", strings.Replace(overview, "}", `,"size":0}`, 1), true},
		{"overview", strings.Replace(overview, `"name":"x"`, `"name":""`, 1), true},
		{"overview", prefix + "[]}", false},
		{"dbprops", `{"specific":[true,1,{}]}`, true},
		{"dbprops", "{}", true},
		{"dbprops", "null", false},
		{"catalogs", `[{"catalog":"x","active":false}]`, false},
		{"catalogs", "[]", true},
		{"catalogs", "null", false},
		{"schemata", `[{"catalog":"x","schema":"y","active":true}]`, true},
		{"schemata", "[]", true},
		{"schemata", `[{"catalog":"x","schema":"y","owner":""}]`, false},
		{"schemata", "null", false},
	}
	for _, field := range []string{"identity", "generated", "auto_increment"} {
		t.Run(field, func(t *testing.T) {
			const path = "cmd/inspect/inspect--table.schema.json"
			doc := strings.Replace(table, `"position":1`, `"position":1,"`+field+`":false`, 1)
			checkInstance(t, check, filepath.Join(dir, path), []byte(doc), false)
		})
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			path := filepath.Join(dir, "cmd", "inspect/inspect--"+tc.mode+".schema.json")
			checkInstance(t, check, path, []byte(tc.input), tc.valid)
		})
	}
}
