package main

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/invopop/jsonschema"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

type catalogEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	URL         string `json:"url"`
}

type catalog struct { //nolint:govet // Catalog field order.
	Schema  string         `json:"$schema"`
	Version int            `json:"version"`
	Schemas []catalogEntry `json:"schemas"`
}

type entryPoint struct { //nolint:govet // Keep paths and titles together.
	path, title, description string
	value                    any
}

func entries() []entryPoint {
	return append([]entryPoint{
		{"driver/ls", "sq driver ls --json", "Drivers available to sq.", []driver.Metadata{}},
	}, inspectEntries()...)
}

func reflector(root string, warnings io.Writer) (*jsonschema.Reflector, error) {
	r := &jsonschema.Reflector{Anonymous: true, ExpandedStruct: true}
	for _, dir := range []string{"libsq/driver", "libsq/source/metadata", "libsq/core/sqlz"} {
		if err := r.AddGoComments("", filepath.Join(root, dir), jsonschema.WithFullComment()); err != nil {
			return nil, errz.Err(err)
		}
	}
	comments := r.CommentMap
	r.CommentMap = nil
	r.LookupComment = func(t reflect.Type, field string) string {
		key := filepath.Join(root, strings.TrimPrefix(t.PkgPath(), modulePath)) + "." + t.Name()
		name := ""
		if field != "" {
			key += "." + field
			f, _ := t.FieldByName(field)
			name, _, _ = strings.Cut(f.Tag.Get("json"), ",")
		}
		first, _, _ := strings.Cut(comments[key], "\n\n")
		words := strings.Fields(first)
		if len(words) == 0 {
			if strings.HasPrefix(t.PkgPath(), modulePath+"/libsq/") {
				fmt.Fprintf(warnings, "missing description: %s\n", key)
			}
			return ""
		}
		if name != "" && words[0] == field {
			words[0] = name
		}
		return strings.Join(words, " ")
	}
	return r, nil
}

func generate(root, rev string, warnings io.Writer) (collection, error) {
	r, err := reflector(root, warnings)
	if err != nil {
		return nil, err
	}
	c := collection{revisionFile: []byte(rev + "\n")}
	cat := catalog{Schema: "https://www.schemastore.org/schema-catalog.json", Version: 1}
	for _, entry := range entries() {
		path := "cmd/" + entry.path + ".schema.json"
		id := baseURL + rev + "/" + path
		s := reflectOutput(r, entry.value)
		if err = adjustInspect(entry, s); err != nil {
			return nil, err
		}
		s.Title, s.Description, s.ID = entry.title, entry.description, jsonschema.ID(id)
		var data []byte
		data, err = json.Marshal(s)
		if err != nil {
			return nil, errz.Err(err)
		}
		// Re-encode with stable key ordering and literal punctuation in descriptions.
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		var doc map[string]any
		if err = dec.Decode(&doc); err != nil {
			return nil, errz.Err(err)
		}
		c[path], err = encode(orderSchema(doc))
		if err != nil {
			return nil, err
		}
		if _, err = compileSchema(bytes.NewReader(c[path])); err != nil {
			return nil, errz.Wrap(err, path)
		}
		cat.Schemas = append(cat.Schemas, catalogEntry{entry.title, entry.description, id})
	}
	c[catalogFile], err = encode(cat)
	return c, err
}

// reflectOutput remembers the Go types behind local definitions so that fields
// in nested objects get the same omission rules as the expanded root.
func reflectOutput(r *jsonschema.Reflector, value any) *jsonschema.Schema {
	types := map[string]reflect.Type{}
	r.Namer = func(t reflect.Type) string {
		if t.Kind() == reflect.Struct {
			types[t.Name()] = t
		}
		return t.Name()
	}
	s := r.Reflect(value)
	constrainOmittedFields(reflect.TypeOf(value), s)
	for name, def := range s.Definitions {
		constrainOmittedFields(types[name], def)
	}
	return s
}

func constrainOmittedFields(t reflect.Type, s *jsonschema.Schema) {
	if t == nil || t.Kind() != reflect.Struct || s.Properties == nil {
		return
	}
	for _, f := range reflect.VisibleFields(t) {
		key, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || !slices.Contains(strings.Split(opts, ","), "omitempty") {
			continue
		}
		if key == "" {
			key = f.Name
		}
		p, ok := s.Properties.Get(key)
		if !ok || f.Type.Kind() == reflect.Pointer || len(p.Enum) != 0 {
			continue
		}
		ptr := reflect.PointerTo(f.Type)
		if ptr.Implements(reflect.TypeFor[json.Marshaler]()) || ptr.Implements(reflect.TypeFor[encoding.TextMarshaler]()) {
			continue
		}
		switch {
		case f.Type.Kind() == reflect.Bool && p.Type == "boolean":
			p.Const = true
		case f.Type.Kind() == reflect.String && p.Type == "string":
			p.MinLength = new(uint64(1))
		}
	}
}
