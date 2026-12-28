package libsq

import (
	"embed"
	"reflect"
	"sync"

	"github.com/neilotoole/sq/internal/fielddoc"
)

// Go reflection omits comments. Compile the declarations into the binary
// alongside their types so a plain go build keeps field documentation current.
// Keep this list explicit to exclude tests and unrelated implementation files.
//
//go:embed core/sqlz/typeparams.go driver/driver.go source/metadata/layout.go source/metadata/metadata.go source/source.go source/collection.go source/record.go
var metadataSources embed.FS

// MetadataFieldDocs returns a lookup for the Go documentation of fields on
// driver and source metadata structs. It parses the declarations on first use.
// The lookup returns an empty string for undocumented fields.
func MetadataFieldDocs() (func(reflect.Type, string) string, error) {
	return loadMetadataDocs()
}

var loadMetadataDocs = sync.OnceValues(func() (func(reflect.Type, string) string, error) {
	return fielddoc.Parse(metadataSources, reflect.TypeFor[QueryContext]().PkgPath())
})
