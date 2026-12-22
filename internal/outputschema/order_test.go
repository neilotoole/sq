package outputschema

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchemaOrder(t *testing.T) {
	var input map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{
      "$defs":{"type":false,"a":true}, "x-b":1, "x-a":2, "required":["z","a"],
      "properties":{"type":{"enum":["z","a"],"type":"string"},"a":{"type":"string","description":"a < b"}},
      "oneOf":[{"type":"string","title":"Z"},{"title":"A"}],
      "examples":[{"type":"literal","a":0,"required":["z","a"]}],
      "$id":"urn:test", "$schema":"draft", "description":"doc", "title":"Title"
    }`), &input))
	data, err := encode(orderSchema(input))
	require.NoError(t, err)
	require.Contains(t, string(data), "a < b")
	var compact bytes.Buffer
	require.NoError(t, json.Compact(&compact, data))
	require.Equal(t, `{"$schema":"draft","$id":"urn:test","title":"Title","description":"doc",`+
		`"examples":[{"a":0,"required":["z","a"],"type":"literal"}],`+
		`"oneOf":[{"title":"Z","type":"string"},{"title":"A"}],"required":["a","z"],`+
		`"properties":{"a":{"description":"a < b","type":"string"},"type":{"type":"string","enum":["z","a"]}},`+
		`"x-a":2,"x-b":1,"$defs":{"a":true,"type":false}}`, compact.String())
}
