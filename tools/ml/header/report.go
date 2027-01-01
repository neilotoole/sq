package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/termz"
)

// column is a column of the report. Title is over all columns that have the same
// one, and name is under it.
type column struct {
	title string
	name  string
	cells []string
}

// report writes a table per test set: for a person if w is a terminal, and if
// not in Markdown, ready for a pull request.
func report(w io.Writer, res results, sets, names []string) {
	color := termz.IsColorTerminal(w)
	for _, set := range sets {
		columns := columnsOf(res[set], names)
		if termz.IsTerminal(w) {
			writeTable(w, set, columns, color)
		} else {
			writeMarkdown(w, set, columns)
		}
	}
	if termz.IsTerminal(w) {
		fmt.Fprint(w, "\nFewer is better. Each file is tested as it is and without its first three rows.\n"+
			"To get Markdown for a pull request, pipe this to a file or another command.\n")
	}
}

// columnsOf returns the columns for one test set. The models are side by side for
// each kind of error, and "change" compares the last one with the first.
func columnsOf(byGroup map[string]map[string]*count, names []string) []column {
	columns := []column{{name: "Test"}}
	add := func(title, name string, cell func(map[string]*count) string) {
		c := column{title: title, name: name}
		for _, g := range groups {
			if byGroup[g.name] != nil {
				c.cells = append(c.cells, cell(byGroup[g.name]))
			}
		}
		columns = append(columns, c)
	}
	for _, g := range groups {
		if byGroup[g.name] != nil {
			columns[0].cells = append(columns[0].cells, g.name)
		}
	}

	for _, kind := range []struct {
		get   func(*count) int
		total func(*count) int // nil if the kind has no total.
		title string
	}{
		{func(c *count) int { return c.Missed + c.Read }, nil, "Errors"},
		{func(c *count) int { return c.Missed }, func(c *count) int { return c.Headers }, "Headers missed"},
		{func(c *count) int { return c.Read }, func(c *count) int { return c.Data }, "Data read as header"},
	} {
		for _, name := range names {
			add(kind.title, name, func(counts map[string]*count) string {
				if counts[name] == nil {
					return ""
				}
				return thousands(kind.get(counts[name]))
			})
		}
		last := names[len(names)-1]
		switch {
		case kind.total != nil:
			add(kind.title, "of", func(counts map[string]*count) string {
				if counts[last] == nil {
					return ""
				}
				return thousands(kind.total(counts[last]))
			})
		case len(names) > 1:
			add(kind.title, "change", func(counts map[string]*count) string {
				if counts[last] == nil || counts[names[0]] == nil {
					return ""
				}
				switch d := kind.get(counts[last]) - kind.get(counts[names[0]]); {
				case d > 0:
					return "+" + thousands(d)
				case d < 0:
					return "-" + thousands(-d)
				default:
					return "same"
				}
			})
		}
	}
	return columns
}

// writeTable writes an aligned table with the titles on a line of their own.
func writeTable(w io.Writer, set string, columns []column, color bool) {
	style := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}

	widths := make([]int, len(columns))
	for i, c := range columns {
		widths[i] = width(append(slices.Clone(c.cells), c.name))
	}
	// gap is the space before column i. Columns with another title are further apart.
	gap := func(i int) string {
		switch {
		case i == 0:
			return ""
		case columns[i].title != columns[i-1].title:
			return "     "
		default:
			return "  "
		}
	}

	var titles, heads strings.Builder
	for i := 0; i < len(columns); {
		titles.WriteString(gap(i))
		end, span := i, 0
		for ; end < len(columns) && columns[end].title == columns[i].title; end++ {
			if end > i {
				span += len(gap(end))
			}
			span += widths[end]
		}
		// A title that's wider than its columns makes the first of them wider.
		if n := len(columns[i].title) - span; n > 0 {
			widths[i] += n
			span += n
		}
		titles.WriteString(pad(columns[i].title, span, false))
		i = end
	}
	for i, c := range columns {
		heads.WriteString(gap(i) + pad(c.name, widths[i], i > 0))
	}
	fmt.Fprintf(w, "\n%s\n\n%s\n%s\n", style("1", set), style("1", strings.TrimRight(titles.String(), " ")),
		style("2", heads.String()))

	for row := range columns[0].cells {
		for i, c := range columns {
			cell := pad(c.cells[row], widths[i], i > 0)
			switch {
			case c.name != "change":
			case strings.HasPrefix(c.cells[row], "-"):
				cell = style("32", cell) // Fewer errors: green.
			case strings.HasPrefix(c.cells[row], "+"):
				cell = style("31", cell) // More errors: red.
			default:
				cell = style("2", cell)
			}
			fmt.Fprint(w, gap(i), cell)
		}
		fmt.Fprintln(w)
	}
}

// writeMarkdown writes an aligned Markdown table.
func writeMarkdown(w io.Writer, set string, columns []column) {
	cells := make([][]string, len(columns))
	for i, c := range columns {
		head := c.name
		if c.title != "" {
			head = c.title + ": " + c.name
		}
		if c.name == "of" {
			head = "Of"
		}
		cells[i] = append([]string{head}, c.cells...)
	}

	fmt.Fprintf(w, "\n### %s\n\n", set)
	for row := range cells[0] {
		for i, c := range cells {
			fmt.Fprint(w, "| ", pad(c[row], width(c), i > 0), " ")
		}
		fmt.Fprintln(w, "|")
		if row > 0 {
			continue
		}
		for i, c := range cells {
			rule := strings.Repeat("-", width(c))
			if i > 0 {
				rule = rule[1:] + ":"
			}
			fmt.Fprint(w, "| ", rule, " ")
		}
		fmt.Fprintln(w, "|")
	}
}

// width returns the length of the longest of values.
func width(values []string) int {
	var n int
	for _, v := range values {
		n = max(n, utf8.RuneCountInString(v))
	}
	return n
}

// pad adds spaces to s, before it if right is true, until it has n characters.
func pad(s string, n int, right bool) string {
	space := strings.Repeat(" ", max(0, n-utf8.RuneCountInString(s)))
	if right {
		return space + s
	}
	return s + space
}

// thousands formats n, which is at least 0, such as 42,472.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
