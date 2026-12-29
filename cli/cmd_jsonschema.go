package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/schemagen"
)

func newJSONSchemaCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "jsonschema",
		Short: "Print global JSON Schemas",
		Long: `Print a global JSON Schema from this build of sq.
For the output of a specific command, append --jsonschema to that command.`,
		Args: cobra.NoArgs,
		Example: `  $ sq jsonschema config
  $ sq jsonschema error
  $ sq jsonschema theme
  $ sq inspect @sakila.actor --jsonschema`,
	}
	markCommandGroup(cmd)
	return cmd
}

func newJSONSchemaConfigCmd(reg commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Print the JSON Schema for sq.yml and sq config edit",
		Long: `Print the schema for sq.yml. The Options and Source definitions describe
the files opened by sq config edit and sq config edit @HANDLE, respectively.
This command works offline and does not read your configuration.`,
		Example: `  $ sq jsonschema config -M > config.schema.json`,
	}
	return globalSchemaCmd(reg, cmd, configFileContract)
}

func newJSONSchemaErrorCmd(reg commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "error",
		Short: "Print the JSON Schema for structured errors",
		Long: `Print the schema for JSON errors written to stderr with --error.format=json.
Some failures, such as invalid flags, can occur before JSON error output is enabled.`,
		Example: `  $ sq jsonschema error > error.schema.json`,
	}
	return globalSchemaCmd(reg, cmd, errorContract)
}

func newJSONSchemaThemeCmd(reg commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "theme",
		Short: "Print the JSON Schema for color theme files",
		Long: `Print the schema for YAML color theme files. Save it in the configuration
directory, one level above themes/.

For editor suggestions, put this line at the top of your theme file.
  # $schema: ../theme.schema.json`,
		Example: `  $ sq jsonschema theme -M > theme.schema.json`,
	}
	return globalSchemaCmd(reg, cmd, themeContract)
}

func globalSchemaCmd(reg commandRegistry, cmd *cobra.Command, contract func() schemagen.Contract) *cobra.Command {
	cmd.Args = cobra.NoArgs
	cmd.RunE = func(cmd *cobra.Command, _ []string) error { return reg.write(cmd) }
	addOptionFlag(cmd.Flags(), OptCompact)
	reg[cmd] = commandMetadata{global: true, contracts: func() []schemagen.Contract {
		return []schemagen.Contract{contract()}
	}}
	return cmd
}
