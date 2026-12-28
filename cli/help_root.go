package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/flag"
)

const rootUsage = `Usage:
  sq [flags] QUERY          Query data with jq-like syntax
  sq sql [flags] SQL        Run native SQL
  sq COMMAND [args]         Work with sources, tables and settings
`

const rootExamples = `Examples:
  $ sq -j '.data | .[0:5]' < actor.csv
  $ sq add --handle @db ./sakila.db
  $ sq inspect @db.actor
  $ sq '@db.actor | .first_name, .last_name | .[0:5]'
`

const exitCodesHelp = `Exit codes:
  0    Success, including a query that finds no rows
  1    Error. Also, a failed "sq ping", or a difference found by "sq diff"
  2    Any error in "sq diff"
  Any  If sq runs a program that fails, such as pg_dump, the program's own code
`

const moreHelp = `More help:
  sq help COMMAND           Get help for a command
  sq help flags             Browse all query and global flags
  sq help examples          See more examples
  sq help --all             Show the full reference
  sq help --json            Describe all commands as JSON

Documentation: https://sq.io
`

func rootHelp(root *cobra.Command, topic string, full bool) string {
	switch topic {
	case "examples":
		return "Examples:\n" + root.Example + "\n"
	case "flags":
		return rootFlagHelp(root)
	}
	if full {
		return root.Long + "\n\n" + rootUsage + "\nExamples:\n" + root.Example + "\n\n" +
			rootCommands(root, true) + "\n" + rootFlagHelp(root) + "\n" + exitCodesHelp + "\n" + moreHelp
	}

	var b strings.Builder
	b.WriteString("sq queries, transforms and compares data in databases and files.\n\n")
	b.WriteString(rootUsage + "\n" + rootExamples + "\n" + rootCommands(root, false) + "\nCommon flags:\n")
	common := []*pflag.Flag{
		root.Flag(flag.JSON), root.Flag(flag.CSV), root.Flag(OptFormat.Flag().Name),
		root.Flag(flag.FileOutput), root.Flag(flag.ActiveSrc), root.Flag(OptVerbose.Flag().Name),
	}
	writeHelpFlags(&b, common, false)
	b.WriteString("\n" + exitCodesHelp + "\n" + moreHelp)
	return b.String()
}

// Keep the same order in both views. Cobra moves the help command to the
// end of the list on execution, but discovery skips that step.
func rootCommands(root *cobra.Command, full bool) string {
	groups := []struct{ label, names string }{
		{"Sources", "add ls src group mv rm ping"},
		{"Data", "inspect explore sql diff tbl db"},
		{"Settings", "config driver cache"},
		{"Tools", "completion version jsonschema skill help"},
	}
	commands := make(map[string]string)
	width := 0
	for _, c := range root.Commands() {
		if !c.Hidden {
			commands[c.Name()] = c.Short
			width = max(width, len(c.Name()))
		}
	}
	var b strings.Builder
	if full {
		b.WriteString("Available Commands:\n")
	} else {
		b.WriteString("Commands:\n")
	}
	writeGroup := func(label string, names []string) {
		if len(names) == 0 {
			return
		}
		if !full {
			fmt.Fprintf(&b, "  %-12s%s\n", label, strings.Join(names, "  "))
			return
		}
		for _, name := range names {
			fmt.Fprintf(&b, "  %-*s  %s\n", width, name, commands[name])
		}
	}
	for _, group := range groups {
		var names []string
		for name := range strings.FieldsSeq(group.names) {
			if _, ok := commands[name]; ok {
				names = append(names, name)
			}
		}
		writeGroup(group.label, names)
		for _, name := range names {
			delete(commands, name)
		}
	}
	writeGroup("Other", slices.Sorted(maps.Keys(commands)))
	return b.String()
}
