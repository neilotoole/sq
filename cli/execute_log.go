package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

// logCommand returns the command that args invoke, for the "EXECUTE" log
// line, such as "add" or "config keyring create". It returns only names
// from sq's command tree, never an operand or a flag: commands such as
// "sq add" and "sq config keyring create" take a location or a raw secret
// as an operand, flag values such as "--arg" and "--argjson" values can be secrets, and a
// bare secret, such as an API token, can't be recognized for redaction.
// Determining which args are flags, values or operands before cobra
// parses them is error-prone, so none of them are logged.
//
// Args that don't start with a known command run an SLQ query; for them,
// logCommand returns "slq". For shell completion ("sq __complete ..."),
// it returns the completion command and the command being completed.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func logCommand(rootCmd *cobra.Command, args []string) string {
	if len(args) == 0 {
		return "slq"
	}

	switch args[0] {
	case cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		words := []string{args[0]}
		// The last arg is the word being completed, which may be incomplete,
		// so it doesn't name the command.
		if len(args) < 2 {
			return args[0]
		}
		if cmd, err := findCommand(rootCmd, args[1:len(args)-1]); err == nil && cmd != nil && cmd != rootCmd {
			words = append(words, commandWords(cmd)...)
		}
		return strings.Join(words, " ")
	}

	cmd, err := findCommand(rootCmd, args)
	if err != nil || cmd == nil || cmd == rootCmd {
		return "slq"
	}
	return strings.Join(commandWords(cmd), " ")
}

// commandWords returns cmd's path below the root command, for example
// ["config", "keyring", "create"].
func commandWords(cmd *cobra.Command) []string {
	words := strings.Fields(cmd.CommandPath())
	if len(words) > 0 {
		words = words[1:]
	}
	return words
}
