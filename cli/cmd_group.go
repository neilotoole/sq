package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/config"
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

	err := lockUpdateConfig(cmd, func(cfg *config.Config) error {
		return cfg.Collection.SetActiveGroup(group)
	})
	if err != nil {
		return err
	}

	groupName := ru.Config.Collection.ActiveGroup()
	tree, err := ru.Config.Collection.Tree(groupName)
	if err != nil {
		return err
	}

	return ru.Writers.Source.Group(tree)
}
