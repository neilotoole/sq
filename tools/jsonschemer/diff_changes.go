package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

type fieldChange struct {
	path, change, before, after string
}

const propertyNamesPath = "[propertyNames]"

var pathIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func fieldPath(parent, key string) string {
	if !pathIdentifier.MatchString(key) {
		return parent + "[" + string(canonical(key)) + "]"
	}
	if parent == "$" {
		return key
	}
	return parent + "." + key
}

func branchPath(parent, keyword string) string {
	return parent + "[" + keyword + "]"
}

func unionKeys[T any](left, right map[string]T) []string {
	keys := slices.AppendSeq(slices.Collect(maps.Keys(left)), maps.Keys(right))
	slices.Sort(keys)
	return slices.Compact(keys)
}

// Compare explicit constraints at one output path, then follow object members,
// array items, dictionary values and property names. Summarize an added object
// once at its root.
func compareShapes(path string, a, b shape) []fieldChange {
	var changes []fieldChange
	for _, key := range unionKeys(a, b) {
		switch key {
		case "properties", "required":
			continue
		case conditionalKey:
			left, _ := a[key].(shape)
			right, _ := b[key].(shape)
			changes = append(changes, compareConditionals(path, left, right)...)
			continue
		case "enum":
			before, _ := a[key].([]any)
			after, _ := b[key].([]any)
			if len(before) > 0 && len(after) > 0 {
				changes = append(changes, enumChanges(path, before, after)...)
				continue
			}
		case "items", "additionalProperties", "propertyNames":
			left, _ := a[key].(shape)
			right, _ := b[key].(shape)
			var suffix string
			switch key {
			case "items":
				suffix = "[]"
			case "additionalProperties":
				suffix = "[*]"
			case "propertyNames":
				suffix = propertyNamesPath
			}
			if disallowed(left) || disallowed(right) {
				if left["schema"] != right["schema"] {
					changes = append(changes, fieldChange{path, key, describeShape(left), describeShape(right)})
				}
				continue
			}
			changes = append(changes, compareShapes(path+suffix, left, right)...)
			continue
		}
		if before, after := ruleValue(a, key), ruleValue(b, key); before != after {
			changes = append(changes, fieldChange{path, key, before, after})
		}
	}
	return append(changes, compareFields(path, a, b)...)
}

func compareConditionals(path string, a, b shape) []fieldChange {
	if a == nil || b == nil {
		return []fieldChange{{path, "Conditional", conditionalValue(a), conditionalValue(b)}}
	}
	var changes []fieldChange
	for _, key := range []string{"if", "then", "else"} {
		left, _ := a[key].(shape)
		right, _ := b[key].(shape)
		changes = append(changes, compareShapes(branchPath(path, key), left, right)...)
	}
	return changes
}

func conditionalValue(s shape) string {
	switch {
	case s == nil:
		return "absent"
	case s["then"] == nil:
		return "if/else"
	case s["else"] == nil:
		return "if/then"
	default:
		return "if/then/else"
	}
}

func compareFields(path string, a, b shape) []fieldChange {
	left, _ := a["properties"].(map[string]shape)
	right, _ := b["properties"].(map[string]shape)
	reqA, _ := a["required"].([]string)
	reqB, _ := b["required"].([]string)
	keys := append(unionKeys(left, right), reqA...)
	keys = append(keys, reqB...)
	slices.Sort(keys)
	var changes []fieldChange
	for _, key := range slices.Compact(keys) {
		p := fieldPath(path, key)
		old, was := left[key]
		next, now := right[key]
		wasRequired, isRequired := slices.Contains(reqA, key), slices.Contains(reqB, key)
		switch {
		case !was && now:
			extra, _ := a["additionalProperties"].(shape)
			if disallowed(extra) {
				changes = append(changes, fieldChange{p, "Field added", "not allowed", fieldValue(next, isRequired)})
				continue
			}
			changes = append(changes, fieldChange{
				p, "Field declared", mapValue(extra, wasRequired), fieldValue(next, isRequired),
			})
			rules := declarationRules(next, extra)
			changes = append(changes, declarationConstraints(p, extra, rules)...)
		case was && !now:
			extra, _ := b["additionalProperties"].(shape)
			if disallowed(extra) {
				changes = append(changes, fieldChange{p, "Field removed", fieldValue(old, wasRequired), "not allowed"})
				continue
			}
			changes = append(changes, fieldChange{
				p, "Field declaration removed", fieldValue(old, wasRequired), mapValue(extra, isRequired),
			})
			rules := declarationRules(old, extra)
			changes = append(changes, declarationConstraints(p, rules, extra)...)
		default:
			if wasRequired != isRequired {
				changes = append(changes, fieldChange{p, "Presence", presence(wasRequired), presence(isRequired)})
			}
			if was {
				changes = append(changes, compareShapes(p, old, next)...)
			}
		}
	}
	return changes
}

func mapValue(s shape, required bool) string {
	value := fieldValue(s, required)
	if len(s) > 0 {
		value += " (dictionary value)"
	}
	return value
}

// With no inherited rules, show bounds and enums on the field itself. Keep
// new containers on one row and avoid repeating an untyped field's full JSON.
func declarationRules(field, extra shape) shape {
	if len(extra) > 0 {
		return field
	}
	if field["type"] == nil {
		return nil
	}
	rules := maps.Clone(field)
	for _, key := range []string{"properties", "required", "additionalProperties", "propertyNames", "items"} {
		delete(rules, key)
	}
	return rules
}

// The declaration row already describes presence and type. Compare the other
// rules inherited from the dictionary at the specific key, including subfields.
func declarationConstraints(path string, before, after shape) []fieldChange {
	return slices.DeleteFunc(compareShapes(path, before, after), func(c fieldChange) bool {
		return c.path == path && c.change == "type"
	})
}

func presence(required bool) string {
	if required {
		return "required"
	}
	return "optional"
}

func fieldValue(s shape, required bool) string {
	if len(s) == 0 {
		return presence(required) + ", any value"
	}
	return presence(required) + " " + describeShape(s)
}

func disallowed(s shape) bool {
	allowed, ok := s["schema"].(bool)
	return ok && !allowed
}

func describeShape(s shape) string {
	if disallowed(s) {
		return "not allowed"
	}
	if _, ok := s["type"]; ok {
		return ruleValue(s, "type")
	}
	if len(s) == 0 {
		return "any value"
	}
	if conditional, ok := s[conditionalKey].(shape); ok {
		return conditionalValue(conditional) + " schema"
	}
	return string(canonical(s))
}

func ruleValue(s shape, key string) string {
	v, ok := s[key]
	if !ok {
		return "unspecified"
	}
	if key == "type" {
		return strings.Join(v.([]string), " or ")
	}
	return string(canonical(v))
}

func enumChanges(path string, before, after []any) []fieldChange {
	values := func(list []any) map[string]bool {
		set := map[string]bool{}
		for _, v := range list {
			set[string(canonical(v))] = true
		}
		return set
	}
	left, right := values(before), values(after)
	var changes []fieldChange
	for _, value := range unionKeys(left, right) {
		switch {
		case !left[value]:
			changes = append(changes, fieldChange{path, "Enum value added", "absent", value})
		case !right[value]:
			changes = append(changes, fieldChange{path, "Enum value removed", value, "absent"})
		}
	}
	return changes
}
