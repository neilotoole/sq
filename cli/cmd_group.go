package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/source"
)

func newGroupCommand(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:               "group [GROUP]",
		RunE:              execGroup,
		Args:              cobra.MatchAll(cobra.MaximumNArgs(1), validateGroupArg),
		ValidArgsFunction: completeGroup(1),
		Short:             "Get or set active group",
		Long: `Get or set active group. If no argument provided, get the active group.
Otherwise, set GROUP as the active group. An error is returned if GROUP does
not exist.

Use 'sq ls -g' to list groups.`,
		Example: `  # Get active group ("dev" in this case).
  $ sq group
  dev

  # Set "prod" as active group
  $ sq group prod
  prod

  # Reset to the root group
  $ sq group /
  /`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	schemas.add(cmd, groupContracts, nil)
	return cmd
}

func validateGroupArg(_ *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return source.ValidGroup(strings.TrimSpace(args[0]))
}

func execGroup(cmd *cobra.Command, args []string) error {
	ru := run.FromContext(cmd.Context())

	if len(args) == 0 {
		// Get the active group
		groupName := ru.Config.Collection.ActiveGroup()
		tree, err := ru.Config.Collection.Tree(groupName)
		if err != nil {
			return err
		}

		return ru.Writers.Source.Group(tree)
	}

	group := strings.TrimSpace(args[0])

	if group == "/" {
		group = ""
	}

	if err := setActiveGroup(cmd, group); err != nil {
		return err
	}

	groupName := ru.Config.Collection.ActiveGroup()
	tree, err := ru.Config.Collection.Tree(groupName)
	if err != nil {
		return err
	}

	return ru.Writers.Source.Group(tree)
}

// setActiveGroup sets group as the active group, and saves config. It holds
// the config lock while it reloads, changes and saves config, but not while
// the caller writes output, which can be slow: --expand can resolve secrets.
// It replaces ru.Config with config reloaded under the lock, so the caller
// must read ru.Config only after it returns.
func setActiveGroup(cmd *cobra.Command, group string) error {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	// This reloads ru.Config, so read it only after the lock is acquired.
	unlock, err := lockReloadConfig(cmd)
	if err != nil {
		return err
	}
	defer unlock()

	if err = ru.Config.Collection.SetActiveGroup(group); err != nil {
		return err
	}

	return ru.ConfigStore.Save(ctx, ru.Config)
}
