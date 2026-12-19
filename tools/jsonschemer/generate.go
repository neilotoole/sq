package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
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
		{"driver/ls", "sq driver ls", "Drivers available to sq.", []driver.Metadata{}},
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
		s := r.Reflect(entry.value)
		if err = adjustInspect(entry.path, s); err != nil {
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
		c[path], err = encode(doc)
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
