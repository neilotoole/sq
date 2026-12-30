package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
)

func newConfigGetCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get OPTION",
		Short: "Show config option",
		Long: `Show the value of a config option. Use -v to see its default.

With --src, the source inherits the base value unless it sets its own.
Use -v to see where the value comes from (source, base or default).`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeOptKey,
		RunE:              execConfigGet,
		Example: `  # Show individual base option
  $ sq config get conn.max-open

  # Show more detail, in YAML
  $ sq config get conn.max-open -yv

  # Show the value for a source and where it comes from
  $ sq config get --src @sakila/pg conn.max-open -v`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	addOptionFlag(cmd.Flags(), OptCompact)

	cmd.Flags().String(flag.ConfigSrc, "", flag.ConfigSrcUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.ConfigSrc, completeHandleFlag(true)))
	schemas.add(cmd, configGetContracts, configGetSchemaMode)

	return cmd
}

func execConfigGet(cmd *cobra.Command, args []string) error {
	ru := run.FromContext(cmd.Context())

	reg, o, err := configOptions(cmd)
	if err != nil {
		return err
	}

	opt := reg.Get(args[0])
	if opt == nil {
		return errz.Errorf("invalid option key: %s", args[0])
	}

	return ru.Writers.Config.Opt(o, opt)
}
