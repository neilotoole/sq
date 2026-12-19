// Package fielddoc reads Go field comments from embedded source files.
package fielddoc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"reflect"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Parse indexes field comments by declaring package, type and field.
// Import paths follow the directory layout under rootPkg.
func Parse(sources fs.FS, rootPkg string) (func(reflect.Type, string) string, error) {
	docs := make(map[string]string)
	err := fs.WalkDir(sources, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errz.Err(err)
		}
		if entry.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(sources, name)
		if err != nil {
			return errz.Err(err)
		}
		pkg := path.Join(rootPkg, path.Dir(name))
		return collectFieldDocs(docs, pkg, name, data)
	})
	if err != nil {
		return nil, errz.Err(err)
	}
	return func(t reflect.Type, field string) string {
		return docs[t.PkgPath()+"."+t.Name()+"."+field]
	}, nil
}

func collectFieldDocs(docs map[string]string, pkg, name string, data []byte) error {
	file, err := parser.ParseFile(token.NewFileSet(), name, data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return errz.Wrapf(err, "parse field declarations in %s", name)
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
