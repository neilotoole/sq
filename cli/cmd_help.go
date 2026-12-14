package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

func newHelpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "help",
		Short:             "Show help",
		Long:              "Show help.",
		Hidden:            true,
		RunE:              execHelp,
		ValidArgsFunction: completeHelp,
	}

	return cmd
}

func completeHelp(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	topic, rest, err := cmd.Root().Find(args)
	if err != nil || len(rest) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	var candidates []string
	for _, child := range topic.Commands() {
		if child.IsAvailableCommand() && strings.HasPrefix(child.Name(), toComplete) {
			candidates = append(candidates, cobra.CompletionWithDesc(child.Name(), child.Short))
		}
	}
	return candidates, cobra.ShellCompDirectiveNoFileComp
}

func execHelp(cmd *cobra.Command, _ []string) error {
	return cmd.Root().Help()
}
