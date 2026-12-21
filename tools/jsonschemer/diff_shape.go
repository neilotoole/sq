package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"math/big"
	"slices"

	validator "github.com/pb33f/jsonschema/v6"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// shape is the validation part of an sq output schema, expressed at the
// consumer's paths. The compiler has already resolved local references. Keep
// schema keywords separate from property names such as "description" in help.
type shape map[string]any

func outputShape(data []byte) (shape, error) {
	s, err := compileSchema(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	w := shapeWalker{active: make(map[*validator.Schema]string)}
	return w.walk(s, "$")
}

type shapeWalker struct {
	active map[*validator.Schema]string
	visits int
}

// Only ancestors are recursive. A shared definition reachable from two sibling
// fields must be compared at both paths, even if its public name has changed.
func (w *shapeWalker) walk(s *validator.Schema, path string) (shape, error) {
	if target, ok := w.active[s]; ok {
		return shape{"recursive": target}, nil
	}
	w.visits++
	if w.visits > 100000 || len(w.active) > 256 {
		return nil, errz.Errorf("schema expansion limit exceeded at %s", path)
	}
	w.active[s] = path
	defer delete(w.active, s)

	if s.DraftVersion != 2020 || s.DynamicRef != nil || s.Not != nil || s.If != nil ||
		s.Then != nil || s.Else != nil || s.PropertyNames != nil || len(s.PatternProperties) != 0 ||
		len(s.DependentRequired) != 0 || len(s.DependentSchemas) != 0 ||
		s.UnevaluatedProperties != nil || s.UnevaluatedItems != nil ||
		s.Contains != nil || len(s.PrefixItems) != 0 {
		return nil, errz.Errorf("unsupported comparison at %s (%s)", path, s.Location)
	}
	node := constraints(s)
	if len(s.Properties) != 0 {
		fields := map[string]shape{}
		for _, key := range slices.Sorted(maps.Keys(s.Properties)) {
			child, err := w.walk(s.Properties[key], fieldPath(path, key))
			if err != nil {
				return nil, err
			}
			fields[key] = child
		}
		node["properties"] = fields
	}
	if s.Items2020 != nil {
		item, err := w.walk(s.Items2020, path+"[]")
		if err != nil {
			return nil, err
		}
		if len(item) > 0 {
			node["items"] = item
		}
	}
	switch extra := s.AdditionalProperties.(type) {
	case bool:
		if !extra {
			node["additionalProperties"] = shape{"schema": false}
		}
	case *validator.Schema:
		value, err := w.walk(extra, path+"[*]")
		if err != nil {
			return nil, err
		}
		if len(value) > 0 {
			node["additionalProperties"] = value
		}
	}

	for key, alternatives := range map[string][]*validator.Schema{
		"oneOf": s.OneOf, "anyOf": s.AnyOf, "allOf": s.AllOf,
	} {
		if len(alternatives) == 0 {
			continue
		}
		var branches []shape
		for _, alt := range alternatives {
			branch, err := w.walk(alt, path)
			if err != nil {
				return nil, err
			}
			branches = append(branches, branch)
		}
		sortByJSON(branches)
		node[key] = branches
	}
	if s.Ref == nil {
		return node, nil
	}
	target, err := w.walk(s.Ref, path)
	if err != nil || len(node) == 0 || disallowed(target) {
		return target, err
	}
	// A sibling constraint applies at the same output path as the reference.
	// Keep additionalProperties scoped to its own set of declared properties.
	if (node["properties"] != nil && target["additionalProperties"] != nil) ||
		(node["additionalProperties"] != nil && target["properties"] != nil) {
		return nil, errz.Errorf("unsupported $ref comparison at %s: separate properties and additionalProperties", path)
	}
	for _, key := range slices.Sorted(maps.Keys(target)) {
		if v, ok := node[key]; ok && !bytes.Equal(canonical(v), canonical(target[key])) {
			return nil, errz.Errorf("unsupported $ref comparison at %s: conflicting %s constraints", path, key)
		}
		node[key] = target[key]
	}
	return node, nil
}

func constraints(s *validator.Schema) shape {
	node := shape{}
	if s.Bool != nil && !*s.Bool {
		node["schema"] = false
	}
	if s.Types != nil {
		node["type"] = s.Types.ToStrings()
	}
	if len(s.Required) > 0 {
		names := slices.Clone(s.Required)
		slices.Sort(names)
		node["required"] = names
	}
	if s.Const != nil {
		node["const"] = *s.Const
	}
	if s.Enum != nil {
		values := slices.Clone(s.Enum.Values)
		sortByJSON(values)
		node["enum"] = values
	}
	if s.Pattern != nil {
		node["pattern"] = s.Pattern.String()
	}
	if s.UniqueItems {
		node["uniqueItems"] = true
	}
	for key, n := range map[string]*int{
		"minItems": s.MinItems, "maxItems": s.MaxItems,
		"minLength": s.MinLength, "maxLength": s.MaxLength,
		"minProperties": s.MinProperties, "maxProperties": s.MaxProperties,
	} {
		if n != nil {
			node[key] = *n
		}
	}
	for key, n := range map[string]*big.Rat{
		"minimum": s.Minimum, "maximum": s.Maximum, "multipleOf": s.MultipleOf,
		"exclusiveMinimum": s.ExclusiveMinimum, "exclusiveMaximum": s.ExclusiveMaximum,
	} {
		if n != nil {
			precision, _ := n.FloatPrec()
			node[key] = json.Number(n.FloatString(precision))
		}
	}
	return node
}

func sortByJSON[T any](values []T) {
	slices.SortFunc(values, func(a, b T) int {
		return bytes.Compare(canonical(a), canonical(b))
	})
}

// Only acyclic values built from validated JSON reach this point.
func canonical(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}
