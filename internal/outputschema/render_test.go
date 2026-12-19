package outputschema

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
	require.Contains(t, warnings.String(), "outputschema.sample.Comment")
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
