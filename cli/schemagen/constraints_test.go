package schemagen

import (
	"encoding/json"
	"io"
	"testing"

	"github.com/invopop/jsonschema"
	"github.com/stretchr/testify/require"
)

type status int

func (status) MarshalJSON() ([]byte, error) {
	return []byte(`"ready"`), nil
}

func TestConstraints(t *testing.T) {
	type item struct {
		State  status   `json:"state"`
		Count  int      `json:"count"`
		Values []string `json:"values,omitempty"`
	}
	model := ModelOf[item]("Item", "An item.").WithConstraints(
		Minimum("count", 0), MinItems("values", 2), MinProperties(1), StringEnum("state", status(1)),
	)
	// Reusing the model in multiple paths must give it the same rules
	// as rendering it at the root of a separate contract.
	for _, c := range []Contract{{Root: model}, {Root: RootOf[[]item](model, model)}} {
		data, err := c.Schema("dev", io.Discard)
		require.NoError(t, err)
		var s jsonschema.Schema
		require.NoError(t, json.Unmarshal(data, &s))
		obj := &s
		if s.Type == "array" {
			obj = s.Definitions["Item"]
			require.NotNil(t, obj)
		}
		require.Equal(t, new(uint64(1)), obj.MinProperties)
		count, ok := obj.Properties.Get("count")
		require.True(t, ok)
		require.Equal(t, json.Number("0"), count.Minimum)
		values, ok := obj.Properties.Get("values")
		require.True(t, ok)
		require.Equal(t, new(uint64(2)), values.MinItems)
		state, ok := obj.Properties.Get("state")
		require.True(t, ok)
		require.Equal(t, "string", state.Type)
		require.Equal(t, []any{"ready"}, state.Enum)
	}

	for _, tc := range []struct {
		rule Constraint
		msg  string
	}{
		{Minimum("old_name", 1), "unknown constraint property"},
		{Minimum("values", 1), "invalid constraint"},
		{MinItems("count", 1), "invalid constraint"},
		{StringEnum[string]("state"), "invalid constraint"},
		{StringEnum("state", 1), "expected a JSON string"},
	} {
		c := Contract{Root: model.WithConstraints(tc.rule)}
		_, err := c.Schema("dev", io.Discard)
		require.ErrorContains(t, err, tc.msg)
	}
}

func TestOrNull(t *testing.T) {
	type item struct {
		Name *string `json:"name"`
	}
	model := ModelOf[item]("Item", "An item.")
	data, err := Contract{Root: model.WithConstraints(OrNull("name"))}.Schema("dev", io.Discard)
	require.NoError(t, err)
	var s struct {
		Properties map[string]struct {
			Type []string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	require.NoError(t, json.Unmarshal(data, &s))
	require.Equal(t, []string{"string", "null"}, s.Properties["name"].Type)
	require.Equal(t, []string{"name"}, s.Required)

	_, err = Contract{Root: model.WithConstraints(OrNull(""))}.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "invalid constraint")
}

func TestOmittedCollections(t *testing.T) {
	type entry struct {
		List     []string       `json:"list,omitempty"`
		Dict     map[string]any `json:"dict,omitempty"`
		Ptr      *[]string      `json:"ptr,omitempty"`
		Bytes    []byte         `json:"bytes,omitempty"`
		Required []string       `json:"required"`
	}
	s, err := definitionRegistry{}.reflectOutput(&jsonschema.Reflector{ExpandedStruct: true},
		Contract{Root: RootOf[entry]()}, map[string]bool{})
	require.NoError(t, err)
	p := func(name string) *jsonschema.Schema {
		v, ok := s.Properties.Get(name)
		require.True(t, ok)
		return v
	}
	require.Equal(t, new(uint64(1)), p("list").MinItems)
	require.Equal(t, new(uint64(1)), p("dict").MinProperties)
	for _, name := range []string{"ptr", "bytes", "required"} {
		require.Nil(t, p(name).MinItems)
	}
}
