package outputschema

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/invopop/jsonschema"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/metadata"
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
	typ := reflect.TypeFor[metadata.Table]()
	require.Empty(t, lookup(typ, ""))
	require.Equal(t, "row_count is the number of rows.", lookup(typ, "RowCount"))
	require.Empty(t, warnings.String())
	require.Empty(t, lookup(typ, "Comment"))
	require.Contains(t, warnings.String(), "metadata.Table.Comment")
}
