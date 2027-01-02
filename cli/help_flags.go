package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	wordwrap "github.com/mitchellh/go-wordwrap"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/flag"
)

const booleanFlagHelp = "\nBoolean flags accept =true or =false. For example, --verbose=false.\n"

// Use the flags accepted by a bare query, including --arg on the hidden slq
// command. Group them after registration so new flags remain discoverable.
func rootFlagHelp(root *cobra.Command) string {
	query := queryCommand(root)
	groups := []struct {
		title string
		names []string
	}{
		{"Query", []string{flag.ActiveSrc, flag.ActiveSchema, flag.RenderSQL, flag.Arg, flag.ArgJSON}},
		{"Output format", append([]string{OptFormat.Flag().Name}, flag.OutputFormatFlags...)},
		{"Output", []string{flag.Header, flag.NoHeader, OptCompact.Flag().Name, flag.FileOutput, flag.Insert}},
		{"Input", []string{"ingest.", "no-cache"}},
		{"Driver", []string{"driver."}},
		{"Formatting", []string{"format."}},
		{"Display", []string{"monochrome", "theme", "no-progress", "verbose"}},
		{"Configuration", []string{flag.Config, flag.Expand, flag.Reveal, flag.NoRedact}},
		{"Diagnostic", []string{"log", "log.", "error.", "debug."}},
		{"General", nil},
	}
	byGroup := make(map[string][]*pflag.Flag)
	visit := func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		prefix, _, dotted := strings.Cut(f.Name, ".")
		for _, group := range groups {
			if group.names == nil || slices.Contains(group.names, f.Name) ||
				(dotted && slices.Contains(group.names, prefix+".")) {
				byGroup[group.title] = append(byGroup[group.title], f)
				return
			}
		}
	}
	query.LocalFlags().VisitAll(visit)
	query.InheritedFlags().VisitAll(visit)

	var b strings.Builder
	for _, group := range groups {
		if flags := byGroup[group.title]; len(flags) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%s flags:\n", group.title)
			writeHelpFlags(&b, flags, true)
		}
	}
	b.WriteString(booleanFlagHelp)
	return b.String()
}

// Keep command-specific options ahead of shared output and global flags.
// Look up names on the target command: -C means catalogs on inspect and
// CSV on sql, for example.
func commandFlagHelp(cmd *cobra.Command, full bool) string {
	var local, output, input, driver, formatting, global []*pflag.Flag
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden || (!full && !showCommandFlag(cmd, f)) {
			return
		}
		switch name := f.Name; {
		case strings.HasPrefix(name, "format."):
			formatting = append(formatting, f)
		case strings.HasPrefix(name, "driver."):
			driver = append(driver, f)
		case strings.HasPrefix(name, "ingest.") || name == "no-cache":
			input = append(input, f)
		case name == flag.Help:
			global = append(global, f)
		case slices.Contains(flag.OutputFormatFlags, name), name == "format", name == flag.JSONSchema,
			name == flag.Header, name == flag.NoHeader, name == "compact", name == flag.FileOutput:
			output = append(output, f)
		default:
			local = append(local, f)
		}
	})
	if full {
		cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) {
			if !f.Hidden {
				global = append(global, f)
			}
		})
	}

	title := "Command"
	switch commandKey(cmd) {
	case "inspect":
		title = "Inspection"
	case "diff":
		title = "Comparison"
	case "sql":
		title = "Query"
	case "add":
		title = "Source"
	}
	var b strings.Builder
	for _, group := range []struct {
		title string
		flags []*pflag.Flag
	}{
		{title, local},
		{"Output", output},
		{"Input", input},
		{"Driver", driver},
		{"Formatting", formatting},
		{"Global", global},
	} {
		if len(group.flags) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s flags:\n", group.title)
		writeHelpFlags(&b, group.flags, full)
	}
	if full {
		b.WriteString(booleanFlagHelp)
	}
	return b.String()
}

func showCommandFlag(cmd *cobra.Command, f *pflag.Flag) bool {
	if f.Deprecated != "" || strings.HasPrefix(f.Name, "driver.") || strings.HasPrefix(f.Name, "format.") ||
		strings.HasPrefix(f.Name, "ingest.") {
		return false
	}
	switch f.Name {
	case flag.Help, flag.Header, flag.NoHeader, flag.Text, flag.SQLReadOnlyAlias, "no-cache":
		return false
	case "compact":
		return cmd.Parent().Name() == "jsonschema"
	case flag.JSONA, flag.JSONL, flag.TSV, flag.HTML, flag.Markdown, flag.Raw, flag.Vertical,
		flag.XLSX, flag.XML:
		return cmd.Name() != "sql"
	default:
		return true
	}
}

var helpPlaceholders = map[string]string{
	"handle": "@HANDLE", "driver": "TYPE", "store": "MODE", "mode": "MODE", "catalog": "NAME",
	"command": "SQL", "file": "FILE", "script": "FILE", "from": "FILE", "agent": "NAME",
	"stop": "N", "unified": "N", "ping.timeout": "DURATION",
	flag.ExplorePreviewRows: "N",
	"format":                "NAME", "output": "FILE", "src": "@HANDLE", "src.schema": "SCHEMA",
	"insert": "@HANDLE.TABLE", "arg": "NAME VALUE", "argjson": "NAME VALUE", "config": "DIR", "theme": "NAME",
	"log.file": "FILE", "log.level": "LEVEL", "log.format": "FORMAT", "error.format": "FORMAT",
	"debug.pprof": "MODE", "ingest.driver": "DRIVER", "driver.csv.delim": "DELIM", "format.decimal": "TYPE",
	"driver.csv.text-columns": "COLUMNS", "format.markdown.null": "TEXT", "format.html.null": "TEXT",
}

func helpFlagLabel(f *pflag.Flag) string {
	label := "    "
	if f.Shorthand != "" {
		label = "-" + f.Shorthand + ", "
	}
	label += "--" + f.Name
	if f.Value.Type() != "bool" {
		value := helpPlaceholders[f.Name]
		if value == "" && strings.HasPrefix(f.Name, "format.") {
			value = "FORMAT"
		}
		if value == "" {
			value = strings.ToUpper(f.Value.Type())
		}
		label += " " + value
	}
	return label
}

func writeHelpFlags(b *strings.Builder, flags []*pflag.Flag, defaults bool) {
	labels := make([]string, len(flags))
	width := 0
	for i, f := range flags {
		labels[i] = helpFlagLabel(f)
		width = max(width, len(labels[i]))
	}
	indent := strings.Repeat(" ", width+4)
	for i, f := range flags {
		desc := f.Usage
		switch f.Name {
		case flag.Help:
			desc = "Show help"
		case flag.DBPrintToolCmd:
			desc = "Print the native command without executing it"
		case flag.DBPrintLongToolCmd:
			desc = "Print the native command with long flag names"
		case flag.JSONSchema:
			desc = "Show the JSON Schema without running the command"
		case flag.AddStore:
			desc = "Store credentials inline or in the keyring"
		case flag.FileOutput:
			desc = "Write output to a file"
		case flag.Arg:
			desc = "Set a query variable to a string"
		case flag.ArgJSON:
			desc = "Set a query variable to a JSON number, boolean, null or string"
		case flag.ActiveSchema:
			desc = "Override the schema or catalog for this query"
		case flag.IngestDriver:
			desc = "Choose the driver for input data"
		case flag.Insert:
			desc = "Insert results, creating the table if needed"
		case flag.Raw:
			desc = "Output raw fields without encoding or delimiters"
		}
		limit := max(20, 80-len(indent))
		desc = wordwrap.WrapString(desc, uint(limit))
		if defaults && f.DefValue != "" && f.DefValue != "false" && f.DefValue != "[]" {
			value := f.DefValue
			if f.Value.Type() == "string" {
				value = strconv.Quote(value)
			}
			hint := "(default " + value + ")"
			if len(desc)-strings.LastIndexByte(desc, '\n')+len(hint) > limit {
				desc += "\n" + hint
			} else {
				desc += " " + hint
			}
		}
		fmt.Fprintf(b, "  %-*s  %s\n", width, labels[i], strings.ReplaceAll(desc, "\n", "\n"+indent))
	}
}
