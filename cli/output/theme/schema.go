package theme

import (
	"encoding/json"

	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// SchemaFile is the name of the theme JSON Schema file in the repo's
// themes dir.
const SchemaFile = "theme.schema.json"

// Schema returns the JSON Schema for theme files, generated from the
// element registry. It's strict: it describes a valid theme for this
// version of sq. The runtime loader accepts more (see the validation rules
// in ParseFile), so a theme written for a newer sq still loads.
func Schema() ([]byte, error) {
	keys := make([]string, 0, len(allKeys()))
	for _, k := range allKeys() {
		keys = append(keys, k.String())
	}

	ref := func(def string) map[string]any { return map[string]any{"$ref": "#/$defs/" + def} }

	schema := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"title":                "sq color theme",
		"description":          "A color theme for sq (https://sq.io). Generated from sq's element registry; don't edit.",
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"title": map[string]any{
				"type":        "string",
				"description": "The theme's display name, such as \"Tokyo Night\". Omitted means the file name.",
			},
			"description": map[string]any{"type": "string", "description": "What the theme looks like."},
			"url": map[string]any{
				"type": "string", "format": "uri",
				"description": "Where the theme or its palette comes from.",
			},
			"extends": map[string]any{
				"type": "string", "pattern": nameRegex.String(),
				"description": "The parent theme. Omitted means default.",
			},
			"styles": ref("styles"),
			"dark":   ref("section"),
			"light":  ref("section"),
		},
		"$defs": map[string]any{
			"section": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           map[string]any{"styles": ref("styles")},
			},
			"styles": map[string]any{
				"type":                 "object",
				"propertyNames":        map[string]any{"enum": keys},
				"additionalProperties": ref("style"),
			},
			"style": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"fg": ref("color"),
					"bg": ref("color"),
					"attrs": map[string]any{
						"type":        "array",
						"uniqueItems": true,
						"items":       map[string]any{"enum": colorz.AttrNames()},
					},
				},
			},
			"color": map[string]any{
				"oneOf": []any{
					map[string]any{"enum": colorz.ColorNames()},
					map[string]any{"type": "integer", "minimum": 16, "maximum": 255},
					map[string]any{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$"},
				},
			},
		},
	}

	b, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, errz.Err(err)
	}
	return append(b, '\n'), nil
}
