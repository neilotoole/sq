package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"testing"

	"github.com/invopop/jsonschema"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestDefinitionRegistry(t *testing.T) {
	require.NoError(t, definitions.validate())
	for _, tc := range []struct {
		def definition
		msg string
	}{
		{definition{"", "A catalog."}, "invalid definition name"},
		{definition{"catalog_listing", "A catalog."}, "invalid definition name"},
		{definition{"Catalog", "  "}, "missing description"},
		{definition{"Schema", "A catalog."}, "duplicate definition name"},
	} {
		reg := maps.Clone(definitions)
		reg[reflect.TypeFor[catalogListing]()] = tc.def
		require.ErrorContains(t, reg.validate(), tc.msg)
	}
}

func TestDefinitionUsage(t *testing.T) {
	r := &jsonschema.Reflector{ExpandedStruct: true}
	reg := maps.Clone(definitions)
	delete(reg, reflect.TypeFor[metadata.Table]())
	used := map[string]bool{}

	// Table is expanded at the root and omitted entirely in overview mode.
	for _, entry := range []entryPoint{
		{path: "inspect--table", value: metadata.Table{}},
		{path: "inspect--overview", value: metadata.Source{}},
	} {
		_, err := reg.reflectOutput(r, entry, used)
		require.NoError(t, err)
	}
	var warnings bytes.Buffer
	reg.warnUnused(used, &warnings)
	require.Equal(t, "unused JSON Schema definition: Catalog\n"+
		"unused JSON Schema definition: Driver\n"+
		"unused JSON Schema definition: Schema\n", warnings.String())

	// The same type needs registration as a nested source definition.
	_, err := reg.reflectOutput(r, entryPoint{path: "inspect--source", value: metadata.Source{}}, used)
	require.ErrorContains(t, err, "unregistered JSON Schema definition for metadata.Table")
	require.ErrorContains(t, err, "tools/jsonschemer/definitions.go")
}

func TestDefinitionNameCollision(t *testing.T) {
	// An unregistered type must not silently reuse the public Catalog definition.
	type Catalog struct{ Other string }
	type root struct {
		Known   catalogListing
		Unknown Catalog
	}
	r := &jsonschema.Reflector{ExpandedStruct: true}
	_, err := definitions.reflectOutput(r, entryPoint{value: root{}}, map[string]bool{})
	require.ErrorContains(t, err, "unregistered JSON Schema definition for main.Catalog")
}

func TestPublicDefinitions(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	var warnings bytes.Buffer
	files, err := generate(root, "rev1", &warnings)
	require.NoError(t, err)
	require.NotContains(t, warnings.String(), "unused JSON Schema definition")
	table := []string{"CheckConstraint", "Column", "ForeignKey", "ForeignKeyGroup", "Index", "Trigger", "UniqueConstraint"}
	for path, want := range map[string][]string{
		"driver/ls":         {"Driver"},
		"inspect--catalogs": {"Catalog"},
		"inspect--schemata": {"Schema"},
		"inspect--table":    table,
		"inspect--source":   append(table, "Table"),
		"inspect--dbprops":  nil,
		"inspect--overview": nil,
	} {
		var doc struct {
			Defs map[string]struct{ Description string } `json:"$defs"`
		}
		require.NoError(t, json.Unmarshal(files["cmd/"+path+".schema.json"], &doc))
		require.Len(t, doc.Defs, len(want), path)
		for _, name := range want {
			require.Contains(t, doc.Defs, name, path)
			require.NotEmpty(t, doc.Defs[name].Description, "%s: %s", path, name)
		}
	}
}
