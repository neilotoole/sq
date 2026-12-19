package libsq

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestMetadataFieldDocs(t *testing.T) {
	docs, err := MetadataFieldDocs()
	require.NoError(t, err)
	require.Contains(t, docs(reflect.TypeFor[driver.Metadata](), "DefaultPort"), "DefaultPort")
	require.Contains(t, docs(reflect.TypeFor[metadata.Source](), "Handle"), "Handle")
	require.Empty(t, docs(reflect.TypeFor[metadata.Source](), "Nonexistent"))
}
