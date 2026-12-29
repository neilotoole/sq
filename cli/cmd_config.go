package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
)

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Args:  cobra.NoArgs,
		Short: "Manage config",
		Long:  `View and edit config.`,
		Example: `  # Print config location
  $ sq config location

  # Show base config
  $ sq config ls

  # Show base config including unset and default values.
  $ sq config ls -v

  # Show base config in maximum detail (YAML format)
  $ sq config ls -yv

  # Get base value of an option
  $ sq config get format

  # Get source-specific value of an option
  $ sq config get --src @sakila/pg conn.max-open

  # Set base option value
  $ sq config set format json

  # Set source-specific option value
  $ sq config set --src @sakila/pg conn.max-open 50

  # Help for an option
  $ sq config set format --help

  # Edit base config in $EDITOR
  $ sq config edit

  # Edit config for source in $EDITOR
  $ sq config edit @sakila/pg

  # Delete option (reset to default value)
  $ sq config set -D log.level`,
	}

	markCommandGroup(cmd)
	return cmd
}

func newConfigLocationCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "location",
		Short: "Print config location",
		Long:  "Print config location. Use --verbose for more detail.",
		Args:  cobra.ExactArgs(0),
		RunE:  execConfigLocation,
		Example: `  # Print config location
  $ sq config location
  /Users/neilotoole/.config/sq

  # Print location, also show origin (flag, env, default)
  $ sq config location -v
  /Users/neilotoole/.config/sq
  Origin: env`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	schemas.add(cmd, configLocationContracts, nil)
	return cmd
}

func execConfigLocation(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())
	path := ru.ConfigStore.Location()
	var origin config.Origin
	if store, ok := ru.ConfigStore.(*yamlstore.Store); ok {
		origin = store.PathOrigin
	}

	return ru.Writers.Config.Location(path, origin)
}

// configOptions returns the options for config get and ls. With --src,
// inherit only base options that apply to the source's driver.
func configOptions(cmd *cobra.Command) (*options.Registry, output.ConfigOptions, error) {
	ru := run.FromContext(cmd.Context())
	if !cmdFlagChanged(cmd, flag.ConfigSrc) {
		return ru.OptionsRegistry, output.ConfigOptions{Values: ru.Config.Options}, nil
	}

	handle, err := cmd.Flags().GetString(flag.ConfigSrc)
	if err != nil {
		return nil, output.ConfigOptions{}, errz.Err(err)
	}
	src, err := ru.Config.Collection.Get(handle)
	if err != nil {
		return nil, output.ConfigOptions{}, err
	}

	opts := filterOptionsForSrc(src.Type(), ru.OptionsRegistry.Opts()...)
	reg := &options.Registry{}
	reg.Add(opts...)

	base := options.Options{}
	for _, opt := range opts {
		if v, ok := ru.Config.Options[opt.Key()]; ok {
			base[opt.Key()] = v
		}
	}

	local := src.Options
	if local == nil {
		local = options.Options{}
	}
	return reg, output.ConfigOptions{Values: options.Merge(base, local), Source: local}, nil
}
