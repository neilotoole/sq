package schemagen

import (
	"encoding"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/invopop/jsonschema"
	orderedmap "github.com/pb33f/ordered-map/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// A Constraint describes a rule the Go type alone cannot express.
// Keep the rules as data so repeated uses of a model can be compared.
type Constraint struct {
	minItems      *uint64
	minProperties *uint64
	property      string
	minimum       json.Number
	pattern       string
	oneOfRequired []string
	enum          []any
	uniqueItems   bool
	required      bool
	omitted       bool
	nullable      bool
}

// WithConstraints sets the model's explicit validation rules.
func (m Model) WithConstraints(rules ...Constraint) Model {
	m.constraints = rules
	return m
}

// Minimum sets the inclusive lower bound of a numeric property.
func Minimum(property string, n int64) Constraint {
	return Constraint{property: property, minimum: json.Number(strconv.FormatInt(n, 10))}
}

// MinItems sets the minimum length of an array property.
func MinItems(property string, n uint64) Constraint {
	return Constraint{property: property, minItems: &n}
}

// MinProperties sets the minimum number of properties on the model itself.
func MinProperties(n uint64) Constraint {
	return Constraint{minProperties: &n}
}

// OneOfRequired requires exactly one of the named properties.
func OneOfRequired(properties ...string) Constraint {
	return Constraint{oneOfRequired: properties}
}

// Required makes a property mandatory even when its Go field has omitempty.
func Required(property string) Constraint {
	return Constraint{property: property, required: true}
}

// Omitted removes a string property that this response never emits.
func Omitted(property string) Constraint {
	return Constraint{property: property, omitted: true}
}

// OrNull allows null as well as the property's own type.
func OrNull(property string) Constraint {
	return Constraint{property: property, nullable: true}
}

// StringEnum restricts a property to the JSON strings emitted by values.
// This also covers Go values with custom JSON encodings.
// An empty property name applies the enum to a string model itself.
func StringEnum[T any](property string, values ...T) Constraint {
	c := Constraint{property: property, enum: make([]any, len(values))}
	for i, v := range values {
		c.enum[i] = v
	}
	return c
}

// StringEnumOrPattern accepts strings from values or matching pattern.
func StringEnumOrPattern(property, pattern string, values ...string) Constraint {
	c := StringEnum(property, values...)
	c.pattern = pattern
	return c
}

// UniqueStringItems restricts an array to distinct strings from values.
func UniqueStringItems(property string, values ...string) Constraint {
	c := StringEnum(property, values...)
	c.uniqueItems = true
	return c
}

func (m Model) constrain(s *jsonschema.Schema) error {
	if len(m.properties) != 0 {
		if s.Type != "object" || m.typ.Kind() != reflect.Map {
			return errz.Errorf("open properties require a map on %s", m.typ)
		}
		s.Properties = orderedmap.New[string, *jsonschema.Schema]()
		for key, p := range m.properties {
			s.Properties.Set(key, &jsonschema.Schema{Type: p.Type, Description: p.Description})
		}
	}
	for _, rule := range m.constraints {
		if rule.minProperties != nil {
			if s.Type != "object" {
				return errz.Errorf("expected object for minProperties on %s", m.typ)
			}
			s.MinProperties = rule.minProperties
			continue
		}
		if len(rule.oneOfRequired) != 0 {
			if s.Type != "object" || s.Properties == nil {
				return errz.Errorf("expected object for oneOf on %s", m.typ)
			}
			for _, property := range rule.oneOfRequired {
				if _, ok := s.Properties.Get(property); !ok {
					return errz.Errorf("unknown oneOf property %q on %s", property, m.typ)
				}
				s.OneOf = append(s.OneOf, &jsonschema.Schema{Required: []string{property}})
			}
			continue
		}
		p := s
		if rule.property != "" {
			if s.Properties == nil {
				return errz.Errorf("expected object for constraints on %s", m.typ)
			}
			var ok bool
			if p, ok = s.Properties.Get(rule.property); !ok {
				return errz.Errorf("unknown constraint property %q on %s", rule.property, m.typ)
			}
		}
		switch {
		case rule.required && rule.property != "":
			if !slices.Contains(s.Required, rule.property) {
				s.Required = append(s.Required, rule.property)
			}
		case rule.omitted && rule.property != "" && p.Ref == "" && p.Type == "string":
			s.Properties.Delete(rule.property)
			s.Required = slices.DeleteFunc(s.Required, func(key string) bool { return key == rule.property })
		case rule.nullable && rule.property != "" && p.Ref == "" && p.Type != "":
			// Schema.Type holds a single type.
			p.Extras = map[string]any{"type": []string{p.Type, "null"}}
			p.Type = ""
		case rule.minimum != "" && (p.Type == "integer" || p.Type == "number"):
			p.Minimum = rule.minimum
		case rule.minItems != nil && p.Type == "array":
			p.MinItems = rule.minItems
		case len(rule.enum) > 0:
			if err := m.constrainEnum(p, rule); err != nil {
				return err
			}
		default:
			return errz.Errorf("invalid constraint on %s.%s (%s)", m.typ, rule.property, p.Type)
		}
	}
	constrainOmittedFields(m.typ, s)
	return nil
}

func (m Model) constrainEnum(p *jsonschema.Schema, rule Constraint) error {
	values := make([]any, len(rule.enum))
	for i, value := range rule.enum {
		b, err := json.Marshal(value)
		if err != nil {
			return errz.Wrapf(err, "encode enum value for %s.%s", m.typ, rule.property)
		}
		if len(b) == 0 || b[0] != '"' {
			return errz.Errorf("expected a JSON string in enum for %s.%s", m.typ, rule.property)
		}
		values[i] = json.RawMessage(b)
	}
	switch {
	case rule.uniqueItems:
		if p.Type != "array" || p.Items == nil || p.Items.Type != "string" {
			return errz.Errorf("expected a string array for %s.%s", m.typ, rule.property)
		}
		p.UniqueItems = true
		p.Items.Enum = values
	case rule.pattern != "":
		p.Type = "string"
		p.AnyOf = []*jsonschema.Schema{{Type: "string", Enum: values}, {Type: "string", Pattern: rule.pattern}}
	default:
		p.Type = "string"
		p.Enum = values
	}
	return nil
}

// Infer constraints only when omitempty checks the value being serialized.
// Non-nil pointers and custom marshalers can still produce empty values.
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
		case f.Type.Kind() == reflect.Slice && p.Type == "array" && p.MinItems == nil:
			p.MinItems = new(uint64(1))
		case f.Type.Kind() == reflect.Map && p.Type == "object" && p.MinProperties == nil:
			p.MinProperties = new(uint64(1))
		}
	}
}
