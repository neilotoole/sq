package main

import (
	"fmt"
	"strings"
	"text/tabwriter"
)

// Both renderers consume the same ordered set of changes. The total includes
// every matching schema, even when its structure did not change.
type diffReport struct {
	before, after diffInput
	filter        string
	groups        []diffGroup
	total         int
}

type diffGroup struct {
	command, mode, file string
	changes             []fieldChange
}

func (r diffReport) summary() string {
	switch {
	case len(r.groups) == 0:
		return fmt.Sprintf("No structural changes (%d compared).", r.total)
	case r.total == 1:
		return "Structural changes in 1 schema."
	default:
		return fmt.Sprintf("Structural changes in %d of %d schemas.", len(r.groups), r.total)
	}
}

func (r diffReport) text() string {
	var out strings.Builder
	out.WriteString("JSON Schema comparison")
	if r.filter != "" {
		fmt.Fprintf(&out, " for sq %s", r.filter)
	}
	fmt.Fprintf(&out, "\n%s to %s\n%s\n", r.before.textLabel(), r.after.textLabel(), r.summary())
	for _, group := range r.groups {
		fmt.Fprintf(&out, "\nsq %s", group.command)
		if group.mode != "" {
			fmt.Fprintf(&out, " (%s)", group.mode)
		}
		out.WriteByte('\n')
		// Size each table independently so a long path in one command
		// does not push the remaining columns across the entire report.
		table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(table, "  Field\tChange\tBefore\tAfter")
		for _, c := range group.changes {
			fmt.Fprintf(table, "  %s\t%s\t%s\t%s\n", c.path, changeLabel(c.change), c.before, c.after)
		}
		_ = table.Flush() // strings.Builder writes always succeed.
	}
	return out.String()
}

func (r diffReport) markdown() string {
	var out strings.Builder
	out.WriteString("## JSON Schema comparison")
	if r.filter != "" {
		fmt.Fprintf(&out, " for %s", mdCode("sq "+r.filter))
	}
	fmt.Fprintf(&out, "\n\n%s to %s\n\n%s\n", r.before.markdownLabel(), r.after.markdownLabel(), r.summary())
	for _, group := range r.groups {
		fmt.Fprintf(&out, "\n### %s", mdCode("sq "+group.command))
		if group.mode != "" {
			fmt.Fprintf(&out, " (%s)", mdCode(group.mode))
		}
		fmt.Fprintf(&out, "\n\n| Field | Change | %s | %s |\n| --- | --- | --- | --- |\n",
			r.before.mdLink("Before", group.file), r.after.mdLink("After", group.file))
		for _, c := range group.changes {
			label := changeLabel(c.change)
			if label[0] >= 'a' && label[0] <= 'z' {
				label = mdCode(label)
			}
			fmt.Fprintf(&out, "| %s | %s | %s | %s |\n",
				mdCode(c.path), label, mdCode(c.before), mdCode(c.after))
		}
	}
	return out.String()
}

func (in diffInput) textLabel() string {
	return in.label + " [" + in.revision + "]"
}

func (in diffInput) markdownLabel() string {
	if in.base == "" {
		return mdCode(in.textLabel())
	}
	return mdCode(in.label) + " (" + in.mdLink(in.revision+" catalog", catalogFile) + ")"
}

// Only link files present on this side. Catalog validation restricts schema
// paths to URL-safe characters, and the base never includes a user-supplied ref.
func (in diffInput) mdLink(label, file string) string {
	if _, ok := in.files[file]; !ok || in.base == "" {
		return label
	}
	return "[" + label + "](" + in.base + file + ")"
}

func changeLabel(change string) string {
	switch change {
	case "minimum", "maximum", "type", "pattern":
		return strings.ToUpper(change[:1]) + change[1:]
	case "additionalProperties":
		return "Extra properties"
	case "items":
		return "Array items"
	case "propertyNames":
		return "Property names"
	case "recursive":
		return "Recursive reference"
	}
	return change
}

func mdCode(s string) string {
	s = strings.NewReplacer("|", "\\|", "\n", "\\n", "\r", "\\r").Replace(s)
	mark := "`"
	for strings.Contains(s, mark) {
		mark += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return mark + s + mark
}
