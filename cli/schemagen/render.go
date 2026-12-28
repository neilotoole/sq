package schemagen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/invopop/jsonschema"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source/location"
)

// URL returns the canonical identifier for this revision of the schema.
func (c Contract) URL(revision string) string {
	return "https://sq.io/jsonschema/" + revision + "/" + c.Path()
}

// Schema renders a complete JSON Schema for the selected contract.
// The CLI and the release tool differ only in the revision they supply
// and whether they display maintainer warnings.
func (c Contract) Schema(revision string, warnings io.Writer) ([]byte, error) {
	s, examples, err := c.generate(warnings)
	if err != nil {
		return nil, err
	}
	s.Version = jsonschema.Version
	s.Title, s.Description, s.ID = c.Title, c.Description, jsonschema.ID(c.URL(revision))
	data, err := json.Marshal(s)
	if err != nil {
		return nil, errz.Err(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err = dec.Decode(&doc); err != nil {
		return nil, errz.Err(err)
	}
	if c.Nullable {
		if doc["type"] != "object" {
			return nil, errz.New("nullable output must be an object")
		}
		doc["type"] = []string{"object", "null"}
	}
	// Apply examples after normalization so typed examples retain the writer's field order.
	if err = examples.apply(doc, c.Path()); err != nil {
		return nil, err
	}
	return encode(orderSchema(doc))
}

func (c Contract) generate(warnings io.Writer) (*jsonschema.Schema, Examples, error) {
	if c.Generate != nil {
		if c.Root.typ != nil || len(c.Omit) != 0 {
			return nil, Examples{}, errz.New("custom schema cannot specify a reflected root or omit fields")
		}
		s, err := c.Generate()
		if err != nil {
			return nil, Examples{}, errz.Wrap(err, c.Path())
		}
		if s == nil {
			return nil, Examples{}, errz.Errorf("missing generated schema for %s", c.Path())
		}
		// The generator may reuse its schema. Only root metadata changes before encoding.
		root := *s
		return &root, c.Examples, nil
	}
	if c.Root.typ == nil {
		return nil, Examples{}, errz.Errorf("missing root or generator for %s", c.Path())
	}
	reg, err := c.definitions()
	if err != nil {
		return nil, Examples{}, err
	}
	r := &jsonschema.Reflector{
		Anonymous: true, ExpandedStruct: !c.Root.recursive,
		LookupComment: fieldDescriptions(c.FieldDocs, warnings),
	}
	used := map[string]bool{}
	s, err := reg.reflectOutput(r, c, used)
	if err != nil {
		return nil, Examples{}, err
	}
	reg.warnUnused(used, warnings)
	examples := c.Root.examples
	if c.Root.recursive {
		examples.Properties = nil
	}
	examples.Definitions = make(map[string]Examples)
	for _, def := range reg {
		if !used[def.name] {
			continue
		}
		e := def.examples
		if def.recursive {
			e.Values = nil
		}
		examples.Definitions[def.name] = e
	}
	return s, examples, nil
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, errz.Err(err)
	}
	return buf.Bytes(), nil
}

type fieldLookup func(reflect.Type, string) string

func fieldDescriptions(docs fieldLookup, warnings io.Writer) fieldLookup {
	return func(t reflect.Type, field string) string {
		if field == "" || docs == nil {
			return "" // Root and definition descriptions are explicit.
		}
		first, _, _ := strings.Cut(docs(t, field), "\n\n")
		words := strings.Fields(first)
		if len(words) == 0 {
			fmt.Fprintf(warnings, "missing description: %s.%s.%s\n", t.PkgPath(), t.Name(), field)
			return ""
		}
		f, _ := t.FieldByName(field)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && words[0] == field {
			words[0] = name
		}
		return strings.Join(words, " ")
	}
}

// Invopop also asks for names of expanded roots and inline values. Keep
// unregistered names separate from public names and check only the definitions
// that survive the writer's projection.
func (reg definitionRegistry) reflectOutput(r *jsonschema.Reflector, entry Contract,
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
	// The reflector inlines named strings by default. Registered strings can
	// share one local definition, just like registered objects and arrays.
	stringsByName := jsonschema.Definitions{}
	r.Mapper = func(t reflect.Type) *jsonschema.Schema {
		if t == reflect.TypeFor[location.Loc]() {
			// It's encoded as text.
			return &jsonschema.Schema{Type: "string"}
		}
		def, ok := reg[t]
		if !ok || t.Kind() != reflect.String {
			return nil
		}
		stringsByName[def.name] = &jsonschema.Schema{Type: "string"}
		return &jsonschema.Schema{Ref: "#/$defs/" + def.name}
	}
	root, err := entry.rootType(r)
	if err != nil {
		return nil, err
	}
	s := r.ReflectFromType(root)
	maps.Copy(s.Definitions, stringsByName)
	if !entry.Root.recursive {
		if err := entry.Root.constrain(s); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Definitions)) {
		t := types[name]
		def, ok := reg[t]
		if !ok {
			return nil, errz.Errorf("unregistered JSON Schema definition for %v: "+
				"register its name and description in the command's cli/cmd_*_schema.go file", t)
		}
		used[name] = true
		obj := s.Definitions[name]
		obj.Description = def.description
		if err := def.constrain(obj); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Project before reflection. This keeps definitions reachable through
// other fields and avoids generating definitions for omitted fields.
func (c Contract) rootType(r *jsonschema.Reflector) (reflect.Type, error) {
	t := c.Root.typ
	if t == nil {
		return nil, errz.New("missing output contract root type")
	}
	if len(c.Omit) == 0 {
		return t, nil
	}
	if t.Kind() != reflect.Struct {
		return nil, errz.Errorf("cannot omit properties from %s", t)
	}

	var fields []reflect.StructField
	var omitted []string
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			return nil, errz.Errorf("cannot project %s with embedded field %s", t, f.Name)
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if slices.Contains(c.Omit, name) {
			omitted = append(omitted, name)
			continue
		}
		fields = append(fields, f)
	}
	for _, name := range c.Omit {
		if !slices.Contains(omitted, name) {
			return nil, errz.Errorf("unknown omitted property %q on %s", name, t)
		}
	}

	projected := reflect.StructOf(fields)
	if lookup := r.LookupComment; lookup != nil {
		r.LookupComment = func(owner reflect.Type, field string) string {
			if owner == projected {
				owner = t
			}
			return lookup(owner, field)
		}
	}
	return projected, nil
}
