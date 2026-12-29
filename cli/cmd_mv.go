package cli

import (
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
)

func newMoveCmd(registry commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mv OLD NEW",
		Short: "Move/rename sources and groups",
		Long: `Move/rename sources and groups.

The mv command works analogously to the UNIX "mv" command, where
source handles are files, and groups are directories.`,
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeMove,
		RunE:              execMove,
		Example: `  # Rename a source
  $ sq mv @sakila_postgres @sakila_pg
  @sakila_pg

  # Move a source into a group (same as renaming)
  $ sq mv @sakila_pg @sakila/pg
  @sakila/pg

  # Move a source into a group, keep current name
  $ sq mv @sakila/pg prod
  @prod/pg

  # Rename the group "production" to "prod". This will rename
  # any sources already in that group.
  $ sq mv production prod`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	registry.add(cmd, moveContracts, moveMode)
	registry.describe(cmd, []helpArgument{
		{
			Name: "old", Description: "Source or group to move.", Required: true,
			Forms: []argumentForm{
				{Name: moveSource, Syntax: "@HANDLE", Description: "Rename a source or move it to a group."},
				{Name: moveGroup, Syntax: "GROUP", Description: "Rename a group and its descendants."},
			},
		},
		{Name: "new", Description: "Destination group, or a new handle when moving a source.", Required: true},
	}, modeMetadata{name: moveSource, argument: moveSource}, modeMetadata{name: moveGroup, argument: moveGroup})
	return cmd
}

const (
	moveSource = "source"
	moveGroup  = "group"
)

// The first argument selects the result type. Moving a handle into a
// group still returns the source, just like renaming the handle.
func moveMode(_ *cobra.Command, args []string) (string, error) {
	old, dest := args[0], args[1]
	var mode string
	switch {
	case source.IsValidHandle(old) && source.IsValidHandle(dest):
		return moveSource, source.ValidNewHandle(dest)
	case source.IsValidHandle(old) && source.IsValidGroup(dest):
		mode = moveSource
	case source.IsValidGroup(old) && source.IsValidGroup(dest):
		if old == source.RootGroup || old == "" {
			return "", errz.New("cannot rename root group")
		}
		mode = moveGroup
	default:
		return "", diagnoseMoveArgs(old, dest)
	}

	if mode == moveSource && old == source.ActiveHandle {
		// The source's name, and thus the resulting handle, isn't known
		// without loading the configuration. RenameSource validates it.
		return mode, nil
	}

	// Report the resulting handle for a source. For a group move, only
	// the destination prefix is known without loading the configuration.
	if dest != source.RootGroup && dest != "" {
		if mode == moveSource {
			dest += "/" + lastHandlePart(old)
		}
		return mode, source.ValidNewHandle("@" + dest)
	}
	if mode == moveSource && strings.Contains(old, "/") {
		return mode, source.ValidNewHandle("@" + lastHandlePart(old))
	}
	return mode, nil
}

func execMove(cmd *cobra.Command, args []string) error {
	mode, err := moveMode(cmd, args)
	if err != nil {
		return err
	}
	if mode == moveGroup {
		return execMoveRenameGroup(cmd, args[0], args[1])
	}
	if source.IsValidHandle(args[1]) {
		return execMoveRenameHandle(cmd, args[0], args[1])
	}
	return execMoveHandleToGroup(cmd, args[0], args[1])
}

// diagnoseMoveArgs returns a specific error for an mv invocation
// that did not match any valid form. It surfaces the underlying
// ValidHandle/ValidGroup reason (illegal character, missing '@',
// etc.) for the first offending argument, falling back to the
// remaining disallowed combination — moving a group to a handle —
// when both arguments individually parse.
func diagnoseMoveArgs(oldRef, newRef string) error {
	if err := validateMoveArg(oldRef); err != nil {
		return errz.Wrap(err, "first arg")
	}
	if err := validateMoveArg(newRef); err != nil {
		return errz.Wrap(err, "second arg")
	}
	// Both args individually parse as a handle or group; the only
	// remaining invalid combination is moving a group into a handle,
	// which has no meaning (a group can only be moved to another group).
	return errz.Errorf(
		"cannot move group %q to handle %q: a group can only be renamed or moved to another group",
		oldRef, newRef,
	)
}

// validateMoveArg returns the most specific validation error for arg,
// routed by the leading '@': args starting with '@' are validated as
// handles; otherwise as groups. The routing matches the user's
// apparent intent so the resulting message blames the right kind.
func validateMoveArg(arg string) error {
	if strings.HasPrefix(arg, "@") {
		return source.ValidHandle(arg)
	}
	return source.ValidGroup(arg)
}

// execMoveRenameGroup renames a group.
//
//	$ sq mv production prod
//	prod
func execMoveRenameGroup(cmd *cobra.Command, oldGroup, newGroup string) error {
	ru := run.FromContext(cmd.Context())
	err := lockUpdateConfig(cmd, func(cfg *config.Config) error {
		if _, err := cfg.Collection.RenameGroup(oldGroup, newGroup); err != nil {
			return err
		}
		_, err := source.VerifyIntegrity(cfg.Collection)
		return err
	})
	if err != nil {
		return err
	}

	tree, err := ru.Config.Collection.Tree(newGroup)
	if err != nil {
		return err
	}

	return ru.Writers.Source.Group(tree)
}

// execMoveHandleToGroup moves a source to a group.
//
//	$ sq mv @sakiladb prod
//	@prod/sakiladb
//
//	$ sq mv @prod/sakiladb /
//	@sakiladb
func execMoveHandleToGroup(cmd *cobra.Command, oldHandle, newGroup string) error {
	return moveSrc(cmd, oldHandle, func(coll *source.Collection, handle string) (*source.Source, error) {
		return coll.MoveHandleToGroup(handle, newGroup)
	})
}

// execMoveRenameHandle renames a handle.
//
//	$ sq mv @sakila_db @sakiladb
//	$ sq mv @sakiladb @sakila/db
func execMoveRenameHandle(cmd *cobra.Command, oldHandle, newHandle string) error {
	return moveSrc(cmd, oldHandle, func(coll *source.Collection, handle string) (*source.Source, error) {
		return coll.RenameSource(handle, newHandle)
	})
}

// moveSrc calls move to change the handle of the source oldHandle, saves
// config and prints the moved source. The handle passed to move is the
// source's own handle, even if oldHandle is "@active".
func moveSrc(cmd *cobra.Command, oldHandle string,
	move func(coll *source.Collection, handle string) (*source.Source, error),
) error {
	var oldSrc, newSrc *source.Source
	err := lockUpdateConfig(cmd, func(cfg *config.Config) error {
		src, err := cfg.Collection.Get(oldHandle)
		if err != nil {
			return err
		}

		// Make a clone, because the original may get modified.
		oldSrc = src.Clone()
		if newSrc, err = move(cfg.Collection, oldSrc.Handle); err != nil {
			return err
		}

		_, err = source.VerifyIntegrity(cfg.Collection)
		return err
	})
	if err != nil {
		return err
	}

	ru := run.FromContext(cmd.Context())
	return ru.Writers.Source.Moved(ru.Config.Collection, oldSrc, newSrc)
}

// completeMove is a completionFunc for the "mv" command.
// Example invocations:
//
//	$ sq mv @old_handle @new_handle				# Rename handle
//	$ sq mv @prod/old_handle @dev/old_handle	# Rename handle in group
//	$ sq mv @prod/old_handle /					# Move handle to root group
//	$ sq mv @prod/old_handle dev				# Move handle to group
//	$ sq mv prod dev							# Rename group
func completeMove(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	switch len(args) {
	case 0:
		// No args yet, so first arg could be a handle or group.
		return completeHandleOrGroup(cmd, args, toComplete)
	case 1:
		// Continue below.
	default:
		// Maximum two values (the 2nd arg is in toComplete), so it's an error.
		return nil, cobra.ShellCompDirectiveError
	}

	// We're processing the 2nd cmd arg.
	// Note that the 2nd cmd arg value is found in toComplete, not args[1].
	arg0 := args[0]

	if !source.IsValidHandle(arg0) && !source.IsValidGroup(arg0) {
		// arg0 is not valid.
		return nil, cobra.ShellCompDirectiveError
	}

	var items []string
	groups, _ := completeGroup(0)(cmd, args, toComplete)
	slices.Sort(groups)

	switch {
	case toComplete == "":
		switch {
		case source.IsValidHandle(arg0):
			// If arg0 is a handle, the 2nd arg can be either
			// a handle or group.
			items = []string{"@"}
			items = append(items, groups...)
			return items, cobra.ShellCompDirectiveNoFileComp

			// return completeHandleOrGroup(cmd, args, toComplete)
		case source.IsValidGroup(arg0):
			// If arg0 is a group, the 2nd arg can only be a group.
			return completeGroup(0)(cmd, args, toComplete)
		default:
			// Shouldn't be possible.
			return nil, cobra.ShellCompDirectiveError
		}
	case toComplete == "/":
		// If toComplete is "/" (root), then it's a move to root.
		//
		//  $ sq mv @prod/db /
		//  @db
		//
		//  $ sq mv prod /
		//  /
		//
		// No need to offer any other possibilities.
		return []string{}, cobra.ShellCompDirectiveNoFileComp
	case toComplete[0] == '@':
		// If toComplete is a handle, then the arg0 must be a handle.
		if !source.IsValidHandle(arg0) {
			return nil, cobra.ShellCompDirectiveError
		}

		// Get rid of the "/" root group
		items = groups[1:]
		items = stringz.PrefixSlice(items, "@")
		items = stringz.SuffixSlice(items, "/")
		h := lastHandlePart(arg0)
		count := len(items)
		for i := range count {
			// Also offer the group plus the original name.
			items = append(items, items[i]+h)
		}

		items = lo.Without(items, args[0])
		items = lo.Reject(items, func(item string, _ int) bool {
			return !strings.HasPrefix(item, toComplete)
		})
		return items, cobra.ShellCompDirectiveNoFileComp
	default:
		// toComplete must be a group. Continue below.
	}

	// toComplete must be a group.
	if !source.IsValidGroup(strings.TrimSuffix(toComplete, "/")) {
		return nil, cobra.ShellCompDirectiveError
	}

	items = append(items, groups...)
	items = lo.Reject(items, func(item string, _ int) bool {
		return !strings.HasPrefix(item, toComplete)
	})
	items, _ = lo.Difference(items, args)
	items = lo.Uniq(items)
	slices.Sort(items)

	return items, cobra.ShellCompDirectiveNoFileComp
}

// lastHandlePart returns the part of the handle after
// the final (if any slash), with the @ prefix trimmed.
// The h arg must be a valid handle.
func lastHandlePart(h string) string {
	h = strings.TrimPrefix(h, "@")
	i := strings.LastIndex(h, "/")
	if i != -1 {
		h = h[i+1:]
	}

	return h
}
