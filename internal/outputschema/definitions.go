package outputschema

import (
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Model describes an output type and the definitions it references.
type Model struct {
	typ               reflect.Type
	propertyExamples  PropertyExamples
	name, description string
	children          []Model
	constraints       []Constraint
	examples          []any
}

// RootOf declares an inline root. Only models used under $defs need public names.
func RootOf[T any](children ...Model) Model {
	return Model{typ: reflect.TypeFor[T](), children: children}
}

// ModelOf declares a named definition. It can also serve as a contract root.
func ModelOf[T any](name, description string, children ...Model) Model {
	return Model{typ: reflect.TypeFor[T](), name: name, description: description, children: children}
}

// A registry belongs to one schema. Separate commands can use the same
// definition name for different types.
type definitionRegistry map[reflect.Type]Model

func (c Contract) definitions() (definitionRegistry, error) {
	reg := definitionRegistry{}
	for _, child := range c.Root.children {
		if err := child.register(reg); err != nil {
			return nil, err
		}
	}
	if err := reg.validate(); err != nil {
		return nil, err
	}
	return reg, nil
}

func (m Model) register(reg definitionRegistry) error {
	if prev, ok := reg[m.typ]; ok {
		if !reflect.DeepEqual(prev, m) {
			return errz.Errorf("conflicting models for %s", m.typ)
		}
		return nil
	}
	reg[m.typ] = m
	for _, child := range m.children {
		if err := child.register(reg); err != nil {
			return err
		}
	}
	return nil
}

var definitionName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// Check the whole registry before reflection. Invopop reuses an existing
// definition on a name match, which could silently conflate two types.
func (reg definitionRegistry) validate() error {
	names := make(map[string]reflect.Type, len(reg))
	for t, def := range reg {
		if !definitionName.MatchString(def.name) {
			return errz.Errorf("invalid definition name %q for %s: use PascalCase", def.name, t)
		}
		if strings.TrimSpace(def.description) == "" {
			return errz.Errorf("missing description for definition %s (%s)", def.name, t)
		}
		if prev, ok := names[def.name]; ok {
			return errz.Errorf("duplicate definition name %q for %s and %s", def.name, prev, t)
		}
		names[def.name] = t
	}
	return nil
}

func (reg definitionRegistry) warnUnused(used map[string]bool, warnings io.Writer) {
	var unused []string
	for _, def := range reg {
		if !used[def.name] {
			unused = append(unused, def.name)
		}
	}
	slices.Sort(unused)
	for _, name := range unused {
		fmt.Fprintf(warnings, "unused JSON Schema definition: %s\n", name)
	}
}
