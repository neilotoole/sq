package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
)

func newDriverCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "driver",
		Short: "Manage drivers",
		Long:  "Manage drivers.",

		Example: `  # List drivers
  $ sq driver ls`,
	}

	markCommandGroup(cmd)
	return cmd
}

func newDriverListCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List installed drivers",
		Long: `List installed drivers.

Use --verbose to show more driver details in text output.`,
		Args: cobra.NoArgs,
		RunE: execDriverList,
		Example: `  # Show the JSON Schema for the list of drivers.
  $ sq driver ls --jsonschema`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	schemas.add(cmd, driverListContracts, nil)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	addOptionFlag(cmd.Flags(), OptCompact)

	return cmd
}

func execDriverList(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())
	drvrs := ru.DriverRegistry.DriversMetadata()
	return ru.Writers.Metadata.DriverMetadata(drvrs)
}
