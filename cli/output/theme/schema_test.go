package theme_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/theme"
)

func TestSchemaElementKeys(t *testing.T) {
	schema, err := theme.Schema()
	require.NoError(t, err)
	require.Equal(t, "#/$defs/elementKey", schema.Definitions["styles"].PropertyNames.Ref)
	got := schema.Definitions["elementKey"].Enum
	keys := theme.AllKeys()
	require.Len(t, got, len(keys))
	for i, key := range keys {
		require.Equal(t, key.String(), got[i])
	}
}
