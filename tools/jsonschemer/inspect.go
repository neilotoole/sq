package main

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/invopop/jsonschema"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// These projections mirror the writer-local wrappers in jsonw/metadatawriter.go.
type catalogListing struct {
	Catalog string `json:"catalog" jsonschema_description:"Catalog name."`
	Active  bool   `json:"active,omitempty" jsonschema_description:"True for the current catalog."`
}
type schemaListing struct {
	metadata.Schema
	Active bool `json:"active,omitempty" jsonschema_description:"True for the current schema."`
}

func inspectEntries() []entryPoint {
	return []entryPoint{
		{"inspect--catalogs", "sq inspect catalogs", "Catalogs available to a source.", []catalogListing{}},
		{"inspect--dbprops", "sq inspect dbprops", "Driver-specific database properties.", map[string]any{}},
		{"inspect--overview", "sq inspect overview", "Source metadata without table details.", metadata.Source{}},
		{"inspect--schemata", "sq inspect schemata", "Schemas in the active catalog.", []schemaListing{}},
		{"inspect--source", "sq inspect source", "Source metadata including tables and views.", metadata.Source{}},
		{"inspect--table", "sq inspect table", "Table or view metadata.", metadata.Table{}},
	}
}

func serializedKinds() ([]any, error) {
	var values []any
	for _, k := range kind.All() {
		data, err := json.Marshal(k)
		if err != nil {
			return nil, errz.Err(err)
		}
		var name any
		if err = json.Unmarshal(data, &name); err != nil {
			return nil, errz.Err(err)
		}
		if _, ok := name.(string); !ok {
			return nil, errz.Errorf("kind %d is not a string", k)
		}
		values = append(values, name)
	}
	return values, nil
}

func adjustInspect(path string, s *jsonschema.Schema) error {
	if !strings.HasPrefix(path, "inspect--") {
		return nil
	}
	if path == "inspect--overview" {
		for _, name := range []string{"tables", "table_count", "view_count"} {
			s.Properties.Delete(name)
			s.Required = slices.DeleteFunc(s.Required, func(v string) bool { return v == name })
		}
		// All source definitions currently belong to the omitted tables.
		s.Definitions = nil
	}
	if s.Properties != nil {
		constrainObject(strings.TrimPrefix(path, "inspect--"), s)
	}
	for name, d := range s.Definitions {
		constrainObject(name, d)
		if name == "Column" {
			values, err := serializedKinds()
			if err != nil {
				return err
			}
			prop, ok := d.Properties.Get("kind")
			if !ok {
				return errz.New("column lacks kind")
			}
			prop.Type = "string"
			prop.Enum = values
		}
	}
	return nil
}

func constrainObject(name string, d *jsonschema.Schema) {
	if d.Properties == nil {
		return
	}
	if name == "FKGroup" {
		d.MinProperties = new(uint64(1))
	}
	for field, p := range d.Properties.FromOldest() {
		switch {
		case field == "active":
			p.Const = true
		case field == "tables" || field == "columns" && (name == "Table" || name == "table"):
			// Preserve nil slices from empty sources and zero-column Postgres tables.
			d.Properties.Set(field, &jsonschema.Schema{OneOf: []*jsonschema.Schema{p, {Type: "null"}}})
		case field == "table_type":
			p.Enum = []any{sqlz.TableTypeTable, sqlz.TableTypeView, sqlz.TableTypeMaterializedView, sqlz.TableTypeVirtual}
		case name == "Column" && field == "position":
			p.Minimum = "0"
		case field == "db_properties":
			p.MinProperties = new(uint64(1))
		case p.Type == "array" && (!slices.Contains(d.Required, field) || field == "columns" || field == "ref_columns"):
			p.MinItems = new(uint64(1))
		}
	}
}
