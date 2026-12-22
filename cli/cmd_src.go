package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/source"
)

func newSrcCommand(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:  "src [@HANDLE]",
		RunE: execSrc,
		Example: `  # Get active data source
  $ sq src

  # Set @my1 as active data source
  $ sq src @my1`,
		Args:              cobra.MatchAll(cobra.MaximumNArgs(1), validateSourceArg),
		ValidArgsFunction: completeHandle(1, false),
		Short:             "Get or set active data source",
		Long: `Get or set active data source. If no argument provided, get the active data
source. Otherwise, set @HANDLE as the active data source.`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	schemas.add(cmd, srcContracts, nil)
	return cmd
}

func validateSourceArg(_ *cobra.Command, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return nil
	}
	return source.ValidHandle(args[0])
}

func execSrc(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	if len(args) == 0 {
		// Get the active data source.
		src := ru.Config.Collection.Active()
		return ru.Writers.Source.Source(ru.Config.Collection, src)
	}

	src, err := setActiveSource(cmd, args[0])
	if err != nil {
		return err
	}

	return ru.Writers.Source.Source(ru.Config.Collection, src)
}

// setActiveSource sets handle as the active source, and saves config. It
// holds the config lock while it reloads, changes and saves config, but not
// while the caller writes output, which can be slow: --expand can resolve
// secrets. It replaces ru.Config with config reloaded under the lock, so the
// caller must read ru.Config only after it returns.
func setActiveSource(cmd *cobra.Command, handle string) (*source.Source, error) {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	// This reloads ru.Config, so read it only after the lock is acquired.
	unlock, err := lockReloadConfig(cmd)
	if err != nil {
		return nil, err
	}
	defer unlock()

	src, err := ru.Config.Collection.SetActive(handle, false)
	if err != nil {
		return nil, err
	}

	if err = ru.ConfigStore.Save(ctx, ru.Config); err != nil {
		return nil, err
	}

	return src, nil
}
