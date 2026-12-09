package typetest

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/metadata"
)

func Test_inspectColumnJSON(t *testing.T) {
	b, err := inspectColumnJSON(&metadata.Column{Name: "c", BaseType: "int", ColumnType: "int"})
	require.NoError(t, err)
	require.Contains(t, string(b), `"base_type": "int"`)

	// The writer prints a nil column as null, which must not decode as a
	// column with every field empty.
	_, err = inspectColumnJSON(nil)
	require.ErrorContains(t, err, "column is null")
}
