package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInspect(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	files, err := generate(root, "rev1", io.Discard)
	require.NoError(t, err)
	const col = `{"name":"x","position":0,"primary_key":false,"base_type":"text",
 "column_type":"text","kind":"null","nullable":true}`
	const table = `{"name":"t","row_count":0,"size":0,"columns":[` + col + `]}`
	const overview = `{"handle":"@x","location":"x","name":"x","name_fq":"x","driver":"x",
 "db_driver":"x","db_product":"x","db_version":"x"}`
	const empty = `{"name":"t","row_count":0,"columns":null}`
	prefix := overview[:len(overview)-1] + `,"table_count":0,"view_count":0,"tables":`
	cases := []struct {
		mode, input string
		valid       bool
	}{
		{"table", table, true},
		{"table", empty, true},
		{"table", strings.Replace(table, `"size":0`, `"size":null`, 1), false},
		{"table", strings.Replace(table, `"size":0`, `"fk":{}`, 1), false},
		{"table", strings.Replace(table, `"size":0`, `"indexes":[]`, 1), false},
		{"table", strings.Replace(table, `"null"`, `null`, 1), false},
		{"table", strings.Replace(table, `"null"`, `"bogus"`, 1), false},
		{"table", strings.Replace(table, `"position":0`, `"position":1.5`, 1), false},
		{"table", strings.Replace(table, `"position":0`, `"position":-1`, 1), false},
		{"source", prefix + "null}", true},
		{"source", prefix + "[]}", true},
		{"source", prefix + "[" + empty + "]}", true},
		{"source", overview, false},
		{"overview", overview, true},
		{"overview", prefix + "[]}", false},
		{"dbprops", `{"specific":[true,1,{}]}`, true},
		{"dbprops", "{}", true},
		{"dbprops", "null", false},
		{"catalogs", `[{"catalog":"x","active":false}]`, false},
		{"catalogs", "[]", true},
		{"catalogs", "null", false},
		{"schemata", `[{"catalog":"x","schema":"y","active":true}]`, true},
		{"schemata", "[]", true},
		{"schemata", "null", false},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			err := validate(bytes.NewReader(files["cmd/inspect--"+tc.mode+".schema.json"]), strings.NewReader(tc.input))
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err, tc.input)
			}
		})
	}
}
