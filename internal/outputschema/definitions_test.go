package outputschema

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestDefinitionRegistry(t *testing.T) {
	type other struct{ Value string }
	catalog := modelOf[catalogListing]("Catalog", "A catalog.")
	for _, tc := range []struct {
		other model
		msg   string
	}{
		{modelOf[other]("", "A schema."), "invalid definition name"},
		{modelOf[other]("catalog_listing", "A catalog."), "invalid definition name"},
		{modelOf[other]("Schema", "  "), "missing description"},
		{modelOf[other]("Catalog", "A schema."), "duplicate definition name"},
		{modelOf[catalogListing]("Other", "A different type."), "conflicting models"},
	} {
		c := Contract{root: rootOf[[]catalogListing](catalog, tc.other)}
		_, err := c.Schema("dev", io.Discard)
		require.ErrorContains(t, err, tc.msg)
	}

	// Two paths can reach the same model. The public name belongs to this
	// contract alone, so another contract can give it a different name.
	for _, m := range []model{catalog, modelOf[catalogListing]("Alternative", "Another catalog.")} {
		c := Contract{root: rootOf[[]catalogListing](m, m)}
		data, err := c.Schema("dev", io.Discard)
		require.NoError(t, err)
		require.Contains(t, string(data), "#/$defs/"+m.name)
	}
}

func TestDefinitionUsage(t *testing.T) {
	c, err := Lookup("inspect", "table")
	require.NoError(t, err)
	// Table is expanded at the root. Its public definition is needed only
	// in the source contract.
	c.root.children = append(c.root.children,
		modelOf[schemaListing]("Schema", "Unused."),
		modelOf[catalogListing]("Catalog", "Unused."))
	var warnings bytes.Buffer
	_, err = c.Schema("rev1", &warnings)
	require.NoError(t, err)
	require.Equal(t, "unused JSON Schema definition: Catalog\n"+
		"unused JSON Schema definition: Schema\n", warnings.String())

	c, err = Lookup("inspect", "overview")
	require.NoError(t, err)
	_, err = c.Schema("dev", io.Discard)
	require.NoError(t, err)

	c, err = Lookup("inspect", "source")
	require.NoError(t, err)
	// Omit Table alone while retaining every definition that Table uses.
	c.root = rootOf[metadata.Source](c.root.children[0].children...)
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "unregistered JSON Schema definition for metadata.Table")
	require.ErrorContains(t, err, "internal/outputschema/definitions.go")
}

func TestDefinitionNameCollision(t *testing.T) {
	type Catalog struct{ Other string }
	type root struct {
		Known   catalogListing
		Unknown Catalog
	}
	c := Contract{root: rootOf[root](modelOf[catalogListing]("Catalog", "A catalog."))}
	_, err := c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "unregistered JSON Schema definition for outputschema.Catalog")
}

func TestLookup(t *testing.T) {
	for _, c := range All() {
		got, err := Lookup(c.Command, c.Mode)
		require.NoError(t, err)
		require.Equal(t, c.Path(), got.Path())
		want, err := c.Schema("dev", io.Discard)
		require.NoError(t, err)
		data, err := got.Schema("dev", io.Discard)
		require.NoError(t, err)
		require.Equal(t, want, data)
	}
	for _, pair := range [][2]string{
		{"driver ls", "overview"}, {"inspect", ""}, {"inspect", "missing"}, {"other", "source"},
	} {
		_, err := Lookup(pair[0], pair[1])
		require.ErrorContains(t, err, "no JSON Schema")
	}
}
