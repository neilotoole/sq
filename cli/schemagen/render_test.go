package schemagen

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"testing"

	"github.com/invopop/jsonschema"
	"github.com/stretchr/testify/require"
)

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
	s, err := definitionRegistry{}.reflectOutput(r, Contract{Root: RootOf[sample]()}, map[string]bool{})
	require.NoError(t, err)
	for _, name := range []string{"text", "custom"} {
		prop, ok := s.Properties.Get(name)
		require.True(t, ok)
		require.Nil(t, prop.MinLength)
	}
}

func TestFieldDescriptions(t *testing.T) {
	var warnings bytes.Buffer
	lookup := fieldDescriptions(func(_ reflect.Type, field string) string {
		if field == "RowCount" {
			return "RowCount is the\n number of rows.\n\nDetails for callers."
		}
		return ""
	}, &warnings)
	type sample struct {
		RowCount int    `json:"row_count"`
		Comment  string `json:"comment"`
	}
	typ := reflect.TypeFor[sample]()
	require.Empty(t, lookup(typ, ""))
	require.Equal(t, "row_count is the number of rows.", lookup(typ, "RowCount"))
	require.Empty(t, warnings.String())
	require.Empty(t, lookup(typ, "Comment"))
	require.Contains(t, warnings.String(), "schemagen.sample.Comment")
}

// Removing a root property keeps shared and nested definitions alive.
// The remaining fields keep their Go comments and omission rules.
func TestProjection(t *testing.T) {
	type item struct {
		Value string `json:"value"`
	}
	type ignored struct{ Data string }
	type response struct {
		Name   string  `json:"label,omitempty"`
		Extra  ignored `json:"extra"`
		First  item    `json:"first"`
		Second item    `json:"second"`
	}
	c := Contract{
		Root: RootOf[response](ModelOf[item]("Item", "A shared definition.")),
		Omit: []string{"extra", "first"},
		FieldDocs: func(owner reflect.Type, field string) string {
			switch owner {
			case reflect.TypeFor[response]():
				if field == "Name" {
					return "Name is the label."
				}
				require.Equal(t, "Second", field)
				return "Second is the retained item."
			case reflect.TypeFor[item]():
				return "Value of the item."
			default:
				t.Fatalf("unexpected documentation lookup on %s", owner)
				return ""
			}
		},
	}
	data, err := c.Schema("dev", io.Discard)
	require.NoError(t, err)
	var s jsonschema.Schema
	require.NoError(t, json.Unmarshal(data, &s))
	require.Len(t, s.Definitions, 1)
	require.Contains(t, s.Definitions, "Item")
	require.Equal(t, []string{"second"}, s.Required)
	name, ok := s.Properties.Get("label")
	require.True(t, ok)
	require.Equal(t, "label is the label.", name.Description)
	require.Equal(t, new(uint64(1)), name.MinLength)
	second, ok := s.Properties.Get("second")
	require.True(t, ok)
	require.Equal(t, "#/$defs/Item", second.Ref)
	for _, omitted := range c.Omit {
		_, ok = s.Properties.Get(omitted)
		require.False(t, ok)
	}

	c.Omit = []string{"missing"}
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "unknown omitted property")
	c.Root = RootOf[[]response]()
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "cannot omit properties")
	type embedded struct{ response }
	c.Root = RootOf[embedded]()
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "embedded field")
}

func TestGeneratedContract(t *testing.T) {
	c := Contract{
		Global: "custom", Title: "Custom", Description: "Example schema.",
		Generate: func() (*jsonschema.Schema, error) {
			p := jsonschema.NewProperties()
			p.Set("label", &jsonschema.Schema{Ref: "#/$defs/Label"})
			return &jsonschema.Schema{
				Type: "object", Properties: p,
				Definitions: jsonschema.Definitions{"Label": {Type: "string"}},
			}, nil
		},
		Examples: Examples{
			Values:      []any{map[string]any{"label": "One"}},
			Properties:  PropertyExamples{"label": {"Two"}},
			Definitions: map[string]Examples{"Label": {Values: []any{"Three"}}},
		},
	}
	data, err := c.Schema("dev", io.Discard)
	require.NoError(t, err)
	var got jsonschema.Schema
	require.NoError(t, json.Unmarshal(data, &got))
	require.Equal(t, "https://sq.io/jsonschema/dev/custom.schema.json", string(got.ID))
	require.Equal(t, jsonschema.Version, got.Version)
	require.Equal(t, c.Title, got.Title)
	require.Equal(t, c.Examples.Values, got.Examples)
	prop, ok := got.Properties.Get("label")
	require.True(t, ok)
	require.Equal(t, []any{"Two"}, prop.Examples)
	require.Equal(t, []any{"Three"}, got.Definitions["Label"].Examples)

	c.Examples.Definitions["typo"] = Examples{}
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "unknown example definition")
	c.Root = RootOf[string]()
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "reflected root")
}

func TestGeneratedContractPreservesSchema(t *testing.T) {
	original := jsonschema.Schema{
		Version:     "https://json-schema.org/draft-07/schema#",
		ID:          "https://example.org/original.schema.json",
		Title:       "Original",
		Description: "The generator's description.",
		Type:        "string",
	}
	shared := original
	c := Contract{
		Global: "custom", Title: "Custom", Description: "The contract's description.",
		Generate: func() (*jsonschema.Schema, error) { return &shared, nil },
	}
	for _, revision := range []string{"dev", "rev1"} {
		data, err := c.Schema(revision, io.Discard)
		require.NoError(t, err)
		var got jsonschema.Schema
		require.NoError(t, json.Unmarshal(data, &got))
		require.Equal(t, jsonschema.Version, got.Version)
		require.Equal(t, jsonschema.ID(c.URL(revision)), got.ID)
		require.Equal(t, c.Title, got.Title)
		require.Equal(t, c.Description, got.Description)
		require.Equal(t, original, shared)
	}
}

func TestGeneratedContractErrors(t *testing.T) {
	c := Contract{
		Global:   "custom",
		Generate: func() (*jsonschema.Schema, error) { return nil, io.ErrUnexpectedEOF },
	}
	_, err := c.Schema("dev", io.Discard)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)

	c.Generate = func() (*jsonschema.Schema, error) {
		return nil, nil //nolint:nilnil // Simulate a generator that forgot to return a schema.
	}
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "missing generated schema for custom.schema.json")
}
