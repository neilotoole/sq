package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
)

func newConfigListCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ls [--src @HANDLE]",
		Short: "List config options",
		Long: `List explicitly set config options. Use -v to include unset options
and defaults.

With --src, include base values that apply to the source unless the
source overrides them. Use -v to see where each value comes from
(source, base or default).`,
		Args: cobra.NoArgs,
		RunE: execConfigList,
		Example: `  # Show base config
  $ sq config ls

  # Also show defaults and unset options
  $ sq config ls -v

  # Show all config in YAML
  $ sq config ls -yv

  # Show config for source
  $ sq config ls --src @sakila/pg

  # Show where each value comes from
  $ sq config ls --src @sakila/pg -v

  # Show config for active source
  $ sq config ls --src @active`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	addOptionFlag(cmd.Flags(), OptCompact)

	cmd.Flags().String(flag.ConfigSrc, "", flag.ConfigSrcUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.ConfigSrc, completeHandleFlag(true)))
	schemas.add(cmd, configListContracts, configListSchemaMode)

	return cmd
}

func execConfigList(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())

	reg, o, err := configOptions(cmd)
	if err != nil {
		return err
	}

	return ru.Writers.Config.Options(reg, o)
}
