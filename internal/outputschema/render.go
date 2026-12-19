package outputschema

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/invopop/jsonschema"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// URL returns the canonical identifier for this revision of the schema.
func (c Contract) URL(revision string) string {
	return "https://sq.io/jsonschema/" + revision + "/" + c.Path()
}

// Schema renders a complete JSON Schema from the compiled output type.
// The CLI and the release tool differ only in the revision they supply
// and whether they display maintainer warnings.
func (c Contract) Schema(revision string, warnings io.Writer) ([]byte, error) {
	docs, err := libsq.MetadataFieldDocs()
	if err != nil {
		return nil, err
	}
	reg, err := c.definitions()
	if err != nil {
		return nil, err
	}
	r := &jsonschema.Reflector{Anonymous: true, ExpandedStruct: true, LookupComment: fieldDescriptions(docs, warnings)}
	used := map[string]bool{}
	s, err := reg.reflectOutput(r, c, used)
	if err != nil {
		return nil, err
	}
	reg.warnUnused(used, warnings)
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
	// Add examples after normalization to preserve the writer's field order.
	if err = c.Root.applyExamples(doc); err != nil {
		return nil, err
	}
	defs, _ := doc["$defs"].(map[string]any)
	for _, def := range reg {
		if obj, ok := defs[def.name].(map[string]any); ok {
			if err = def.applyExamples(obj); err != nil {
				return nil, err
			}
		}
	}
	return encode(orderSchema(doc))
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
		if field == "" {
			return "" // Root and definition descriptions are explicit.
		}
		first, _, _ := strings.Cut(docs(t, field), "\n\n")
		words := strings.Fields(first)
		if len(words) == 0 {
			if strings.HasPrefix(t.PkgPath(), "github.com/neilotoole/sq/libsq/") {
				fmt.Fprintf(warnings, "missing description: %s.%s.%s\n", t.PkgPath(), t.Name(), field)
			}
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
	s := r.ReflectFromType(entry.Root.typ)
	if entry.Command == "inspect" && entry.Mode == "overview" {
		projectOverview(s)
	}
	constrain := func(t reflect.Type, obj *jsonschema.Schema) error {
		constrainOmittedFields(t, obj)
		if entry.Command == "inspect" {
			return constrainObject(t, obj)
		}
		return nil
	}
	if err := constrain(entry.Root.typ, s); err != nil {
		return nil, err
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
