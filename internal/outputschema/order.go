package outputschema

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	orderedmap "github.com/pb33f/ordered-map/v2"
)

// Unknown keywords sort alphabetically just before the local definitions.
var keywordOrder = strings.Fields(`
    $schema $id $anchor $dynamicAnchor $vocabulary
    title description $comment examples deprecated readOnly writeOnly default
    $ref $dynamicRef type const enum allOf anyOf oneOf not if then else
    exclusiveMaximum maximum exclusiveMinimum minimum multipleOf
    pattern format maxLength minLength contentEncoding contentMediaType contentSchema
    maxItems minItems uniqueItems contains maxContains minContains prefixItems items unevaluatedItems
    required maxProperties minProperties propertyNames properties patternProperties
    additionalProperties unevaluatedProperties dependentRequired dependentSchemas
`)

func keywordRank(key string) int {
	if key == "$defs" {
		return len(keywordOrder) + 1
	}
	if i := slices.Index(keywordOrder, key); i >= 0 {
		return i
	}
	return len(keywordOrder)
}

// orderSchema descends only through schema-valued keywords. Property names and
// literal objects (including examples, defaults and enums) are data.
func orderSchema(value any) any {
	doc, ok := value.(map[string]any)
	if !ok {
		return value // Boolean schema.
	}
	keys := slices.Sorted(maps.Keys(doc))
	slices.SortStableFunc(keys, func(a, b string) int {
		return cmp.Compare(keywordRank(a), keywordRank(b))
	})
	out := orderedmap.New[string, any](orderedmap.WithDisableHTMLEscape[string, any]())
	for _, key := range keys {
		v := doc[key]
		switch key {
		case "properties", "patternProperties", "$defs", "dependentSchemas":
			// encoding/json sorts the names in the map.
			children := v.(map[string]any)
			for name, sub := range children {
				children[name] = orderSchema(sub)
			}
		case "items", "contains", "additionalProperties", "unevaluatedProperties", "unevaluatedItems",
			"not", "if", "then", "else", "propertyNames", "contentSchema":
			v = orderSchema(v)
		case "allOf", "anyOf", "oneOf", "prefixItems":
			children := v.([]any)
			for i, sub := range children {
				children[i] = orderSchema(sub)
			}
		case "required":
			slices.SortFunc(v.([]any), func(a, b any) int {
				return strings.Compare(a.(string), b.(string))
			})
		}
		out.Set(key, v)
	}
	return out
}
