package cli_test

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"

	"github.com/ecnepsnai/osquery"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz"
)

func TestOSQuery(t *testing.T) {
	info, err := osquery.Get()
	require.NoError(t, err)

	t.Logf("%+v", info)
}

func TestCmdVersion(t *testing.T) {
	bi := buildinfo.Get()
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil)

	// --text
	err := tr.Exec("version", "--text")
	require.NoError(t, err)
	text := tr.Out.String()
	require.Contains(t, text, bi.Version)
	require.NotContains(t, text, "JSON Schema")

	tr = testrun.New(ctx, t, nil)
	err = tr.Exec("version", "--text", "--verbose")
	require.NoError(t, err)
	text = tr.Out.String()

	checkStringsFn := func(text string) {
		require.Contains(t, text, bi.Version)
		require.Contains(t, text, runtime.GOOS)
		require.Contains(t, text, runtime.GOARCH)
		require.Contains(t, text, bi.JSONSchema.Catalog)
	}
	checkStringsFn(text)
	require.Regexp(t, `(?s)Version:.*Latest version:.*JSON Schema revision:.*JSON Schema catalog:.*Host:`, text)

	// --json
	tr = testrun.New(ctx, t, nil)
	err = tr.Exec("version", "--json")
	require.NoError(t, err)
	text = tr.Out.String()
	checkStringsFn(text)
	require.Regexp(t, `(?s)"version".*"latest_version".*"jsonschema".*"host"`, text)

	m := map[string]any{}
	err = json.Unmarshal(tr.Out.Bytes(), &m)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"revision": bi.JSONSchema.Revision,
		"catalog":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/schemacatalog.json",
		"global": map[string]any{
			"error": "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/error.schema.json",
			"theme": "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/theme.schema.json",
		},
	}, m["jsonschema"])
	require.Equal(t, runtime.GOOS, m["host"].(map[string]any)["platform"])

	// In test builds, Timestamp is zero (ldflags not set), so
	// the "timestamp" field should be omitted from JSON output.
	if bi.Timestamp.IsZero() {
		require.NotContains(t, text, "timestamp")
	}

	// --yaml
	tr = testrun.New(ctx, t, nil)
	err = tr.Exec("version", "--yaml")
	require.NoError(t, err)
	text = tr.Out.String()
	checkStringsFn(text)
	require.Regexp(t, `(?ms)^version:.*^latest_version:.*^jsonschema:.*^host:`, text)

	m = map[string]any{}
	err = ioz.UnmarshallYAML(tr.Out.Bytes(), &m)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"revision": bi.JSONSchema.Revision,
		"catalog":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/schemacatalog.json",
		"global": map[string]any{
			"error": "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/error.schema.json",
			"theme": "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/theme.schema.json",
		},
	}, m["jsonschema"])
	require.Equal(t, runtime.GOOS, m["host"].(map[string]any)["platform"])

	// In test builds, Timestamp is zero (ldflags not set), so
	// the "timestamp" field should be omitted from YAML output.
	if bi.Timestamp.IsZero() {
		require.NotContains(t, text, "timestamp")
	}
}
