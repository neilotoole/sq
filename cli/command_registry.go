package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// Each tree has its own registrations. Building a command installs the flag,
// but only a schema request or catalog lookup builds the models and examples.
type commandRegistry map[*cobra.Command]commandMetadata

type commandMetadata struct {
	contracts  func() []schemagen.Contract
	selectMode func(*cobra.Command, []string) (string, error)
	arguments  []helpArgument
	modes      []modeMetadata
	global     bool // The command retrieves a global schema instead of describing its own output.
}

func (s commandRegistry) add(cmd *cobra.Command, contracts func() []schemagen.Contract,
	selectMode func(*cobra.Command, []string) (string, error),
) {
	cmd.Flags().Bool(flag.JSONSchema, false, flag.JSONSchemaUsage)
	setFlagDescription(cmd, flag.JSONSchema, "Implies JSON output. Checks syntax and selects the schema "+
		"without running the command, opening a source or loading configuration.")
	s[cmd] = commandMetadata{contracts: contracts, selectMode: selectMode}
}

// A mode with no flag is selected by its positional form alone.
type modeMetadata struct {
	name     string
	argument string
	flag     string
}

func (s commandRegistry) describe(cmd *cobra.Command, arguments []helpArgument, modes ...modeMetadata) {
	meta := s[cmd]
	meta.arguments = arguments
	meta.modes = modes
	s[cmd] = meta
}

// markCommandGroup keeps the help action and runnable metadata together.
func markCommandGroup(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = make(map[string]string)
	}
	cmd.Annotations["sq.group"] = "true"
	cmd.RunE = func(cmd *cobra.Command, _ []string) error { return errz.Err(cmd.Help()) }
}

// isCommandGroup returns true if cmd was marked by markCommandGroup, and so
// only prints its help.
func isCommandGroup(cmd *cobra.Command) bool {
	return cmd.Annotations["sq.group"] == "true"
}

// Record argument semantics that cannot be reliably inferred from Cobra usage
// strings. Command-specific selectors such as inspect declare their own forms.
func (s commandRegistry) commandArguments(cmd *cobra.Command) []helpArgument {
	if args := s[cmd].arguments; args != nil {
		return args
	}
	arg := func(name, desc string, required bool) helpArgument {
		return helpArgument{Name: name, Description: desc, Required: required}
	}
	var args []helpArgument
	switch commandKey(cmd) {
	case "sq":
		args = []helpArgument{{
			Name: "query", Description: "SLQ query or expression. A query is required even with piped data.",
			Required: true, Repeated: true,
		}}
	case "sql":
		args = []helpArgument{arg("query", "SQL query or statement. Required unless --script is used.", false)}
	case "skill":
		args = []helpArgument{arg("file", "Topic or file path from 'sq skill ls -v' (default overview).", false)}
	case "add":
		args = []helpArgument{arg("location", "Source location.", true)}
	case "src", "cache clear", "cache enable", "cache disable", "config edit",
		"config keyring migrate", "db exec", "db dump catalog", "db dump cluster":
		args = []helpArgument{arg("handle", "Source handle.", false)}
	case "db restore catalog", "db restore cluster":
		args = []helpArgument{arg("handle", "Source handle.", true)}
	case "group", "ls":
		args = []helpArgument{arg("group", "Group path. Use / for the root group.", false)}
	case "diff":
		args = []helpArgument{arg("left", "First source or table.", true), arg("right", "Second source or table.", true)}
	case "ping", "rm":
		args = []helpArgument{{
			Name: "target", Description: "Source handle or group.", Required: cmd.Name() == "rm", Repeated: true,
		}}
	case "config theme set":
		args = []helpArgument{arg("theme", "Built-in or user theme name.", true)}
	case "config theme show":
		args = []helpArgument{arg("theme", "Built-in or user theme name. Defaults to the active theme.", false)}
	case "config get", "config set":
		args = []helpArgument{arg("option", "Configuration key.", true)}
		if cmd.Name() == "set" {
			args = append(args, arg("value", "New value. Required unless --delete is used.", false))
		}
	case "config keyring create", "config keyring update", "config keyring get", "config keyring rm":
		args = []helpArgument{arg("path", "Keyring entry path.", true)}
		if cmd.Name() == "create" || cmd.Name() == "update" {
			args = append(args, arg("value", "Value to store.", false))
		}
	case "tbl copy":
		args = []helpArgument{arg("table", "Table to copy.", true), arg("destination", "New table name.", false)}
	case "tbl drop", "tbl truncate":
		args = []helpArgument{{Name: "table", Description: "Table to operate on.", Required: true, Repeated: true}}
	}
	return args
}
