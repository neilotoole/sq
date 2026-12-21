package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func changesFor(t *testing.T, before, after string) []fieldChange {
	t.Helper()
	a, err := outputShape([]byte(before))
	require.NoError(t, err)
	b, err := outputShape([]byte(after))
	require.NoError(t, err)
	return compareShapes("$", a, b)
}

func TestDiffInspect(t *testing.T) {
	// A small rev1 fixture keeps the regression test independent of release tags.
	const col = `{"type":"object","additionalProperties":false,"properties":{
		"kind":{"type":"string","enum":["null","text"%s]},"position":{"type":"integer","minimum":%d}%s}}`
	const table = `"properties":{"columns":{"type":"array","items":{"$ref":"#/$defs/Column"}}}`
	for _, tc := range []struct{ root, prefix string }{
		{table, "columns[]"},
		{`"properties":{"tables":{"type":"array","items":{` + table + `}}}`, "tables[].columns[]"},
	} {
		doc := `{` + tc.root + `,"$defs":{"Column":` + col + `}}`
		before := fmt.Sprintf(doc, "", 0, "")
		after := fmt.Sprintf(doc, `,"uuid"`, 1, `,"type_params":{"type":"object"}`)
		require.Equal(t, []fieldChange{
			{tc.prefix + ".kind", "Enum value added", "absent", `"uuid"`},
			{tc.prefix + ".position", "minimum", "0", "1"},
			{tc.prefix + ".type_params", "Field added", "not allowed", "optional object"},
		}, changesFor(t, before, after))
	}
}

func TestDiffReferences(t *testing.T) {
	const doc = `{"$ref":"#/$defs/Node","$defs":{
		"Node":{"properties":{
			"children":{"type":"array","items":{"$ref":"#/$defs/Node"}},
			"x":{"$ref":"#/$defs/Field"},"y":{"$ref":"#/$defs/Field"}}},
		"Field":{"type":"integer","minimum":0}}}`
	renamed := strings.NewReplacer("Node", "Tree", "Field", "Value").Replace(doc)
	require.Empty(t, changesFor(t, doc, renamed))
	inlined := strings.ReplaceAll(renamed, `{"$ref":"#/$defs/Value"}`, `{"minimum":0,"type":"integer"}`)
	require.Empty(t, changesFor(t, doc, inlined))
	require.Equal(t, []fieldChange{
		{"x", "minimum", "0", "1"},
		{"y", "minimum", "0", "1"},
	}, changesFor(t, doc, strings.ReplaceAll(renamed, `"minimum":0`, `"minimum":1`)))
	_, err := outputShape([]byte(`{"$ref":"#/$defs/Missing"}`))
	require.Error(t, err)
	_, err = outputShape([]byte(`{"$ref":"https://example.invalid/remote"}`))
	require.Error(t, err)
}

func TestDiffAnnotations(t *testing.T) {
	before := `{"$id":"https://sq.io/jsonschema/rev1/x","title":"Old","examples":[{"type":false}],
		"properties":{"description":{"type":"string","description":"A"},"type":{"type":"boolean"}},
		"required":["description","type"],"oneOf":[{"required":["x"]},{"required":["y"]}]}`
	after := `{"$id":"https://sq.io/jsonschema/dev/x","title":"New",
		"properties":{"type":{"type":"boolean"},"description":{"type":"string","description":"B"}},
		"required":["type","description"],"oneOf":[{"required":["y"]},{"required":["x"]}]}`
	require.Empty(t, changesFor(t, before, after))
	require.Equal(t, []fieldChange{{"description", "type", "string", "integer"}},
		changesFor(t, before, strings.Replace(after, `"string"`, `"integer"`, 1)))
	require.Empty(t, changesFor(t, `{"enum":[0,"null",null]}`, `{"enum":[null,0,"null"]}`))
}

func TestDiffConstraints(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		expect        fieldChange
	}{
		{`{"required":["name"]}`, `{}`, fieldChange{"name", "Presence", "required", "optional"}},
		{`{"type":["object","null"]}`, `{"type":"object"}`, fieldChange{"$", "type", "null or object", "object"}},
		{`{"type":"boolean","const":true}`, `{"type":"boolean"}`, fieldChange{"$", "const", "true", "unspecified"}},
		{`{"enum":["null",null]}`, `{"enum":["null"]}`, fieldChange{"$", "Enum value removed", "null", "absent"}},
		{`{"additionalProperties":false}`, `{}`, fieldChange{"$", "additionalProperties", "not allowed", "any value"}},
		{
			`{"additionalProperties":{"properties":{"description":{"type":"number"}}}}`,
			`{"additionalProperties":{"properties":{"description":{"type":"integer"}}}}`,
			fieldChange{"$[*].description", "type", "number", "integer"},
		},
		{
			`{}`, `{"properties":{"driver.mysql.tinyint1-as":{"type":"string"}}}`,
			fieldChange{`$["driver.mysql.tinyint1-as"]`, "Field declared", "optional, any value", "optional string"},
		},
		{
			`{"properties":{"z":{"type":"string"}},"additionalProperties":false,"required":["z"]}`,
			`{"additionalProperties":false}`,
			fieldChange{"z", "Field removed", "required string", "not allowed"},
		},
		{`{"minimum":0.25}`, `{"minimum":0.50}`, fieldChange{"$", "minimum", "0.25", "0.5"}},
	} {
		require.Equal(t, []fieldChange{tc.expect}, changesFor(t, tc.before, tc.after))
	}
	edits := changesFor(t, `{"oneOf":[{"required":["x"]}]}`, `{"oneOf":[{"required":["y"]}]}`)
	require.Len(t, edits, 1)
	require.Contains(t, edits[0].change, "oneOf")
	require.Contains(t, edits[0].after, `"y"`)
}

func TestDiffReport(t *testing.T) {
	report := diffReport{
		before: diffInput{label: "old", revision: "rev1"},
		after:  diffInput{label: "new", revision: "dev"},
		total:  2,
		groups: []diffGroup{{
			command: "inspect", mode: "table",
			changes: []fieldChange{
				{"columns[].position", "minimum", "0", "1"},
				{"row_count", "minimum", "0", "-1"},
				{"value", "oneOf", "absent", "a|b"},
			},
		}},
	}
	require.Equal(t, `JSON Schema comparison
old [rev1] to new [dev]
Structural changes in 1 of 2 schemas.

sq inspect (table)
  Field               Change   Before  After
  columns[].position  Minimum  0       1
  row_count           Minimum  0       -1
  value               oneOf    absent  a|b
`, report.text())
	require.Contains(t, report.markdown(), "| `value` | `oneOf` | `absent` | `a\\|b` |")
}

func TestDiffMarkdown(t *testing.T) {
	require.Equal(t, "``x`y\\|z``", mdCode("x`y|z"))
	require.Equal(t, "`x\\ny`", mdCode("x\ny"))
	require.Equal(t, "Minimum", changeLabel("minimum"))
	require.Equal(t, "oneOf", changeLabel("oneOf"))
}

func TestDiffLinks(t *testing.T) {
	const file = "cmd/inspect/inspect--source.schema.json"
	before := diffInput{
		label: "v0.57.0 (0123456789ab)", revision: "rev1", base: "https://sq.io/jsonschema/rev1/",
		files: collection{catalogFile: nil, file: []byte(`{"minimum":0}`), "error.schema.json": []byte(`{}`)},
	}
	after := diffInput{
		label: "working tree", revision: "dev", base: "./jsonschema/",
		files: collection{catalogFile: nil, file: []byte(`{"minimum":1}`), "cmd/ls/ls.schema.json": []byte(`{}`)},
	}
	report, err := compareCollections(before, after, "")
	require.NoError(t, err)
	md := report.markdown()
	require.Contains(t, md, "`v0.57.0 (0123456789ab)` ([rev1 catalog](https://sq.io/jsonschema/rev1/schemacatalog.json))"+
		" to `working tree` ([dev catalog](./jsonschema/schemacatalog.json))")
	require.Contains(t, md, "| Field | Change | [Before](https://sq.io/jsonschema/rev1/"+file+") | "+
		"[After](./jsonschema/"+file+") |")
	require.Contains(t, md, "| Field | Change | Before | [After](./jsonschema/cmd/ls/ls.schema.json) |")
	require.Contains(t, md, "| Field | Change | [Before](https://sq.io/jsonschema/rev1/error.schema.json) | After |")
	require.Equal(t, 6, strings.Count(md, "]("))
	require.NotContains(t, report.text(), "](")
	unchanged, err := compareCollections(before, before, "")
	require.NoError(t, err)
	require.Equal(t, 2, strings.Count(unchanged.markdown(), "[rev1 catalog]"))
}

func TestDiffLinkTargets(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modulePath+"\n"), 0o600))
	files, err := generate("rev1", io.Discard)
	require.NoError(t, err)
	require.NoError(t, files.write(filepath.Join(dir, "jsonschema")))
	t.Chdir(dir)
	git := func(args ...string) string {
		t.Helper()
		data, gitErr := commandOutput(t.Context(), dir, "git", args...)
		require.NoError(t, gitErr)
		return strings.TrimSpace(string(data))
	}
	git("init", "-q")
	git("add", "--", "jsonschema")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", "fixture")
	git("-c", "tag.gpgSign=false", "tag", first)
	git("branch", "v0.57.1")
	hash := git("rev-parse", "HEAD")
	pinned := "https://github.com/neilotoole/sq/blob/" + hash + "/jsonschema/"
	release, err := readDiffInput(t.Context(), "git:"+first)
	require.NoError(t, err)
	require.Equal(t, "https://sq.io/jsonschema/rev1/", release.base)
	require.Equal(t, release.base, gitDiffBase(t.Context(), dir, "refs/tags/"+first, hash, "rev1"))
	require.Equal(t, pinned, gitDiffBase(t.Context(), dir, "v0.57.1", hash, "rev1"))
	require.Equal(t, pinned, gitDiffBase(t.Context(), dir, first, hash, "dev"))
	require.Equal(t, pinned, gitDiffBase(t.Context(), dir, "HEAD", hash, "rev1"))

	// Even a checkout of a released revision can contain local edits.
	for _, arg := range []string{"", "./jsonschema"} {
		in, readErr := readDiffInput(t.Context(), arg)
		require.NoError(t, readErr)
		require.Equal(t, "./jsonschema/", in.base)
	}
	t.Chdir(filepath.Join(dir, "jsonschema"))
	in, err := readDiffInput(t.Context(), "")
	require.NoError(t, err)
	require.Equal(t, "../jsonschema/", in.base)
}

func TestDiffCollections(t *testing.T) {
	before := diffInput{label: "old", files: collection{"error.schema.json": []byte(`{"type":"object"}`)}}
	after := diffInput{label: "new", files: collection{"cmd/driver/driver-ls.schema.json": []byte(`{"type":"array"}`)}}
	report, err := compareCollections(before, after, "")
	require.NoError(t, err)
	require.Contains(t, report.text(), "Schema removed")
	require.Contains(t, report.text(), "Schema added")
	require.Contains(t, report.text(), "sq jsonschema error")
	require.Contains(t, report.text(), "sq driver ls")
	_, err = compareCollections(before, after, "missing")
	require.ErrorContains(t, err, "no schemas match")
}

func TestDiffCommand(t *testing.T) {
	dir := tu.TempDir(t)
	oldDir, newDir := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	old, err := generate("rev1", io.Discard)
	require.NoError(t, err)
	require.NoError(t, old.write(oldDir))
	current, err := generate("dev", io.Discard)
	require.NoError(t, err)
	require.NoError(t, current.write(newDir))
	run := func(args ...string) (string, error) {
		var stdout bytes.Buffer
		cmd := command()
		cmd.SetOut(&stdout)
		cmd.SetArgs(append([]string{"diff", oldDir, newDir}, args...))
		runErr := cmd.ExecuteContext(t.Context())
		return stdout.String(), runErr
	}
	text, err := run()
	require.NoError(t, err)
	require.Contains(t, text, "No structural changes")
	require.NotContains(t, text, "##")
	require.Contains(t, text, "rev1")
	require.Contains(t, text, "dev")
	for _, mode := range []string{"source", "table"} {
		name := "cmd/inspect/inspect--" + mode + ".schema.json"
		data := current[name]
		current[name] = bytes.Replace(data, []byte(`"uuid"`), []byte(`"uuid","future"`), 1)
		require.NotEqual(t, data, current[name])
	}
	require.NoError(t, current.write(newDir))
	text, err = run("--command", "inspect")
	require.NoError(t, err)
	require.Contains(t, text, "2 of 6")
	require.Contains(t, text, "tables[].columns[].kind")
	require.Contains(t, text, "Enum value added")
	require.NotContains(t, text, "$defs")
	require.Contains(t, text, "sq inspect (source)")
	require.NotContains(t, text, "`")
	require.NotContains(t, text, "|")
	require.NotContains(t, text, "\t")
	md, err := run("--command", "inspect", "--markdown")
	require.NoError(t, err)
	require.Contains(t, md, "## JSON Schema comparison for `sq inspect`")
	require.Contains(t, md, "### `sq inspect` (`source`)")
	require.Contains(t, md, "| `tables[].columns[].kind` | Enum value added | `absent` | `\"future\"` |")
	require.Contains(t, md, "2 of 6")
	require.Equal(t, 2, strings.Count(md, "| Field | Change | Before | After |"))
	require.NotContains(t, md, "](")
	again, err := run("--command", "inspect")
	require.NoError(t, err)
	require.Equal(t, text, again)
	text, err = run("--command", "driver ls")
	require.NoError(t, err)
	require.Contains(t, text, "No structural changes")
	delete(current, "error.schema.json")
	require.NoError(t, current.write(newDir))
	text, err = run()
	require.Error(t, err)
	require.Empty(t, text)
}
