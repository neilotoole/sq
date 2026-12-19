package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJSONSchemaLookup(t *testing.T) {
	for _, c := range OutputContracts() {
		got, err := lookupOutputContract(c.Command, c.Mode)
		require.NoError(t, err)
		require.Equal(t, c.Path(), got.Path())
		var warnings bytes.Buffer
		want, err := c.Schema("dev", &warnings)
		require.NoError(t, err)
		require.NotContains(t, warnings.String(), "unused JSON Schema definition", c.Path())
		data, err := got.Schema("dev", io.Discard)
		require.NoError(t, err)
		require.Equal(t, want, data)
	}
	for _, pair := range [][2]string{
		{"driver ls", "overview"}, {"inspect", ""}, {"inspect", "missing"}, {"other", "source"},
	} {
		_, err := lookupOutputContract(pair[0], pair[1])
		require.ErrorContains(t, err, "no JSON Schema")
	}
}

func TestJSONSchemaRevision(t *testing.T) {
	t.Parallel()
	for _, c := range OutputContracts() {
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
