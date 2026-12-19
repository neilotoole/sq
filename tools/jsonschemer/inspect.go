package main

import (
	"encoding/json"
	"reflect"
	"slices"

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
		{"inspect--catalogs", "sq inspect @src --catalogs --json", "Catalogs available to a source.", []catalogListing{}},
		{"inspect--dbprops", "sq inspect @src --dbprops --json", "Driver-specific database properties.", map[string]any{}},
		{"inspect--overview", "sq inspect @src --overview --json", "Source metadata without tables.", metadata.Source{}},
		{"inspect--schemata", "sq inspect @src --schemata --json", "Schemas in the active catalog.", []schemaListing{}},
		{"inspect--source", "sq inspect @src --json", "Source metadata including tables and views.", metadata.Source{}},
		{"inspect--table", "sq inspect @src.table --json", "Table or view metadata.", metadata.Table{}},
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

func projectOverview(s *jsonschema.Schema) {
	for _, name := range []string{"tables", "table_count", "view_count"} {
		s.Properties.Delete(name)
		s.Required = slices.DeleteFunc(s.Required, func(v string) bool { return v == name })
	}
	// All source definitions currently belong to the omitted tables.
	s.Definitions = nil
}

func constrainObject(t reflect.Type, d *jsonschema.Schema) error {
	if d.Properties == nil {
		return nil
	}
	switch t {
	case reflect.TypeFor[metadata.FKGroup]():
		d.MinProperties = new(uint64(1))
	case reflect.TypeFor[metadata.Column]():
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
	for field, p := range d.Properties.FromOldest() {
		switch {
		case field == "table_type":
			p.MinLength = nil
			p.Enum = []any{sqlz.TableTypeTable, sqlz.TableTypeView, sqlz.TableTypeMaterializedView, sqlz.TableTypeVirtual}
		case t == reflect.TypeFor[metadata.Column]() && field == "position",
			t == reflect.TypeFor[metadata.Source]() && (field == "table_count" || field == "view_count" || field == "size"),
			t == reflect.TypeFor[metadata.Table]() && (field == "row_count" || field == "size"):
			p.Minimum = "0"
		case field == "db_properties":
			p.MinProperties = new(uint64(1))
		case p.Type == "array" && (!slices.Contains(d.Required, field) ||
			(field == "columns" && t != reflect.TypeFor[metadata.Table]()) || field == "ref_columns"):
			p.MinItems = new(uint64(1))
		}
	}
	return nil
}
