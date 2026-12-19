package outputschema

import (
	"maps"
	"slices"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// PropertyExamples maps JSON property names to sample values.
type PropertyExamples map[string][]any

// WithExamples sets the example values for this model.
func (m Model) WithExamples(values ...any) Model {
	m.examples = values
	return m
}

// WithPropertyExamples sets examples for selected properties of this model.
func (m Model) WithPropertyExamples(props PropertyExamples) Model {
	m.propertyExamples = props
	return m
}

// Apply examples after the writer's projection. A renamed or omitted
// property must fail generation instead of silently losing documentation.
func (m Model) applyExamples(schema map[string]any) error {
	if len(m.examples) > 0 {
		schema["examples"] = m.examples
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(m.propertyExamples)) {
		prop, ok := properties[name].(map[string]any)
		if !ok {
			return errz.Errorf("unknown example property %q on %s", name, m.typ)
		}
		if len(m.propertyExamples[name]) == 0 {
			return errz.Errorf("empty examples for %s.%s", m.typ, name)
		}
		prop["examples"] = m.propertyExamples[name]
	}
	return nil
}
