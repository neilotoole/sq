package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidator(t *testing.T) {
	for _, tc := range []struct {
		schema, input string
		valid         bool
	}{
		{`{"const":9007199254740993}`, "9007199254740993", true},
		{`{"const":9007199254740993}`, "9007199254740992", false},
		{"{}", "", false},
		{"{}", "[] []", false},
		{`{"$ref":"file:///tmp/schema.json"}`, "{}", false},
		{`{"$ref":"https://example.invalid/external.json"}`, "{}", false},
	} {
		err := validate(strings.NewReader(tc.schema), strings.NewReader(tc.input))
		if tc.valid {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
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
	schema, err := os.Open(filepath.Join("testdata", "schema-catalog.json"))
	require.NoError(t, err)
	defer schema.Close()
	require.NoError(t, validate(schema, bytes.NewReader(files[catalogFile])))
	data := files["cmd/driver/ls.schema.json"]
	require.Contains(t, string(data), "default_port is")
	const custom = `[{"type":"custom","description":"custom","user_defined":true,"is_sql":false,
"monotable":false,"is_embedded_sql":false,"default_port":-1}]`
	require.NoError(t, validate(bytes.NewReader(data), strings.NewReader(custom)))
	for _, bad := range []string{
		strings.Replace(custom, `"monotable":false,`, "", 1),
		strings.Replace(custom, `"monotable"`, `"extra":true,"monotable"`, 1),
	} {
		err = validate(bytes.NewReader(data), strings.NewReader(bad))
		require.ErrorContains(t, err, "/0")
	}
}
