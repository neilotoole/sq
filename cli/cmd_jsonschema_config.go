package cli

import (
	"github.com/invopop/jsonschema"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/pprofile"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/datasize"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// Match the v-prefixed versions accepted by x/mod/semver, including v1 and v1.2.
// A prerelease or build suffix requires all three components.
const (
	versionNumber        = `(0|[1-9][0-9]*)`
	versionPreID         = `(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)`
	configVersionPattern = `^v` + versionNumber + `(\.` + versionNumber + `(\.` + versionNumber +
		`(-` + versionPreID + `(\.` + versionPreID + `)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?)?)?$`
	// The path portion of a source handle or group name. See source.ValidHandle.
	configPathPattern = `[A-Za-z][A-Za-z0-9_]*(/[A-Za-z][A-Za-z0-9_]*)*`
)

// configFileSchema describes the YAML on disk. The two editor documents have
// their own entry points in this same schema, so the definitions are public.
func configFileSchema() (*jsonschema.Schema, error) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	base := configOptionsSchema("Base options", "Default settings for sq. Sources can override applicable options.")
	for _, opt := range reg.Opts() {
		p := optionSchemaProperty(opt)
		if p.Type == "" {
			return nil, errz.Errorf("missing configuration schema type for %s (%T)", opt.Key(), opt)
		}
		prop := &jsonschema.Schema{Description: p.Description}
		if _, ok := opt.(datasize.Opt); ok {
			// YAML accepts a byte count (4096) or a size (4KB). Command output uses strings.
			prop.Extras = map[string]any{"type": []string{"string", "integer"}}
			prop.Minimum = "0"
		} else {
			prop.Type = p.Type
		}
		for _, v := range configOptionValues(opt) {
			prop.Enum = append(prop.Enum, v)
		}
		base.Properties.Set(opt.Key(), prop)
	}

	root := configObject("", "", "config.version")
	root.Definitions = jsonschema.Definitions{"Options": base}
	root.Definitions["Source"] = configSourceSchema(root.Definitions, reg.Opts())
	root.Properties.Set("config.version", &jsonschema.Schema{
		Description: "Configuration format version. sq manages this value automatically. Do not change it manually.",
		Type:        "string", Pattern: configVersionPattern,
	})
	root.Properties.Set("options", &jsonschema.Schema{Ref: "#/$defs/Options"})
	root.Properties.Set("collection", configCollectionSchema())
	return root, nil
}

func configObject(title, description string, required ...string) *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: title, Description: description, Type: "object", Properties: jsonschema.NewProperties(),
		Required: required, AdditionalProperties: jsonschema.FalseSchema,
	}
}

// An options block containing only commented-out settings is YAML null.
func configOptionsSchema(title, description string) *jsonschema.Schema {
	return &jsonschema.Schema{
		Title: title, Description: description, Extras: map[string]any{"type": []string{"object", "null"}},
		Properties: jsonschema.NewProperties(), AdditionalProperties: jsonschema.FalseSchema,
	}
}

func configCollectionSchema() *jsonschema.Schema {
	coll := configObject("Source collection", "Configured sources and the current source, group and scratch database.")
	coll.Properties.Set("active.source", &jsonschema.Schema{
		Type: "string", Pattern: `^(@` + configPathPattern + `)?$`,
		Description: "Handle of the active source, or an empty string when none is active.",
	})
	coll.Properties.Set("active.group", &jsonschema.Schema{
		Type: "string", Pattern: `^(/|` + configPathPattern + `)?$`,
		Description: "Selected group path. An empty string or / selects the root group.",
	})
	coll.Properties.Set("scratch", &jsonschema.Schema{
		Type: "string", Pattern: `^(@` + configPathPattern + `)?$`,
		Description: "Scratch database handle, or an empty string to use the default.",
	})
	coll.Properties.Set("sources", &jsonschema.Schema{
		Type: "array", Items: &jsonschema.Schema{Ref: "#/$defs/Source"},
		Description: "Data sources available to sq.",
	})
	return coll
}

func configSourceSchema(defs jsonschema.Definitions, opts []options.Opt) *jsonschema.Schema {
	src := configObject("Data source", "A source in sq.yml or the file opened by sq config edit @HANDLE.",
		"handle", "driver", "location")
	src.Properties.Set("handle", &jsonschema.Schema{
		Type: "string", Pattern: `^@` + configPathPattern + `$`,
		Description: "Unique source handle, such as @sales or @work/sales. Quote the handle in YAML.",
	})
	src.Properties.Set("driver", &jsonschema.Schema{
		Type: "string", MinLength: new(uint64(1)),
		Description: "Driver name, such as postgres, sqlite3, csv or a user-defined driver.",
	})
	src.Properties.Set("location", &jsonschema.Schema{
		Type: "string", Pattern: `\S`,
		Description: "Source file path or connection string. Secret placeholders are allowed.",
	})
	src.Properties.Set("catalog", &jsonschema.Schema{Type: "string", Description: "Default database catalog."})
	src.Properties.Set("schema", &jsonschema.Schema{Type: "string", Description: "Default database schema."})
	src.Properties.Set("options", &jsonschema.Schema{
		Description: "Overrides for this source. The driver determines which options apply.",
	})

	// Use the same scope and driver tags as sq config edit. User-defined
	// drivers and drivers without their own options get the common set.
	branch := src
	for _, group := range []struct {
		name    string
		drivers []drivertype.Type
	}{
		{"BigQueryOptions", []drivertype.Type{drivertype.BigQuery}},
		{"CSVOptions", []drivertype.Type{drivertype.CSV, drivertype.TSV}},
		{"CassandraOptions", []drivertype.Type{drivertype.Cassandra}},
		{"DatabricksOptions", []drivertype.Type{drivertype.Databricks}},
		{"MySQLOptions", []drivertype.Type{drivertype.MySQL}},
	} {
		driver := &jsonschema.Schema{Type: "string"}
		if len(group.drivers) == 1 {
			driver.Const = string(group.drivers[0])
		} else {
			for _, typ := range group.drivers {
				driver.Enum = append(driver.Enum, string(typ))
			}
		}
		branch.If = &jsonschema.Schema{Properties: jsonschema.NewProperties(), Required: []string{"driver"}}
		branch.If.Properties.Set("driver", driver)
		branch.Then = configSourceOptions(defs, group.name, group.drivers[0], opts)
		branch.Else = &jsonschema.Schema{}
		branch = branch.Else
	}
	branch.Properties = configSourceOptions(defs, "SourceOptions", drivertype.None, opts).Properties
	return src
}

func configSourceOptions(defs jsonschema.Definitions, name string, typ drivertype.Type,
	opts []options.Opt,
) *jsonschema.Schema {
	description := "Options common to all sources."
	if typ != drivertype.None {
		description = "Source options for the " + string(typ) + " driver."
		if typ == drivertype.CSV {
			description = "Source options for the csv and tsv drivers."
		}
	}
	s := configOptionsSchema("", description)
	for _, opt := range filterOptionsForSrc(typ, opts...) {
		s.Properties.Set(opt.Key(), &jsonschema.Schema{Ref: "#/$defs/Options/properties/" + opt.Key()})
	}
	defs[name] = s
	branch := &jsonschema.Schema{Properties: jsonschema.NewProperties()}
	branch.Properties.Set("options", &jsonschema.Schema{Ref: "#/$defs/" + name})
	return branch
}

// configOptionValues lists closed sets. A completion list that can also
// accept arbitrary input (such as a custom CSV delimiter) isn't an enum.
func configOptionValues(opt options.Opt) []string {
	// Keep the legacy "table" spelling wherever the format parser accepts it as "text".
	switch opt.Key() {
	case OptFormat.Key(), OptDiffDataFormat.Key():
		// Both settings accept every format on save. Individual commands
		// check which formats they can render when they run.
		return stringz.Strings(append(format.All(), format.MermaidERD, format.PNGERD, format.SVGERD, "table"))
	case OptErrorFormat.Key(), OptLogFormat.Key():
		return []string{"text", "json", "table"}
	case OptFormatDecimal.Key():
		return []string{"string", "number"}
	case OptThemeMode.Key():
		return []string{themeModeAuto, themeModeDark, themeModeLight}
	case mysql.OptTinyint1As.Key():
		return mysql.Tinyint1AsValues()
	case pprofile.OptMode.Key():
		return pprofile.Modes()
	case secret.OptSecretsStore.Key():
		return []string{flag.AddStoreInline, flag.AddStoreKeyring}
	default:
		return nil
	}
}
