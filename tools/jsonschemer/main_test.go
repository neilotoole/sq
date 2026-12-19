package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/invopop/jsonschema"
	validator "github.com/pb33f/jsonschema/v6"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/schematest"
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
	path := filepath.Join(t.TempDir(), "integer.schema.json")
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

type customString string

func (customString) MarshalJSON() ([]byte, error) {
	return json.Marshal("")
}

func TestOmissionExceptions(t *testing.T) {
	type sample struct {
		Text   *string      `json:"text,omitempty"`
		Custom customString `json:"custom,omitempty"`
	}
	r := &jsonschema.Reflector{ExpandedStruct: true}
	s, err := definitions.reflectOutput(r, entryPoint{value: sample{}}, map[string]bool{})
	require.NoError(t, err)
	for _, name := range []string{"text", "custom"} {
		prop, ok := s.Properties.Get(name)
		require.True(t, ok)
		require.Nil(t, prop.MinLength)
	}
}

func TestGenerate(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	files, err := generate(root, "dev", io.Discard)
	require.NoError(t, err)
	other, err := generate(root, "dev", io.Discard)
	require.NoError(t, err)
	require.Equal(t, files, other)
	dir := t.TempDir()
	require.NoError(t, files.write(dir))
	got, err := readCollection(dir)
	require.NoError(t, err)
	require.Equal(t, files, got)
	check := schematest.Sourcemeta(t, root)
	checkInstance(t, check, filepath.Join("testdata", "schema-catalog.json"), files[catalogFile], true)
	var cat catalog
	require.NoError(t, json.Unmarshal(files[catalogFile], &cat))
	require.Len(t, cat.Schemas, len(entries()))
	for i, entry := range entries() {
		var schema struct {
			Title string `json:"title"`
		}
		require.NoError(t, json.Unmarshal(files["cmd/"+entry.path+".schema.json"], &schema))
		require.Equal(t, schema.Title, cat.Schemas[i].Name)
		require.True(t, strings.HasSuffix(schema.Title, " --json"))
	}
	path := filepath.Join(dir, "cmd", "driver", "ls.schema.json")
	data := files["cmd/driver/ls.schema.json"]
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
