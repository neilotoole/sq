package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func newHelpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "help [command]",
		Short:             "Show help",
		Long:              "Show help for sq or a command, such as sq help config keyring.",
		Hidden:            true,
		RunE:              execHelp,
		ValidArgsFunction: completeHelp,
	}

	return cmd
}

func completeHelp(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	topic, err := findHelpTopic(cmd.Root(), args)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	var candidates []string
	for _, child := range topic.Commands() {
		if !child.IsAvailableCommand() && child != cmd {
			continue
		}
		for _, name := range append([]string{child.Name()}, child.Aliases...) {
			if strings.HasPrefix(name, toComplete) {
				candidates = append(candidates, cobra.CompletionWithDesc(name, child.Short))
			}
		}
	}
	return candidates, cobra.ShellCompDirectiveNoFileComp
}

func execHelp(cmd *cobra.Command, args []string) error {
	topic, err := findHelpTopic(cmd.Root(), args)
	if err != nil {
		return err
	}

	topic.SetContext(cmd.Context())
	topic.InitDefaultHelpFlag()
	topic.InitDefaultVersionFlag()
	return errz.Err(topic.Help())
}

func findHelpTopic(root *cobra.Command, args []string) (*cobra.Command, error) {
	topic, rest, err := root.Find(args)
	if err != nil || len(rest) != 0 {
		return nil, errz.Errorf("unknown help topic %q", strings.Join(args, " "))
	}
	return topic, nil
}
