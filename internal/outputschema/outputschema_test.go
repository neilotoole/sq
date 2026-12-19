package outputschema

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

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
