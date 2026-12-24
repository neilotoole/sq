package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateExamples(t *testing.T) {
	const valid = `{
		"type": "array", "items": {"$ref": "#/$defs/Row"},
		"examples": [[{"id": 1}]],
		"$defs": {
			"Row": {
				"type": "object", "required": ["id"],
				"examples": [{"id": 2}],
				"properties": {
					"id": {"$ref": "#/$defs/ID", "examples": [3, 4]},
					"next": {"$ref": "#/$defs/Row"}
				}
			},
			"ID": {"type": "integer", "minimum": 1}
		}
	}`
	for _, tc := range []struct {
		name, schema, msg string
	}{
		{"valid recursive schema", valid, ""},
		{"property names", `{"examples":[{}],"propertyNames":{"enum":["a"],"examples":["b"]}}`, "/propertyNames/examples/0"},
		{"alternative", `{"examples":[1],"anyOf":[{"type":"integer","examples":[false]}]}`, "/anyOf/0/examples/0"},
		{
			"conditional",
			`{"examples":[1],"if":{"type":"integer"},"then":{"type":"integer","examples":[false]}}`, "/then/examples/0",
		},
		{"missing", `{"type":"string"}`, "missing root example"},
		{"empty", `{"examples":[]}`, "missing root example"},
		{"root", strings.Replace(valid, `[[{"id": 1}]]`, `[{}]`, 1), "/examples/0"},
		{"definition", strings.Replace(valid, `{"id": 2}`, `{}`, 1), "/Row/examples/0"},
		{"property", strings.Replace(valid, "[3, 4]", "[3, 0]", 1), "/Row/properties/id/examples/1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema, err := compileSchema(strings.NewReader(tc.schema))
			require.NoError(t, err)
			err = validateExamples(schema)
			if tc.msg == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.msg)
			}
		})
	}
}
