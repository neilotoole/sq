package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/libsq/source/location"
)

// logArgs returns a description of the command-line args for the
// "EXECUTE" log line that carries no secrets.
//
// It's the resolved command path plus the names of any flags, without
// operands or flag values: commands such as "sq add" and "sq config
// keyring create" take a location or a raw secret as an operand, and a
// flag value can be a secret too. A bare secret, such as an API token,
// can't be recognized for redaction, so these are omitted outright.
//
// The exception is the default command, which runs an SLQ query. Its
// operands are the query, which is useful for diagnosis, so they're
// logged, each passed through [location.Redact] in case a location was
// given by mistake.
//
// For shell completion ("sq __complete ..."), only the completion
// command and the command being completed are logged: the remaining
// args are partial input, such as a half-typed location.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func logArgs(rootCmd *cobra.Command, args []string) string {
	if len(args) == 0 {
		return ""
	}

	if args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd {
		words := []string{args[0]}
		if cmd, _, err := rootCmd.Find(args[1:]); err == nil && cmd != rootCmd {
			words = append(words, commandWords(cmd)...)
		}
		return strings.Join(words, " ")
	}

	cmd, rest, err := rootCmd.Find(args)
	if err != nil || cmd == nil || cmd == rootCmd {
		// The default (SLQ) command: args are the query and its flags.
		words := make([]string, len(args))
		for i, arg := range args {
			words[i] = location.Redact(arg)
		}
		return strings.Join(words, " ")
	}

	words := commandWords(cmd)
	for _, arg := range rest {
		if !strings.HasPrefix(arg, "-") {
			// An operand, or a flag's value given as a separate arg.
			continue
		}
		name, _, _ := strings.Cut(arg, "=")
		words = append(words, name)
	}
	return strings.Join(words, " ")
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
