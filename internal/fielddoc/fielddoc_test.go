package fielddoc

import (
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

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
  hidden struct {
  // Hidden.
  X string
  }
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
		"pkg.Item.A":   "Leading documentation.\n",
		"pkg.Item.B":   "Leading documentation.\n",
		"pkg.Item.C":   "Only trailing.\n",
		"pkg.hidden.X": "Hidden.\n",
	}, docs)
	require.ErrorContains(t, collectFieldDocs(docs, "pkg", "broken.go", []byte("package")), "broken.go")
}

func TestParse(t *testing.T) {
	type Item struct{ Name string }
	typ := reflect.TypeFor[Item]()
	files := fstest.MapFS{
		"item.go":       {Data: []byte("package fielddoc\ntype Item struct {\n// Name is a label.\nName string\n}")},
		"other/item.go": {Data: []byte("package other\ntype Item struct {\n// A different name.\nName string\n}")},
	}
	docs, err := Parse(files, typ.PkgPath())
	require.NoError(t, err)
	require.Equal(t, "Name is a label.\n", docs(typ, "Name"))
	require.Empty(t, docs(typ, "Unknown"))
}
