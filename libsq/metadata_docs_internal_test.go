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

func TestCollectFieldDocs(t *testing.T) {
	const src = `package demo
 type (
  Ignore int
  Item struct {
   // Leading documentation.
   A,B string // Trailing.
   C int // Only trailing.
   hidden bool // Private.
  }
  hidden struct { X string /* Hidden. */ }
 )
 func local() {
  type Item struct {
   A int // Shadowed.
  }
 }
 `
	docs := make(map[string]string)
	require.NoError(t, collectFieldDocs(docs, "pkg", "example.go", []byte(src)))
	require.Equal(t, map[string]string{
		"pkg.Item.A": "Leading documentation.\n",
		"pkg.Item.B": "Leading documentation.\n",
		"pkg.Item.C": "Only trailing.\n",
	}, docs)
	require.ErrorContains(t, collectFieldDocs(docs, "pkg", "broken.go", []byte("package")), "broken.go")
}
