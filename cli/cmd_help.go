package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/core/errz"
)

func newHelpCmd(reg commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "help [COMMAND...]",
		Short: "Show help or describe commands as JSON",
		Long: `Show help for a command. Use --json to discover all commands or to describe
one command and its subcommands. JSON help uses the installed command definitions
without reading configuration or contacting a source.`,
		Example: `  $ sq help --json
  $ sq help inspect --json
  $ sq help driver ls --json
  $ sq help --jsonschema`,
		ValidArgsFunction: completeHelpPath,
		Args: func(cmd *cobra.Command, args []string) error {
			_, err := helpTarget(cmd.Root(), args)
			if err != nil && !cmdFlagIsSetTrue(cmd, flag.JSONSchema) {
				return errz.Errorf("unknown help topic %q", strings.Join(args, " "))
			}
			return err
		},
		RunE: execHelp,
	}
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptFormat)
	setFlagSupportedValues(cmd, OptFormat.Flag().Name, format.Text.String(), format.JSON.String())
	setFlagDescription(cmd, OptFormat.Flag().Name, "Use json for the command inventory or text for command help.")
	addOptionFlag(cmd.Flags(), OptCompact)
	reg.add(cmd, helpContracts, nil)
	reg.describe(cmd, []helpArgument{{
		Name: "command", Description: "Command path, with one argument per level.", Repeated: true,
	}})
	return cmd
}

// Resolve every component explicitly. Cobra Find also accepts residual arguments.
func helpTarget(root *cobra.Command, args []string) (*cobra.Command, error) {
	current := root
	for _, part := range args {
		var next *cobra.Command
		for _, child := range current.Commands() {
			if !child.Hidden && (child.Name() == part || child.HasAlias(part)) {
				next = child
				break
			}
		}
		if next == nil {
			return nil, errz.Errorf("unknown command %q for %q", part, current.CommandPath())
		}
		current = next
	}
	return current, nil
}

func completeHelpPath(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	target, err := helpTarget(cmd.Root(), args)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, c := range target.Commands() {
		if c.Hidden {
			continue
		}
		for _, name := range append([]string{c.Name()}, c.Aliases...) {
			if strings.HasPrefix(name, toComplete) {
				names = append(names, cobra.CompletionWithDesc(name, c.Short))
			}
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

func execHelp(cmd *cobra.Command, args []string) error {
	target, err := helpTarget(cmd.Root(), args)
	if err != nil {
		return errz.Errorf("unknown help topic %q", strings.Join(args, " "))
	}
	target.SetContext(cmd.Context())
	target.InitDefaultHelpFlag()
	target.InitDefaultVersionFlag()
	return errz.Err(target.Help())
}

func wantsJSONHelp(cmd *cobra.Command) bool {
	return cmdFlagIsSetTrue(cmd, flag.JSON) || cmdFlagChanged(cmd, OptFormat.Flag().Name)
}

func (reg commandRegistry) writeHelp(cmd *cobra.Command) error {
	if cmdFlagIsSetTrue(cmd, flag.Help) {
		return errz.Err(cmd.Help())
	}
	if _, err := discoveryOptions(cmd); err != nil {
		return err
	}
	if !wantsJSONHelp(cmd) {
		return execHelp(cmd, cmd.Flags().Args())
	}
	if cmdFlagChanged(cmd, OptFormat.Flag().Name) {
		switch cmd.Flag(OptFormat.Flag().Name).Value.String() {
		case "text":
			if cmdFlagIsSetTrue(cmd, flag.JSON) {
				return errz.New("--json is incompatible with --format text")
			}
			return execHelp(cmd, cmd.Flags().Args())
		case "json":
		default:
			return errz.New("help supports --format text or json")
		}
	}
	target, err := helpTarget(cmd.Root(), cmd.Flags().Args())
	if err != nil {
		return err
	}
	inventory, err := reg.inventory(target)
	if err != nil {
		return err
	}
	out, pr := schemaOutput(cmd, cmd.OutOrStdout())
	return jsonw.WriteJSON(out, pr, inventory)
}
