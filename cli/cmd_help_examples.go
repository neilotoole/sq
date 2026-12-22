package cli

import (
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/flag"
)

// Use a small illustrative inventory. Never recurse into live help during reflection.
func exampleHelp() helpInventory {
	return helpInventory{JSONSchema: buildinfo.JSONSchemaFor("rev1"), Commands: map[string]helpCommand{
		"driver ls": {
			Name: "ls", Path: []string{"driver", "ls"}, Parent: "driver", Subcommands: []string{},
			Usage: "sq driver ls", Summary: "List installed drivers", Runnable: true,
			Flags: map[string]helpFlag{
				"jsonschema": {
					Type: "boolean", Summary: flag.JSONSchemaUsage,
					Default: false, NoOptDefault: "true",
				},
				"json": {Short: "j", Type: "boolean", Summary: "Output JSON", Default: false, NoOptDefault: "true"},
			},
			Modes: map[string]helpMode{
				"default": {JSONSchema: "https://sq.io/jsonschema/rev1/cmd/driver/driver-ls.schema.json"},
			},
		},
	}}
}
