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
	w := shapeWalker{active: make(map[*validator.Schema]*shapeVisit)}
	return w.walk(s, "$")
}

type shapeWalker struct {
	active map[*validator.Schema]*shapeVisit
	visits int
}

type shapeVisit struct {
	referrer        *shapeVisit // References and branches at the same output path.
	path            string
	recursiveTarget bool
}

func (w *shapeWalker) walk(s *validator.Schema, path string) (shape, error) {
	return w.walkRef(s, path, nil)
}

// Only ancestors are recursive. A shared definition reachable from two sibling
// fields must be compared at both paths, even if its public name has changed.
func (w *shapeWalker) walkRef(s *validator.Schema, path string, referrer *shapeVisit) (shape, error) {
	if target, ok := w.active[s]; ok {
		// Recursion repeats the target's rules and skips any references or
		// alternatives that led to it. Don't flatten across that boundary.
		for v := target.referrer; v != nil; v = v.referrer {
			v.recursiveTarget = true
		}
		return shape{"recursive": target.path}, nil
	}
	w.visits++
	if w.visits > 100000 || len(w.active) > 256 {
		return nil, errz.Errorf("schema expansion limit exceeded at %s", path)
	}
	visit := &shapeVisit{path: path, referrer: referrer}
	w.active[s] = visit
	defer delete(w.active, s)

	if s.DraftVersion != 2020 || s.DynamicRef != nil || s.RecursiveRef != nil ||
		s.Not != nil ||
		len(s.PatternProperties) != 0 ||
		len(s.Dependencies) != 0 || len(s.DependentRequired) != 0 || len(s.DependentSchemas) != 0 ||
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
	if s.PropertyNames != nil {
		names, err := w.walk(s.PropertyNames, path+propertyNamesPath)
		if err != nil {
			return nil, err
		}
		if len(names) > 0 {
			node["propertyNames"] = names
		}
	}
	if err := w.walkConditional(s, visit, node); err != nil {
		return nil, err
	}

	for _, group := range []struct {
		key          string
		alternatives []*validator.Schema
	}{
		{"oneOf", s.OneOf}, {"anyOf", s.AnyOf}, {"allOf", s.AllOf},
	} {
		if len(group.alternatives) == 0 {
			continue
		}
		var branches []shape
		for _, alt := range group.alternatives {
			branch, err := w.walkRef(alt, path, visit)
			if err != nil {
				return nil, err
			}
			// A path alone can't distinguish repeating this branch from
			// repeating the entire schema containing the alternatives.
			if visit.recursiveTarget {
				return nil, errz.Errorf("unsupported comparison at %s: recursive target inside %s", path, group.key)
			}
			branches = append(branches, branch)
		}
		sortByJSON(branches)
		node[group.key] = branches
	}
	if s.Ref == nil {
		return node, nil
	}
	target, err := w.walkRef(s.Ref, path, visit)
	if err != nil || len(node) == 0 || disallowed(target) {
		return target, err
	}
	if visit.recursiveTarget {
		return nil, errz.Errorf("unsupported $ref comparison at %s: recursive target with sibling constraints", path)
	}
	return mergeReference(path, node, target)
}

const conditionalKey = "conditional"

// Keep the keywords together so merging $ref siblings cannot pair a
// predicate from one schema with a branch from a different schema.
func (w *shapeWalker) walkConditional(s *validator.Schema, visit *shapeVisit, node shape) error {
	if s.If == nil || (s.Then == nil && s.Else == nil) {
		return nil
	}
	conditional := shape{}
	for _, part := range []struct {
		schema *validator.Schema
		key    string
	}{{s.If, "if"}, {s.Then, "then"}, {s.Else, "else"}} {
		if part.schema == nil {
			continue
		}
		path := branchPath(visit.path, part.key)
		branch, err := w.walkRef(part.schema, path, visit)
		if err != nil {
			return err
		}
		if visit.recursiveTarget {
			return errz.Errorf("unsupported comparison at %s: recursive target inside %s", visit.path, part.key)
		}
		if part.key == "if" || len(branch) > 0 {
			conditional[part.key] = branch
		}
	}
	if conditional["then"] != nil || conditional["else"] != nil {
		node[conditionalKey] = conditional
	}
	return nil
}

func mergeReference(path string, node, target shape) (shape, error) {
	// A sibling constraint applies at the same output path as the reference.
	// Keep additionalProperties scoped to its own set of declared properties.
	if (node["properties"] != nil && target["additionalProperties"] != nil) ||
		(node["additionalProperties"] != nil && target["properties"] != nil) {
		return nil, errz.Errorf("unsupported $ref comparison at %s: separate properties and additionalProperties", path)
	}
	for _, key := range slices.Sorted(maps.Keys(target)) {
		v, ok := node[key]
		if ok && key == "required" {
			names := slices.Concat(v.([]string), target[key].([]string))
			slices.Sort(names)
			node[key] = slices.Compact(names)
			continue
		}
		if ok && !bytes.Equal(canonical(v), canonical(target[key])) {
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
