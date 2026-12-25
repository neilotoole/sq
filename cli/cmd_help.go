package cli

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/libsq/core/errz"
)

var helpTopics = []string{"flags", "examples"}

func newHelpCmd(reg commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "help [COMMAND...]",
		Short: "Show help or describe commands as JSON",
		Long: `Show an overview of sq or help for a command. Use "sq help flags" for
query and global flags, "sq help examples" for more examples, or
"sq help --all" for the full reference. Add a command path to narrow
the results, as in "sq help inspect flags" or "sq help config set --all".

Use --json to discover all commands or to describe one command and its
subcommands. JSON help uses the installed command definitions without
reading configuration or contacting a source.`,
		Example: `  $ sq help inspect
  $ sq help inspect flags
  $ sq help inspect examples
  $ sq help config set --all
  $ sq help flags
  $ sq help examples
  $ sq help --all
  $ sq help --json
  $ sq help inspect --json
  $ sq help driver ls --json
  $ sq help --jsonschema`,
		ValidArgsFunction: completeHelpPath,
		Args: func(cmd *cobra.Command, args []string) error {
			if cmdFlagIsSetTrue(cmd, flag.JSONSchema) {
				_, err := discoveryHelpTarget(cmd, args)
				return err
			}
			_, err := textHelpTarget(cmd, args)
			return err
		},
		RunE: execHelp,
	}
	cmd.Flags().Bool(flag.HelpAll, false, "Show the full text reference")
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

// A trailing topic selects part of the text reference. JSON discovery
// always resolves the whole argument list as a command path.
func splitHelpTopic(args []string) (path []string, topic string) {
	if n := len(args); n > 0 && slices.Contains(helpTopics, args[n-1]) {
		return args[:n-1], args[n-1]
	}
	return args, ""
}

func textHelpTarget(cmd *cobra.Command, args []string) (*cobra.Command, error) {
	path, topic := splitHelpTopic(args)
	if topic != "" && cmdFlagIsSetTrue(cmd, flag.HelpAll) {
		return nil, errz.Errorf("--all is incompatible with the %q topic", topic)
	}
	return helpTarget(cmd.Root(), path, true)
}

func discoveryHelpTarget(cmd *cobra.Command, args []string) (*cobra.Command, error) {
	if cmdFlagIsSetTrue(cmd, flag.HelpAll) {
		return nil, errz.New("--all requires text help")
	}
	return helpTarget(cmd.Root(), args, false)
}

// Resolve every component explicitly. Cobra Find also accepts residual arguments.
// Only explicit text help can address a hidden command.
func helpTarget(root *cobra.Command, args []string, includeHidden bool) (*cobra.Command, error) {
	current := root
	for _, part := range args {
		var next *cobra.Command
		for _, child := range current.Commands() {
			if (includeHidden || !child.Hidden) && (child.Name() == part || child.HasAlias(part)) {
				next = child
				break
			}
		}
		if next == nil {
			return nil, errz.Errorf("unknown help topic %q", strings.Join(args, " "))
		}
		current = next
	}
	return current, nil
}

func completeHelpPath(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	target, err := helpTarget(cmd.Root(), args, false)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	if !cmdFlagIsSetTrue(cmd, flag.HelpAll) && !cmdFlagIsSetTrue(cmd, flag.JSON) &&
		!cmdFlagIsSetTrue(cmd, flag.JSONSchema) && cmd.Flag(OptFormat.Flag().Name).Value.String() != "json" {
		for _, topic := range helpTopics {
			if strings.HasPrefix(topic, toComplete) && (topic != "examples" || hasHelpExamples(target)) {
				names = append(names, topic)
			}
		}
	}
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
	target, err := textHelpTarget(cmd, args)
	if err != nil {
		return err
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
	opts, err := discoveryOptions(cmd)
	if err != nil {
		return err
	}
	if !wantsJSONHelp(cmd) {
		return execHelp(cmd, cmd.Flags().Args())
	}
	if cmdFlagChanged(cmd, OptFormat.Flag().Name) {
		fm := OptFormat.Get(opts)
		if fm == format.Text {
			if cmdFlagIsSetTrue(cmd, flag.JSON) {
				return errz.New("--json is incompatible with --format text")
			}
			return execHelp(cmd, cmd.Flags().Args())
		}
		if fm != format.JSON {
			return errz.New("help supports --format text or json")
		}
	}
	target, err := discoveryHelpTarget(cmd, cmd.Flags().Args())
	if err != nil {
		return err
	}
	inventory, err := reg.inventory(target)
	if err != nil {
		return err
	}
	out, pr, err := schemaOutput(cmd, cmd.OutOrStdout())
	if err != nil {
		return err
	}
	return writeDiscoveryJSON(out, pr, inventory)
}
