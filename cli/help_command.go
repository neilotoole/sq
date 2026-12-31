package cli

import (
	"fmt"
	"strings"

	wordwrap "github.com/mitchellh/go-wordwrap"
	"github.com/spf13/cobra"
)

// subcommandHelp builds the human-readable views without changing the Cobra
// metadata used by completion, JSON discovery and man pages.
func subcommandHelp(cmd *cobra.Command, topic string, full bool) string {
	key := commandKey(cmd)
	switch topic {
	case "flags":
		return commandFlagHelp(cmd, true)
	case "examples":
		if !hasHelpExamples(cmd) {
			return fmt.Sprintf("See 'sq help %s --all' for the full reference.\n", key)
		}
		return "Examples:\n" + cmd.Example + "\n"
	}

	var b strings.Builder
	desc := cmd.Long
	if desc == "" {
		desc = cmd.Short
	}
	if !full {
		desc = commandSummary(cmd, desc)
	}
	if desc != "" {
		b.WriteString(strings.TrimSpace(desc) + "\n\n")
	}

	b.WriteString("Usage:\n")
	if !cmd.HasAvailableSubCommands() || cmd.Use != cmd.Name() {
		b.WriteString("  " + cmd.UseLine() + "\n")
	}
	if cmd.HasAvailableSubCommands() {
		b.WriteString("  " + cmd.CommandPath() + " COMMAND\n")
	}
	if len(cmd.Aliases) > 0 {
		b.WriteString("\nAliases:\n  " + strings.Join(cmd.Aliases, ", ") + "\n")
	}
	if cmd.HasAvailableSubCommands() {
		b.WriteString("\nAvailable Commands:\n")
		for _, child := range cmd.Commands() {
			if child.IsAvailableCommand() {
				fmt.Fprintf(&b, "  %-*s  %s\n", child.NamePadding(), child.Name(), child.Short)
			}
		}
	}

	examples := ""
	if hasHelpExamples(cmd) {
		examples = cmd.Example
		if !full {
			examples = shortExamples(cmd)
		}
	}
	if examples != "" {
		b.WriteString("\nExamples:\n" + examples + "\n")
	}
	if flags := commandFlagHelp(cmd, full); flags != "" {
		b.WriteString("\n" + flags)
	}
	if !full {
		b.WriteString("\nMore help:\n")
		link := func(suffix, label string) {
			fmt.Fprintf(&b, "  sq help %s %-8s  %s\n", key, suffix, label)
		}
		if cmd.HasAvailableSubCommands() {
			link("COMMAND", "Help for a subcommand")
		}
		link("flags", "All available flags")
		if strings.Count(cmd.Example, "$ ") > strings.Count(examples, "$ ") {
			link("examples", "More examples")
		}
		link("--all", "Full reference")
	}
	return b.String()
}

// Preserve important caveats when the detailed notes move to --all.
func commandSummary(cmd *cobra.Command, desc string) string {
	paragraph, _, _ := strings.Cut(desc, "\n\n")
	switch commandKey(cmd) {
	case "help":
		return "Show help for a command. Append flags or examples, or use --all for both."
	case "inspect":
		return "Inspect a source, table or view. With no target, sq inspects piped input\n" +
			"or the active source. Use .TABLE for a table in the active source."
	case "sql":
		return "Run native SQL against the active source or choose a source with --src."
	case "add":
		return "Add a file, URL or database connection. Use -p to prompt for a password."
	case "config set":
		return "Set a config option globally or for one source. Use 'sq config ls -v'\n" +
			"to list options and 'sq config set OPTION --help' for details."
	case "diff":
		return `Compare source or table metadata (beta). Use --data to compare rows.
Exit status is 0 for identical inputs, 1 for differences and 2 for errors.`
	case "config export":
		return `Export the active config as YAML. The export includes inline credentials.
With --expand, it also includes the plaintext values of referenced secrets.`
	case "config keyring migrate":
		return "Move source credentials to the OS keyring. Use --dry-run to preview changes."
	case "config keyring prune":
		return "Delete unreferenced keyring entries. Use --dry-run to preview deletions."
	case "config keyring create", "config keyring update":
		return cmd.Short + ". Use -p to keep the value out of shell history."
	case "db exec", "db dump catalog", "db dump cluster", "db restore catalog", "db restore cluster":
		return paragraph + "\nPrinted commands can include database credentials."
	}
	if len(paragraph) > 240 {
		return cmd.Short
	}
	return wordwrap.WrapString(strings.Join(strings.Fields(paragraph), " "), 76)
}

func hasHelpExamples(cmd *cobra.Command) bool {
	return strings.Contains(cmd.Example, "$ ")
}

// For commands with long tutorials, pick examples that show distinct tasks.
// Other commands use their first few complete prompts without sample output.
func shortExamples(cmd *cobra.Command) string {
	switch commandKey(cmd) {
	case "add":
		return `  $ sq add ./actor.csv
  $ sq add --handle @db ./sakila.db
  $ sq add postgres://user@localhost/sakila -p`
	case "inspect":
		return `  $ sq inspect
  $ sq inspect @pg1 --overview -v --yaml
  $ sq inspect @pg1.actor
  $ sq inspect --html @pg1 -o schema.html`
	case "sql":
		return `  $ sq sql 'SELECT * FROM actor LIMIT 5'
  $ sq sql --src=@pg1 'SELECT count(*) FROM actor'
  $ sq sql -C 'SELECT * FROM actor' -o actor.csv
  $ sq sql --script schema.sql`
	case "diff":
		return `  $ sq diff @prod @staging
  $ sq diff @prod.actor @staging.actor
  $ sq diff @prod.actor @staging.actor --data --stop 1`
	case "config":
		return `  $ sq config ls -v
  $ sq config get format
  $ sq config set format json`
	case "config set":
		return `  $ sq config set format json
  $ sq config set --src @sakila/pg conn.max-open 50
  $ sq config set conn.max-open --help`
	case "config keyring create", "config keyring update":
		return "  $ " + cmd.CommandPath() + " my_db_pw -p"
	case "config keyring migrate":
		return `  $ sq config keyring migrate --all --dry-run
  $ sq config keyring migrate @sakila/pg`
	case "config export":
		return "  $ sq config export -o sq.bak.yml"
	case "tbl copy":
		return `  $ sq tbl copy .actor .actor2
  $ sq tbl copy --data=false .actor`
	case "ls":
		return `  $ sq ls
  $ sq ls prod
  $ sq ls --group`
	case "driver ls":
		return `  $ sq driver ls
  $ sq driver ls -v`
	}
	var examples []string
	for line := range strings.Lines(cmd.Example) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "$ sq ") && len(line) <= 78 && !strings.HasSuffix(line, "\\") {
			examples = append(examples, "  "+line)
			if len(examples) == 3 {
				break
			}
		}
	}
	return strings.Join(examples, "\n")
}
