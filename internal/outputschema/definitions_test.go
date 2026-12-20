package outputschema

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefinitionRegistry(t *testing.T) {
	type catalogListing struct{ Catalog string }
	type other struct{ Value string }
	catalog := ModelOf[catalogListing]("Catalog", "A catalog.")
	for _, tc := range []struct {
		other Model
		msg   string
	}{
		{ModelOf[other]("", "A schema."), "invalid definition name"},
		{ModelOf[other]("catalog_listing", "A catalog."), "invalid definition name"},
		{ModelOf[other]("Schema", "  "), "missing description"},
		{ModelOf[other]("Catalog", "A schema."), "duplicate definition name"},
		{ModelOf[catalogListing]("Other", "A different type."), "conflicting models"},
	} {
		c := Contract{Root: RootOf[[]catalogListing](catalog, tc.other)}
		_, err := c.Schema("dev", io.Discard)
		require.ErrorContains(t, err, tc.msg)
	}

	// Two paths can reach the same model. The public name belongs to this
	// contract alone, so another contract can give it a different name.
	for _, m := range []Model{catalog, ModelOf[catalogListing]("Alternative", "Another catalog.")} {
		c := Contract{Root: RootOf[[]catalogListing](m, m)}
		data, err := c.Schema("dev", io.Discard)
		require.NoError(t, err)
		require.Contains(t, string(data), "#/$defs/"+m.name)
	}
}

func TestDefinitionUsage(t *testing.T) {
	type table struct{ Name string }
	type source struct{ Tables []table }
	type schema struct{ Name string }
	type catalog struct{ Name string }

	c := Contract{Root: RootOf[table](
		ModelOf[schema]("Schema", "Unused."),
		ModelOf[catalog]("Catalog", "Unused."),
	)}
	var warnings bytes.Buffer
	_, err := c.Schema("rev1", &warnings)
	require.NoError(t, err)
	require.Equal(t, "unused JSON Schema definition: Catalog\n"+
		"unused JSON Schema definition: Schema\n", warnings.String())

	// An expanded root needs no registration until it appears as a nested type.
	c.Root = RootOf[source]()
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "unregistered JSON Schema definition for outputschema.table")
	require.ErrorContains(t, err, "cli/cmd_*_schema.go")
}

func TestDefinitionNameCollision(t *testing.T) {
	type catalogListing struct{ Catalog string }
	type Catalog struct{ Other string }
	type root struct {
		Known   catalogListing
		Unknown Catalog
	}
	c := Contract{Root: RootOf[root](ModelOf[catalogListing]("Catalog", "A catalog."))}
	_, err := c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "unregistered JSON Schema definition for outputschema.Catalog")
}
