package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/internal/outputschema"
)

func newJSONSchemaCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "jsonschema",
		Short: "Print global JSON Schemas",
		Long: `Print a global JSON Schema from this build of sq.
For the output of a specific command, append --jsonschema to that command.`,
		Args: cobra.NoArgs,
		Example: `  $ sq jsonschema error
  $ sq inspect @sakila.actor --jsonschema`,
	}
	markCommandGroup(cmd)
	return cmd
}

func newJSONSchemaErrorCmd(reg commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "error",
		Short: "Print the JSON Schema for structured errors",
		Long: `Print the schema for JSON errors written to stderr with --error.format=json.
Some failures, such as invalid flags, can occur before JSON error output is enabled.`,
		Args:    cobra.NoArgs,
		Example: `  $ sq jsonschema error > error.schema.json`,
		RunE:    func(cmd *cobra.Command, _ []string) error { return reg.write(cmd) },
	}
	addOptionFlag(cmd.Flags(), OptCompact)
	reg[cmd] = commandMetadata{global: true, contracts: func() []outputschema.Contract {
		return []outputschema.Contract{errorContract()}
	}}
	return cmd
}
