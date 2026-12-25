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

func TestDiffReferenceConstraints(t *testing.T) {
	// Both output paths share the same closed object. Only one gets the bound.
	const doc = `{"$defs":{"TimeZone":{"type":"object","additionalProperties":false,
		"properties":{"clause":{"type":"string"},"name":{"type":"string"}},
		"oneOf":[{"required":["clause"]},{"required":["name"]}]}},
		"properties":{"a":{"$ref":"#/$defs/TimeZone"},"b":{"$ref":"#/$defs/TimeZone"}}}`
	bounded := strings.Replace(doc, `"a":{`, `"a":{"minProperties":1,`, 1)
	require.Equal(t, []fieldChange{{"a", "minProperties", "unspecified", "1"}}, changesFor(t, doc, bounded))
	require.Empty(t, changesFor(t,
		`{"$ref":"#/$defs/I","minimum":1,"$defs":{"I":{"type":"integer"}}}`,
		`{"type":"integer","minimum":1}`))
	require.Empty(t, changesFor(t,
		`{"$ref":"#/$defs/I","type":"integer","$defs":{"I":{"type":"integer"}}}`,
		`{"type":"integer"}`))

	for _, input := range []string{
		`{"$ref":"#/$defs/I","minimum":1,"$defs":{"I":{"minimum":2}}}`,
		`{"$ref":"#/$defs/I","properties":{"x":{}},"$defs":{"I":{"additionalProperties":false}}}`,
		`{"$ref":"#/$defs/I","additionalProperties":false,"$defs":{"I":{"properties":{"x":{}}}}}`,
	} {
		_, err := outputShape([]byte(input))
		require.ErrorContains(t, err, "unsupported $ref comparison at $", input)
	}
}

func TestDiffReferenceRequired(t *testing.T) {
	const doc = `{"$ref":"#/$defs/A","required":["z","a"],
		"$defs":{"A":{"required":["b","a"]}}}`
	require.Empty(t, changesFor(t, doc, `{"required":["a","b","z"]}`))
	require.Equal(t, []fieldChange{{"z", "Presence", "optional", "required"}},
		changesFor(t, `{"required":["a","b"]}`, doc))
}

func TestDiffRecursiveReferenceScope(t *testing.T) {
	// A bound on Group applies at every level. A bound on the outer reference
	// only applies at the root. Flattening both would hide that difference.
	const group = `{"$ref":"#/$defs/Group","$defs":{"Group":{"properties":{
		"groups":{"items":{"$ref":"#/$defs/Group"}}}}}}`
	every := strings.Replace(group, `"Group":{`, `"Group":{"minProperties":3,`, 1)
	root := strings.Replace(group, `"$defs":`, `"minProperties":3,"$defs":`, 1)
	require.Equal(t, []fieldChange{{"$", "minProperties", "unspecified", "3"}}, changesFor(t, group, every))
	const file = "cmd/group/group.schema.json"
	a := diffInput{files: collection{file: []byte(every)}, label: "every group"}
	b := diffInput{files: collection{file: []byte(root)}, label: "root only"}
	_, err := compareEntry(a, b, file)
	require.ErrorContains(t, err, "root only: unsupported $ref comparison at $: recursive target")
	_, err = compareEntry(b, a, file)
	require.ErrorContains(t, err, "root only: unsupported $ref comparison at $: recursive target")

	for _, input := range []string{
		`{"minProperties":1,"$ref":"#/$defs/A","$defs":{
			"A":{"$ref":"#/$defs/B"},"B":{"properties":{"child":{"$ref":"#/$defs/B"}}}}}`,
		`{"minProperties":1,"$ref":"#/$defs/A","$defs":{
			"A":{"properties":{"child":{"$ref":"#/$defs/B"}}},"B":{"properties":{"parent":{"$ref":"#/$defs/A"}}}}}`,
	} {
		_, err = outputShape([]byte(input))
		require.ErrorContains(t, err, "recursive target", input)
	}
	require.Empty(t, changesFor(t, group, strings.Replace(group, `"$defs":`, `"description":"Root","$defs":`, 1)))
	child := strings.Replace(group, `"items":{`, `"items":{"minProperties":3,`, 1)
	require.Equal(t, []fieldChange{{"groups[]", "minProperties", "unspecified", "3"}}, changesFor(t, group, child))
	const wrapper = `{"minProperties":1,"$ref":"#/$defs/W","$defs":{
		"W":{"properties":{"child":{"$ref":"#/$defs/G"}}},"G":{"properties":{"next":{"$ref":"#/$defs/G"}}}}}`
	_, err = outputShape([]byte(wrapper))
	require.NoError(t, err)
	// Here the child repeats the entire root, including its bound.
	const repeatRoot = `{"minProperties":1,"$ref":"#/$defs/A","$defs":{"A":{"properties":{"child":{"$ref":"#"}}}}}`
	require.Empty(t, changesFor(t, repeatRoot, `{"minProperties":1,"properties":{"child":{"$ref":"#"}}}`))
}

func TestDiffRecursiveBranch(t *testing.T) {
	// Only the reference to the entire schema repeats minProperties on child.
	const input = `{"child":{}}`
	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
		root := `{"minProperties":1,"` + key + `":[{"properties":{"child":{"$ref":"#"}}}]}`
		branch := strings.Replace(root, `"#"`, `"#/`+key+`/0"`, 1)
		require.ErrorContains(t, validate(strings.NewReader(root), strings.NewReader(input)), "minProperties")
		require.NoError(t, validate(strings.NewReader(branch), strings.NewReader(input)))
		_, err := outputShape([]byte(root))
		require.NoError(t, err)
		_, err = outputShape([]byte(branch))
		require.ErrorContains(t, err, "recursive target inside "+key)
	}

	const defs = `"$defs":{"B":{"properties":{"child":{"$ref":"#/$defs/B"}}}}`
	_, err := outputShape([]byte(`{"minProperties":1,"allOf":[{"$ref":"#/$defs/B"}],` + defs + `}`))
	require.ErrorContains(t, err, "recursive target inside allOf")
	// A nested property has its own output path, distinct from the branch.
	_, err = outputShape([]byte(`{"allOf":[{"properties":{"tree":{"$ref":"#/$defs/B"}}}],` + defs + `}`))
	require.NoError(t, err)
}

func TestDiffUnsupported(t *testing.T) {
	for _, input := range []string{
		`{"dependencies":{"x":["y"]}}`,
		`{"$recursiveRef":"#/$defs/X","$defs":{"X":{"type":"string"}}}`,
		`{"not":{"type":"null"}}`,
		`{"patternProperties":{"^x":{"type":"string"}}}`,
		`{"prefixItems":[{"type":"integer"}]}`,
		`{"contains":{"type":"string"}}`,
		`{"dependentRequired":{"x":["y"]}}`,
		`{"dependentSchemas":{"x":{"required":["y"]}}}`,
		`{"unevaluatedProperties":false}`,
		`{"unevaluatedItems":false}`,
		`{"$schema":"https://json-schema.org/draft/2019-09/schema","type":"object"}`,
	} {
		_, err := outputShape([]byte(input))
		require.ErrorContains(t, err, "unsupported comparison at $", input)
	}
}

func TestDiffConditionalSource(t *testing.T) {
	const source = `{"type":"object","properties":{"sources":{"items":{"$ref":"#/$defs/Source"}}},
		"$defs":{
			"Source":{"type":"object","required":["driver"],"properties":{"driver":{"type":"string"}},
				"if":{"$ref":"#/$defs/CSV"},"then":{"properties":{"options":{"$ref":"#/$defs/CSVOptions"}}},
				"else":{"if":{"properties":{"driver":{"enum":["mysql"]}},"required":["driver"]},
					"then":{"properties":{"options":{"$ref":"#/$defs/MySQLOptions"}}},
					"else":{"properties":{"options":{"$ref":"#/$defs/Fallback"}}}}},
			"CSV":{"required":["driver"],"properties":{"driver":{"enum":["csv","tsv"]}}},
			"CSVOptions":{"type":"object","properties":{"driver.csv.delim":{"type":"string","minLength":1}}},
			"MySQLOptions":{"type":"object","properties":{"driver.mysql.tinyint1-as":{"enum":["bool","int"]}}},
			"Fallback":{"type":"object","additionalProperties":true}}}`
	const predicate = `{"properties":{"driver":{"enum":["tsv","csv"],"description":"format"}},"required":["driver"]}`
	inline := strings.NewReplacer(
		`{"$ref":"#/$defs/CSV"}`, predicate,
		`CSVOptions`, `DelimitedOptions`,
		`{"$ref":"#/$defs/Fallback"}`, `{"type":"object"}`,
	).Replace(source)
	require.Empty(t, changesFor(t, source, inline))
	modified := strings.NewReplacer(
		`["csv","tsv"]`, `["csv","psv"]`,
		`"minLength":1`, `"minLength":2`,
		`["bool","int"]`, `["bool","int","text"]`,
		`"additionalProperties":true`, `"additionalProperties":false`,
	).Replace(source)
	require.Equal(t, []fieldChange{
		{`sources[][if].driver`, "Enum value added", "absent", `"psv"`},
		{`sources[][if].driver`, "Enum value removed", `"tsv"`, "absent"},
		{`sources[][then].options["driver.csv.delim"]`, "minLength", "1", "2"},
		{`sources[][else][then].options["driver.mysql.tinyint1-as"]`, "Enum value added", "absent", `"text"`},
		{`sources[][else][else].options`, "additionalProperties", "any value", "not allowed"},
	}, changesFor(t, source, modified))
}

func TestDiffConditionalPermutations(t *testing.T) {
	const condition = `"if":{"properties":{"driver":{"enum":["csv","tsv"]}},"required":["driver","options"]}`
	const then = `"then":{"minProperties":1}`
	const otherwise = `"else":{"maxProperties":2}`
	const both = `{` + condition + `,` + then + `,` + otherwise + `}`
	require.Empty(t, changesFor(t, both, `{`+otherwise+`,`+then+`,`+
		`"if":{"required":["options","driver"],"properties":{"driver":{"enum":["tsv","csv"]}}}}`))
	require.Equal(t, []fieldChange{{"$[if].driver", "Presence", "required", "optional"}},
		changesFor(t, both, strings.Replace(both, `["driver","options"]`, `["options"]`, 1)))
	require.Equal(t, []fieldChange{{"$[else]", "maxProperties", "unspecified", "2"}},
		changesFor(t, `{`+condition+`,`+then+`}`, both))
	require.Equal(t, []fieldChange{{"$[then]", "minProperties", "1", "unspecified"}},
		changesFor(t, both, `{`+condition+`,`+otherwise+`}`))
	require.Equal(t, []fieldChange{{"$", "Conditional", "absent", "if/then/else"}}, changesFor(t, `{}`, both))
	require.Equal(t, []fieldChange{{"$", "Conditional", "if/then/else", "absent"}}, changesFor(t, both, `{}`))
	for _, inactive := range []string{
		`{` + condition + `}`,
		`{` + then + `,` + otherwise + `}`,
		`{` + condition + `,"then":true,"else":{"description":"any"}}`,
		`{"if":false,` + then + `}`,
		`{"if":true,` + otherwise + `}`,
	} {
		require.Empty(t, changesFor(t, `{}`, inactive))
	}
	require.Equal(t, []fieldChange{{"$[then]", "schema", "unspecified", "false"}},
		changesFor(t, `{`+condition+`,`+otherwise+`}`, `{`+condition+`,"then":false,`+otherwise+`}`))
	// An if without branches in a reference cannot activate an else sibling.
	require.Empty(t, changesFor(t, `{}`,
		`{"$ref":"#/$defs/Predicate","else":false,"$defs":{"Predicate":{`+condition+`}}}`))
}

func TestDiffConditionalBranchOrder(t *testing.T) {
	// Both predicates match csv. Reordering the chain changes which bound applies.
	const first = `"if":{"properties":{"driver":{"enum":["csv"]}}},"then":{"minProperties":2}`
	const second = `"if":{"properties":{"driver":{"enum":["csv","tsv"]}}},"then":{"minProperties":1}`
	before := `{` + first + `,"else":{` + second + `}}`
	after := `{` + second + `,"else":{` + first + `}}`
	const input = `{"driver":"csv"}`
	require.ErrorContains(t, validate(strings.NewReader(before), strings.NewReader(input)), "minProperties")
	require.NoError(t, validate(strings.NewReader(after), strings.NewReader(input)))
	require.Equal(t, []fieldChange{
		{"$[if].driver", "Enum value added", "absent", `"tsv"`},
		{"$[then]", "minProperties", "2", "1"},
		{"$[else][if].driver", "Enum value removed", `"tsv"`, "absent"},
		{"$[else][then]", "minProperties", "1", "2"},
	}, changesFor(t, before, after))
}

func TestDiffConditionalUnsupported(t *testing.T) {
	for _, tc := range []struct{ input, message string }{
		{`{"if":{"not":{"type":"null"}},"then":false}`, `unsupported comparison at $[if]`},
		{`{"if":{"type":"object"},"else":{"properties":{"x":{"$ref":"#/$defs/U"}}},
			"$defs":{"U":{"contains":true}}}`, `unsupported comparison at $[else].x`},
		{`{"if":true,"then":{"properties":{"child":{"$ref":"#/then"}}}}`, `recursive target inside then`},
		{`{"if":{"type":"object"},"then":false,"$ref":"#/$defs/Other",
			"$defs":{"Other":{"if":{"type":"string"},"else":false}}}`, `conflicting conditional constraints`},
	} {
		_, err := outputShape([]byte(tc.input))
		require.ErrorContains(t, err, tc.message)
	}
	for _, input := range []string{
		`{"if":{"type":"object"},"then":{"$ref":"#/$defs/Missing"}}`,
		`{"if":{"$ref":"https://example.invalid/remote"},"else":false}`,
		`{"if":{"type":"object"},"then":123}`,
	} {
		_, err := outputShape([]byte(input))
		require.Error(t, err, input)
	}
}

func TestDiffPropertyNames(t *testing.T) {
	const unrestricted = `{"type":"object"}`
	const constrained = `{"type":"object","propertyNames":{"minLength":1,"pattern":"^[a-z]+$"}}`
	require.Equal(t, []fieldChange{
		{"$[propertyNames]", "minLength", "unspecified", "1"},
		{"$[propertyNames]", "pattern", "unspecified", `"^[a-z]+$"`},
	}, changesFor(t, unrestricted, constrained))
	require.Equal(t, []fieldChange{
		{"$[propertyNames]", "minLength", "1", "unspecified"},
		{"$[propertyNames]", "pattern", `"^[a-z]+$"`, "unspecified"},
	}, changesFor(t, constrained, unrestricted))
	for _, rule := range []string{`true`, `{}`, `{"title":"Any key"}`, `{"$ref":"#/$defs/Any"}`} {
		input := `{"type":"object","propertyNames":` + rule + `,"$defs":{"Any":true}}`
		require.Empty(t, changesFor(t, unrestricted, input))
	}
	const noNames = `{"type":"object","propertyNames":false}`
	require.Equal(t, []fieldChange{{"$", "propertyNames", "any value", "not allowed"}},
		changesFor(t, unrestricted, noNames))
	require.Equal(t, []fieldChange{{"$", "propertyNames", "not allowed", "any value"}},
		changesFor(t, noNames, unrestricted))
}

func TestDiffPropertyNamesReferences(t *testing.T) {
	const doc = `{"$defs":{
		"Styles":{"propertyNames":{"$ref":"#/$defs/Keys","maxLength":20},
			"additionalProperties":{"type":"string","minLength":1}},
		"Keys":{"enum":["header","legacy"]}},
		"properties":{"styles":{"$ref":"#/$defs/Styles"},
			"dark":{"properties":{"styles":{"$ref":"#/$defs/Styles"}}}}}`
	inline := strings.Replace(doc, `"$ref":"#/$defs/Keys"`, `"enum":["legacy","header"],"title":"Keys"`, 1)
	require.Empty(t, changesFor(t, doc, inline))
	after := strings.NewReplacer(`"legacy"`, `"new"`, `"minLength":1`, `"minLength":2`).Replace(doc)
	require.Equal(t, []fieldChange{
		{"dark.styles[*]", "minLength", "1", "2"},
		{"dark.styles[propertyNames]", "Enum value removed", `"legacy"`, "absent"},
		{"dark.styles[propertyNames]", "Enum value added", "absent", `"new"`},
		{"styles[*]", "minLength", "1", "2"},
		{"styles[propertyNames]", "Enum value removed", `"legacy"`, "absent"},
		{"styles[propertyNames]", "Enum value added", "absent", `"new"`},
	}, changesFor(t, doc, after))
}

func TestDiffPropertyNamesUnsupported(t *testing.T) {
	const input = `{"properties":{"a.b":{"items":{"propertyNames":{"$ref":"#/$defs/Keys"}}}},
		"$defs":{"Keys":{"anyOf":[{"minLength":1},{"not":{"const":"reserved"}}]}}}`
	_, err := outputShape([]byte(input))
	require.ErrorContains(t, err, `unsupported comparison at $["a.b"][][propertyNames]`)
	require.ErrorContains(t, err, `#/$defs/Keys/anyOf/1`)
}

func TestDiffThemeSchema(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	const file = "theme.schema.json"
	data, err := os.ReadFile(filepath.Join(root, "jsonschema", file))
	require.NoError(t, err)
	before := diffInput{files: collection{file: data}}
	after := diffInput{files: collection{file: bytes.ReplaceAll(data, []byte(`"header"`), []byte(`"test.new-style"`))}}
	report, err := compareCollections(before, after, "jsonschema theme")
	require.NoError(t, err)
	require.Len(t, report.groups, 1)
	require.Equal(t, []fieldChange{
		{"dark.styles[propertyNames]", "Enum value removed", `"header"`, "absent"},
		{"dark.styles[propertyNames]", "Enum value added", "absent", `"test.new-style"`},
		{"light.styles[propertyNames]", "Enum value removed", `"header"`, "absent"},
		{"light.styles[propertyNames]", "Enum value added", "absent", `"test.new-style"`},
		{"styles[propertyNames]", "Enum value removed", `"header"`, "absent"},
		{"styles[propertyNames]", "Enum value added", "absent", `"test.new-style"`},
	}, report.groups[0].changes)
}

func TestDiffDictionaryDeclarations(t *testing.T) {
	const dict = `{"additionalProperties":{"type":"integer","minimum":0}}`
	const declared = `{"additionalProperties":{"type":"integer","minimum":0},
		"properties":{"x.y":{"type":"integer","minimum":2}}}`
	const key = `$["x.y"]`
	const inherited = "optional integer (dictionary value)"
	require.Equal(t, []fieldChange{
		{key, "Field declared", inherited, "optional integer"},
		{key, "minimum", "0", "2"},
	}, changesFor(t, dict, declared))
	require.Equal(t, []fieldChange{
		{key, "Field declaration removed", "optional integer", inherited},
		{key, "minimum", "2", "0"},
	}, changesFor(t, declared, dict))
	require.Equal(t, []fieldChange{
		{"x", "Field declared", inherited, "required string"},
		{"x", "minimum", "0", "unspecified"},
		{"x", "pattern", "unspecified", `"^A"`},
	}, changesFor(t, dict, `{"additionalProperties":{"type":"integer","minimum":0},
		"properties":{"x":{"type":"string","pattern":"^A"}},"required":["x"]}`))
	const object = `{"type":"object","properties":{"id":{"type":"string"}}}`
	const changed = `{"type":"object","properties":{"id":{"type":"integer"}}}`
	require.Equal(t, []fieldChange{
		{"x", "Field declared", "optional object (dictionary value)", "optional object"},
		{"x.id", "type", "string", "integer"},
	}, changesFor(t, `{"additionalProperties":`+object+`}`,
		`{"additionalProperties":`+object+`,"properties":{"x":`+changed+`}}`))
}

func TestDiffUnrestrictedDictionary(t *testing.T) {
	const dict = `{"additionalProperties":true}`
	const declared = `{"properties":{"driver.x":{"type":"string","enum":["int","bool"],"minLength":3}}}`
	const key = `$["driver.x"]`
	require.Equal(t, []fieldChange{
		{key, "Field declared", "optional, any value", "optional string"},
		{key, "enum", "unspecified", `["bool","int"]`},
		{key, "minLength", "unspecified", "3"},
	}, changesFor(t, dict, declared))
	require.Equal(t, []fieldChange{
		{key, "Field declaration removed", "optional string", "optional, any value"},
		{key, "enum", `["bool","int"]`, "unspecified"},
		{key, "minLength", "3", "unspecified"},
	}, changesFor(t, declared, dict))

	// Keep the declaration on one row when it already describes the change.
	const fields = `{"properties":{
		"a":{"type":"array","items":{"type":"string"}},
		"b":{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"],
            "propertyNames":{"enum":["id"]},"additionalProperties":false},
		"c":{"enum":["v"]}}}`
	require.Equal(t, []fieldChange{
		{"a", "Field declared", "optional, any value", "optional array"},
		{"b", "Field declared", "optional, any value", "optional object"},
		{"c", "Field declared", "optional, any value", `optional {"enum":["v"]}`},
	}, changesFor(t, dict, fields))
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
		{`{"items":false}`, `{"items":{"type":"integer"}}`, fieldChange{"$", "items", "not allowed", "integer"}},
		{
			`{"additionalProperties":{"type":"integer"}}`, `{"additionalProperties":false}`,
			fieldChange{"$", "additionalProperties", "integer", "not allowed"},
		},
		{`{}`, `{"enum":["a","b"]}`, fieldChange{"$", "enum", "unspecified", `["a","b"]`}},
		{`{"enum":["a","b"]}`, `{}`, fieldChange{"$", "enum", `["a","b"]`, "unspecified"}},
		{
			`{"properties":{"x":{"type":"string"}}}`, `{}`,
			fieldChange{"x", "Field declaration removed", "optional string", "optional, any value"},
		},
		{
			`{"properties":{"foo":{"properties":{"next":{"$ref":"#"}}}}}`,
			`{"properties":{"foo":{"properties":{"next":{"$ref":"#/properties/foo"}}}}}`,
			fieldChange{"foo.next", "recursive", `"$"`, `"foo"`},
		},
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
	// Even a version tag with a numbered revision can be unpublished.
	for _, ref := range []string{first, "refs/tags/" + first, "v0.57.1", "HEAD"} {
		in, readErr := readDiffInput(t.Context(), "git:"+ref)
		require.NoError(t, readErr)
		require.Equal(t, pinned, in.base)
		require.Contains(t, in.markdownLabel(), pinned+catalogFile)
	}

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
	t.Chdir(dir)

	generated, err := generatedDiffInput(t.Context(), io.Discard)
	require.NoError(t, err)
	require.Equal(t, pinned, generated.base)
	require.True(t, generated.files.equal(files))

	// Simulate an old field constraint committed in a PR. The in-memory
	// comparison must show the actual generated value without fixing the file.
	const name = "cmd/inspect/inspect--table.schema.json"
	stale := bytes.Replace(files[name], []byte(`"uuid"`), []byte(`"legacy"`), 1)
	require.NotEqual(t, files[name], stale)
	path := filepath.Join(dir, "jsonschema", name)
	require.NoError(t, os.WriteFile(path, stale, 0o600))
	git("add", "--", "jsonschema")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", "stale")
	var stdout bytes.Buffer
	cmd := command()
	cmd.SetOut(&stdout)
	head := git("rev-parse", "HEAD")
	cmd.SetArgs([]string{"diff", "git:" + head, "--generated", "--markdown"})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	md := stdout.String()
	require.Contains(t, md, "`commit "+head[:12]+"`")
	require.Contains(t, md, "generated at "+head[:12])
	require.Contains(t, md, "`\"legacy\"`")
	require.Contains(t, md, "`\"uuid\"`")
	require.Contains(t, md, "[Before](")
	require.NotContains(t, md, "[After](")
	require.NotContains(t, md, "[dev catalog]")
	require.Empty(t, git("status", "--porcelain", "--", "jsonschema"))
	cmd = command()
	cmd.SetArgs([]string{"check"})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "stale schema collection")

	cmd = command()
	cmd.SetArgs([]string{"diff", "HEAD", "HEAD", "--generated"})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "cannot use --generated with AFTER")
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
