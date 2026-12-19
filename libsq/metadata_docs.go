package libsq

import (
	"embed"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"reflect"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Go reflection omits comments. Compile the declarations into the binary
// alongside their types so a plain go build keeps field documentation current.
// Keep this list explicit to exclude tests and unrelated implementation files.
//
//go:embed driver/driver.go source/metadata/metadata.go
var metadataSources embed.FS

// MetadataFieldDocs returns a lookup for the Go documentation of fields on
// driver and source metadata structs. It parses the declarations on first use.
// The lookup returns an empty string for undocumented fields.
func MetadataFieldDocs() (func(reflect.Type, string) string, error) {
	return loadMetadataDocs()
}

var loadMetadataDocs = sync.OnceValues(func() (func(reflect.Type, string) string, error) {
	docs := make(map[string]string)
	err := fs.WalkDir(metadataSources, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errz.Err(err)
		}
		if entry.IsDir() {
			return nil
		}
		data, err := metadataSources.ReadFile(name)
		if err != nil {
			return errz.Err(err)
		}
		pkg := reflect.TypeFor[QueryContext]().PkgPath() + "/" + path.Dir(name)
		return collectFieldDocs(docs, pkg, name, data)
	})
	if err != nil {
		return nil, errz.Err(err)
	}
	return func(t reflect.Type, field string) string {
		return docs[t.PkgPath()+"."+t.Name()+"."+field]
	}, nil
})

func collectFieldDocs(docs map[string]string, pkg, name string, data []byte) error {
	file, err := parser.ParseFile(token.NewFileSet(), name, data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return errz.Wrapf(err, "parse metadata declarations in %s", name)
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts := spec.(*ast.TypeSpec)
			st, ok := ts.Type.(*ast.StructType)
			if !ok || !ts.Name.IsExported() {
				continue
			}
			for _, field := range st.Fields.List {
				doc := field.Doc
				if doc == nil {
					doc = field.Comment
				}
				for _, f := range field.Names {
					if f.IsExported() && doc != nil {
						docs[pkg+"."+ts.Name.Name+"."+f.Name] = doc.Text()
					}
				}
			}
		}
	}
	return nil
}
