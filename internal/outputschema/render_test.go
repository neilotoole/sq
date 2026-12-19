package outputschema

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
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
	s, err := definitionRegistry{}.reflectOutput(r, Contract{root: rootOf[sample]()}, map[string]bool{})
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

func TestSchemaRevision(t *testing.T) {
	t.Parallel()
	for _, c := range All() {
		t.Run(c.Path(), func(t *testing.T) {
			t.Parallel()
			numbered, err := c.Schema("rev1", io.Discard)
			require.NoError(t, err)
			dev, err := c.Schema("dev", io.Discard)
			require.NoError(t, err)
			require.Contains(t, string(numbered), c.URL("rev1"))
			require.Equal(t, strings.Replace(string(numbered), c.URL("rev1"), c.URL("dev"), 1), string(dev))
		})
	}
}
