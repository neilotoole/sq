package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	validator "github.com/pb33f/jsonschema/v6"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/testh/schematest"
	"github.com/neilotoole/sq/testh/tu"
)

func checkInstance(t *testing.T, check schematest.Check, path string, data []byte, valid bool) {
	t.Helper()
	schema, err := os.ReadFile(path)
	require.NoError(t, err)
	err = validate(bytes.NewReader(schema), bytes.NewReader(data))
	check(t, path, data, valid)
	if valid {
		require.NoError(t, err)
	} else {
		var invalid *validator.ValidationError
		require.ErrorAs(t, err, &invalid, "%s", data)
	}
}

func TestLargeInteger(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	check := schematest.Sourcemeta(t, root)
	path := filepath.Join(tu.TempDir(t), "integer.schema.json")
	const schema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","const":9007199254740993}`
	require.NoError(t, os.WriteFile(path, []byte(schema), 0o600))
	checkInstance(t, check, path, []byte("9007199254740993"), true)
	checkInstance(t, check, path, []byte("9007199254740992"), false)
}

func TestValidator(t *testing.T) {
	for _, tc := range []struct {
		schema, input string
	}{
		{"{}", ""},
		{"{}", "[] []"},
		{`{"$ref":"file:///tmp/schema.json"}`, "{}"},
		{`{"$ref":"https://example.invalid/external.json"}`, "{}"},
	} {
		err := validate(strings.NewReader(tc.schema), strings.NewReader(tc.input))
		require.Error(t, err)
	}
}

func TestGenerate(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	files, err := generate("dev", io.Discard)
	require.NoError(t, err)
	other, err := generate("dev", io.Discard)
	require.NoError(t, err)
	require.Equal(t, files, other)
	dir := tu.TempDir(t)
	require.NoError(t, files.write(dir))
	got, err := readCollection(dir)
	require.NoError(t, err)
	require.Equal(t, files, got)
	check := schematest.Sourcemeta(t, root)
	checkInstance(t, check, filepath.Join("testdata", "schema-catalog.json"), files[catalogFile], true)
	var cat catalog
	require.NoError(t, json.Unmarshal(files[catalogFile], &cat))
	contracts, err := cli.OutputContracts()
	require.NoError(t, err)
	require.Len(t, cat.Schemas, len(contracts))
	for i, entry := range contracts {
		var schema struct {
			Title    string            `json:"title"`
			Examples []json.RawMessage `json:"examples"`
		}
		require.NoError(t, json.Unmarshal(files[entry.Path()], &schema))
		require.Equal(t, schema.Title, cat.Schemas[i].Name)
		require.Equal(t, entry.URL("dev"), cat.Schemas[i].URL)
		if entry.Global == "" {
			require.True(t, strings.HasSuffix(schema.Title, " --json"))
		} else {
			require.Equal(t, "sq jsonschema "+entry.Global, schema.Title)
		}
		require.NotEmpty(t, schema.Examples, entry.Path())
		for _, example := range schema.Examples {
			check(t, filepath.Join(dir, entry.Path()), example, true)
		}
	}
	for _, invalid := range []string{
		`{}`, `{"error":null}`, `{"error":"oops","stack":[null]}`,
		`{"error":"syntax","parse_error":{"input":"x","issues":[]}}`,
		`{"error":"syntax","parse_error":{"input":"x","issues":[{"line":1,"col":0,"msg":"oops"}]}}`,
	} {
		checkInstance(t, check, filepath.Join(dir, "error.schema.json"), []byte(invalid), false)
	}
	path := filepath.Join(dir, "cmd", "driver", "driver-ls.schema.json")
	data := files["cmd/driver/driver-ls.schema.json"]
	require.Contains(t, string(data), "default_port is")
	const custom = `[{"type":"custom","description":"custom","user_defined":true,"is_sql":false,
"monotable":false,"is_embedded_sql":false,"default_port":-1}]`
	checkInstance(t, check, path, []byte(custom), true)
	for _, bad := range []string{
		strings.Replace(custom, `"type"`, `"doc":"","type"`, 1),
		strings.Replace(custom, `"monotable":false,`, "", 1),
		strings.Replace(custom, `"monotable"`, `"extra":true,"monotable"`, 1),
	} {
		checkInstance(t, check, path, []byte(bad), false)
	}
}

func TestSourceSchema(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	files, err := generate("dev", io.Discard)
	require.NoError(t, err)
	dir := tu.TempDir(t)
	require.NoError(t, files.write(dir))
	check := schematest.Sourcemeta(t, root)
	const prefix = `{"handle":"@pg","driver":"postgres","location":"postgres://localhost/sakila","options":`
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{`{"conn.open-timeout":"30s","conn.max-open":10,"extra":{"custom":true}}`, true},
		{`{"conn.open-timeout":30}`, false},
		{`{"conn.max-open":"10"}`, false},
		{`{}`, false},
		{`null`, false},
	} {
		checkInstance(t, check, filepath.Join(dir, "cmd/src/src.schema.json"), []byte(prefix+tc.value+"}"), tc.valid)
	}
	for _, path := range []string{"cmd/add/add.schema.json", "cmd/mv/mv--source.schema.json"} {
		checkInstance(t, check, filepath.Join(dir, path), []byte("null"), false)
	}
	rm := filepath.Join(dir, "cmd/rm/rm.schema.json")
	for _, bad := range []string{"null", "{}", "[null]", `[{"handle":"@missing_fields"}]`} {
		checkInstance(t, check, rm, []byte(bad), false)
	}
	for _, path := range []string{
		"cmd/group/group.schema.json", "cmd/ls/ls--group.schema.json", "cmd/mv/mv--group.schema.json",
	} {
		checkInstance(t, check, filepath.Join(dir, path),
			[]byte(`{"name":"/","active":true,"groups":[{"name":"bad"}]}`), false)
	}
}
