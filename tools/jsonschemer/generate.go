package main

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"maps"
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
		if field == "" {
			return "" // Entry points and definitions have their own descriptions.
		}
		key := filepath.Join(root, strings.TrimPrefix(t.PkgPath(), modulePath)) + "." + t.Name() + "." + field
		f, _ := t.FieldByName(field)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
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
	if err := definitions.validate(); err != nil {
		return nil, err
	}
	used := map[string]bool{}
	r, err := reflector(root, warnings)
	if err != nil {
		return nil, err
	}
	c := collection{revisionFile: []byte(rev + "\n")}
	cat := catalog{Schema: "https://www.schemastore.org/schema-catalog.json", Version: 1}
	for _, entry := range entries() {
		path := "cmd/" + entry.path + ".schema.json"
		id := baseURL + rev + "/" + path
		s, reflectErr := definitions.reflectOutput(r, entry, used)
		if reflectErr != nil {
			return nil, errz.Wrap(reflectErr, path)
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
	definitions.warnUnused(used, warnings)
	c[catalogFile], err = encode(cat)
	return c, err
}

// Invopop also asks for names of expanded roots and inline values. Keep
// unregistered names separate from public names and check only the definitions
// that survive the writer's projection.
func (reg definitionRegistry) reflectOutput(r *jsonschema.Reflector, entry entryPoint,
	used map[string]bool,
) (*jsonschema.Schema, error) {
	types := map[string]reflect.Type{}
	r.Namer = func(t reflect.Type) string {
		if t.Name() == "" {
			return ""
		}
		name := reg[t].name
		if name == "" {
			name = "_" + t.String()
		}
		types[name] = t
		return name
	}
	s := r.Reflect(entry.value)
	if entry.path == "inspect--overview" {
		projectOverview(s)
	}
	constrain := func(t reflect.Type, obj *jsonschema.Schema) error {
		constrainOmittedFields(t, obj)
		if strings.HasPrefix(entry.path, "inspect--") {
			return constrainObject(t, obj)
		}
		return nil
	}
	if err := constrain(reflect.TypeOf(entry.value), s); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(s.Definitions)) {
		t := types[name]
		def, ok := reg[t]
		if !ok {
			return nil, errz.Errorf("unregistered JSON Schema definition for %v: "+
				"register its name and description in tools/jsonschemer/definitions.go", t)
		}
		used[name] = true
		obj := s.Definitions[name]
		obj.Description = def.description
		if err := constrain(t, obj); err != nil {
			return nil, err
		}
	}
	return s, nil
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
