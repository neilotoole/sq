package cli

// Use a small illustrative inventory. Never recurse into live help during reflection.
func exampleHelp() helpInventory {
	return helpInventory{Commands: map[string]helpCommand{
		"driver ls": {
			Name: "ls", Path: []string{"driver", "ls"}, Parent: "driver", Subcommands: []string{},
			Usage: "sq driver ls", Summary: "List installed drivers", Runnable: true,
			Flags: map[string]helpFlag{
				"json": {Short: "j", Type: "boolean", Summary: "Output JSON", Default: false, NoOptDefault: "true"},
			},
			Modes: map[string]helpMode{
				"default": {JSONSchema: "https://sq.io/jsonschema/rev1/cmd/driver/driver-ls.schema.json"},
			},
		},
	}}
}
