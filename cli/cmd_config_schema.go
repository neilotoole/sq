package cli

import (
	"strings"

	"github.com/invopop/jsonschema"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/datasize"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
)

const verboseOptionRef = "#/$defs/VerboseOption"

func configLocationContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title: "sq config location --json", Description: "Location and origin of the configuration directory.",
		Root: schemagen.RootOf[jsonw.ConfigInfo]().WithExamples(exampleConfigLocation()),
	}}
}

func configGetContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title:       "sq config get conn.max-open --json",
		Description: "One configuration value, or its details in verbose output.",
		Generate:    configGetSchema,
		Examples:    configGetExamples(),
	}}
}

func configListContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title:       "sq config ls --json",
		Description: "Configured values, or details including defaults and unset options in verbose output.",
		Generate:    configListSchema,
		Examples:    configListExamples(),
	}}
}

func configGetSchemaMode(cmd *cobra.Command, args []string) (string, error) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	opt := reg.Get(args[0])
	if opt == nil {
		return "", errz.Errorf("invalid option key: %s", args[0])
	}
	if cmdFlagChanged(cmd, flag.ConfigSrc) && !opt.HasTag(options.TagSource) {
		return "", errz.Errorf("option %s does not apply to sources", opt.Key())
	}
	return "", validateConfigSchemaSource(cmd)
}

func configListSchemaMode(cmd *cobra.Command, _ []string) (string, error) {
	return "", validateConfigSchemaSource(cmd)
}

func validateConfigSchemaSource(cmd *cobra.Command) error {
	if !cmdFlagChanged(cmd, flag.ConfigSrc) {
		return nil
	}
	handle, err := cmd.Flags().GetString(flag.ConfigSrc)
	if err != nil {
		return errz.Err(err)
	}
	handle = "@" + strings.TrimPrefix(strings.TrimSpace(handle), "@")
	return errz.Wrapf(source.ValidHandle(handle), "invalid --%s handle", flag.ConfigSrc)
}

func configGetSchema() (*jsonschema.Schema, error) {
	ordinary := configValuesSchema("The selected option and its value. The value is null when unset.")
	ordinary.MinProperties, ordinary.MaxProperties = new(uint64(1)), new(uint64(1))
	return &jsonschema.Schema{
		Type:        "object",
		AnyOf:       []*jsonschema.Schema{ordinary, {Ref: verboseOptionRef}},
		Definitions: jsonschema.Definitions{"VerboseOption": verboseOptionSchema()},
	}, nil
}

func configListSchema() (*jsonschema.Schema, error) {
	return &jsonschema.Schema{
		Type: "object",
		AnyOf: []*jsonschema.Schema{
			configValuesSchema("Explicitly configured values, including applicable inherited values for a source."),
			{
				Type:                 "object",
				Description:          "Options and their details in verbose output.",
				AdditionalProperties: &jsonschema.Schema{Ref: verboseOptionRef},
			},
		},
		Definitions: jsonschema.Definitions{"VerboseOption": verboseOptionSchema()},
	}, nil
}

func configValuesSchema(description string) *jsonschema.Schema {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	props := jsonschema.NewProperties()
	for _, opt := range reg.VisibleOpts(nil) {
		p := optionSchemaProperty(opt)
		s := &jsonschema.Schema{Description: p.Description}
		if p.Type != "" {
			s.Extras = map[string]any{"type": []string{p.Type, "null"}}
		}
		props.Set(opt.Key(), s)
	}
	return &jsonschema.Schema{Type: "object", Description: description, Properties: props}
}

// optionSchemaProperty describes the JSON encoding of a registered option value.
func optionSchemaProperty(opt options.Opt) schemagen.Property {
	p := schemagen.Property{Description: opt.Usage()}
	switch opt.(type) {
	case options.Bool:
		p.Type = "boolean"
	case options.Int:
		p.Type = "integer"
	case options.String, options.Duration, format.Opt, datasize.Opt, LogLevelOpt:
		p.Type = "string"
	}
	return p
}

func verboseOptionSchema() *jsonschema.Schema {
	props := jsonschema.NewProperties()
	props.Set("key", &jsonschema.Schema{Type: "string", Description: "The option's configuration key."})
	props.Set("usage", &jsonschema.Schema{Type: "string", Description: "A short description of the option."})
	props.Set("type", &jsonschema.Schema{Type: "string", Description: "The Go type of the option's default value."})
	props.Set("is_set", &jsonschema.Schema{
		Type:        "boolean",
		Description: "Whether the option is explicitly set in the selected configuration.",
	})
	props.Set("default_value", &jsonschema.Schema{Description: "The option's built-in default value."})
	props.Set("value", &jsonschema.Schema{Description: "The current value, using the default when unset."})
	props.Set("source", &jsonschema.Schema{
		Type:        "string",
		Description: "Where the value comes from when inspecting a source's configuration.",
		Enum:        []any{"source", "base", "default"},
	})
	props.Set("help", &jsonschema.Schema{Type: "string", Description: "Detailed help for the option."})
	return &jsonschema.Schema{
		Type:                 "object",
		Description:          "A configuration option with its value, default and help.",
		Properties:           props,
		Required:             []string{"key", "usage", "type", "is_set", "default_value", "value", "help"},
		AdditionalProperties: jsonschema.FalseSchema,
	}
}
