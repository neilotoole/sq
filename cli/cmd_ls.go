package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source"
)

func newListCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ls [GROUP]",
		Short: "List sources and groups",
		Long: `List data sources for active group. If GROUP is specified, list for only that group.
If --group is set, list groups instead of sources.

The source list includes all descendants of the group: direct children, and also
any further descendants.
`,
		Args:              cobra.MatchAll(cobra.MaximumNArgs(1), validateListArg),
		ValidArgsFunction: completeGroup(1),
		RunE:              execList,
		Example: `  # List sources in active group
  $ sq ls

  # List sources in the "prod" group
  $ sq ls prod

  # List sources in the root group (will list all sources)
  $ sq ls /

  # List groups (all) instead of sources
  $ sq ls -g

  # Print verbose group details
  $ sq ls -gv

  # List subgroups in "prod" group
  $ sq ls -g prod`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	cmd.Flags().BoolP(flag.ListGroup, flag.ListGroupShort, false, flag.ListGroupUsage)

	schemas.add(cmd, listContracts, listSchemaMode)
	schemas.describe(cmd, nil, modeMetadata{}, modeMetadata{name: flag.ListGroup, flag: flag.ListGroup})
	return cmd
}

func listGroupMode(cmd *cobra.Command) bool {
	return cmdFlagIsSetTrue(cmd, flag.ListGroup)
}

func listSchemaMode(cmd *cobra.Command, _ []string) (string, error) {
	if listGroupMode(cmd) {
		return flag.ListGroup, nil
	}
	return "", nil
}

func validateListArg(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	if !listGroupMode(cmd) {
		return validateGroupArg(cmd, args)
	}
	if err := source.ValidGroup(args[0]); err != nil {
		return errz.Wrapf(err, "invalid value for --%s", flag.ListGroup)
	}
	return nil
}

func execList(cmd *cobra.Command, args []string) error {
	ru := run.FromContext(cmd.Context())
	coll := ru.Config.Collection

	if listGroupMode(cmd) {
		fromGroup := source.RootGroup
		if len(args) == 1 {
			fromGroup = args[0]
		}
		tree, err := coll.Tree(fromGroup)
		if err != nil {
			return err
		}

		return ru.Writers.Source.Groups(tree)
	}

	// We're listing sources, not groups.

	if len(args) == 1 {
		// We want to list the sources in a group. To do this, we
		// (temporarily) set the active group, and then continue below.
		// $ sq ls prod
		if err := coll.SetActiveGroup(args[0]); err != nil {
			return err
		}
	}

	return ru.Writers.Source.Collection(coll)
}
