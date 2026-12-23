package schemagen

import (
	"maps"
	"slices"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// PropertyExamples maps JSON property names to sample values.
type PropertyExamples map[string][]any

// Examples documents a schema, its properties and any local definitions.
type Examples struct {
	Properties  PropertyExamples
	Definitions map[string]Examples
	Values      []any
}

// WithExamples sets the example values for this model.
func (m Model) WithExamples(values ...any) Model {
	m.examples.Values = values
	return m
}

// WithPropertyExamples sets examples for selected properties of this model.
func (m Model) WithPropertyExamples(props PropertyExamples) Model {
	m.examples.Properties = props
	return m
}

// Apply examples after the writer's projection. A renamed or omitted
// property must fail generation instead of silently losing documentation.
func (e Examples) apply(schema map[string]any, path string) error {
	if len(e.Values) > 0 {
		schema["examples"] = e.Values
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(e.Properties)) {
		prop, ok := properties[name].(map[string]any)
		if !ok {
			return errz.Errorf("unknown example property %q on %s", name, path)
		}
		if len(e.Properties[name]) == 0 {
			return errz.Errorf("empty examples for %s.%s", path, name)
		}
		prop["examples"] = e.Properties[name]
	}
	defs, _ := schema["$defs"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(e.Definitions)) {
		def, ok := defs[name].(map[string]any)
		if !ok {
			return errz.Errorf("unknown example definition %q on %s", name, path)
		}
		if err := e.Definitions[name].apply(def, path+"/$defs/"+name); err != nil {
			return err
		}
	}
	return nil
}
