package theme

import (
	"github.com/invopop/jsonschema"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

// Schema describes a valid theme for this version of sq. The loader also accepts
// partially valid themes, so a theme written for a newer sq can still load.
func Schema() (*jsonschema.Schema, error) {
	keys := make([]any, 0, len(allKeys()))
	for _, k := range allKeys() {
		keys = append(keys, k.String())
	}
	enum := func(names []string) *jsonschema.Schema {
		values := make([]any, len(names))
		for i, name := range names {
			values[i] = name
		}
		return &jsonschema.Schema{Type: "string", Enum: values}
	}
	object := func() *jsonschema.Schema {
		return &jsonschema.Schema{
			Type: "object", Properties: jsonschema.NewProperties(),
			AdditionalProperties: jsonschema.FalseSchema,
		}
	}
	ref := func(name string) *jsonschema.Schema {
		return &jsonschema.Schema{Ref: "#/$defs/" + name}
	}

	root := object()
	root.Properties.Set("title", &jsonschema.Schema{
		Type:        "string",
		Description: "Display name. Defaults to the file name.",
	})
	root.Properties.Set("description", &jsonschema.Schema{
		Type:        "string",
		Description: "What the theme looks like.",
	})
	root.Properties.Set("url", &jsonschema.Schema{
		Type: "string", Format: "uri",
		Description: "Where the theme or its palette comes from.",
	})
	root.Properties.Set("extends", &jsonschema.Schema{
		Type: "string", Pattern: nameRegex.String(),
		Description: "Parent theme. Defaults to the built-in default theme.",
	})
	root.Properties.Set("styles", ref("styles"))
	root.Properties.Set("dark", ref("section"))
	root.Properties.Set("light", ref("section"))

	section := object()
	section.Description = "Style overrides for one terminal background."
	section.Properties.Set("styles", ref("styles"))
	style := object()
	style.Description = "Foreground color, background color and text attributes for one element."
	style.Properties.Set("fg", ref("color"))
	style.Properties.Set("bg", ref("color"))
	style.Properties.Set("attrs", &jsonschema.Schema{
		Type: "array", UniqueItems: true,
		Items: enum(colorz.AttrNames()),
	})

	root.Definitions = jsonschema.Definitions{
		"section":    section,
		"elementKey": {Type: "string", Enum: keys, Description: "An element name from the theme registry."},
		"styles": {
			Type: "object", Description: "Styles by element name.",
			PropertyNames: ref("elementKey"), AdditionalProperties: ref("style"),
		},
		"style": style,
		"color": {
			Description: "A terminal color name, palette index from 16 to 255, or quoted RGB hex color.",
			OneOf: []*jsonschema.Schema{
				enum(colorz.ColorNames()),
				{Type: "integer", Minimum: "16", Maximum: "255"},
				{Type: "string", Pattern: "^#[0-9a-fA-F]{6}$"},
			},
		},
	}
	return root, nil
}
