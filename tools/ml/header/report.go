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

const (
	// same is what the change columns say if two models have as many errors.
	same = "same"
	// notComparable is what they say if the models were tested on different tables.
	notComparable = "n/a"
)

// canCompare reports whether a and b count errors on the same number of tables.
// If not, the rules or the test files changed between them, and the difference in
// errors can come from that.
func canCompare(a, b *count) bool {
	return a != nil && b != nil && a.Headers == b.Headers && a.Data == b.Data
}

// report writes a table per test set: for a person if w is a terminal, and if
// not in Markdown, ready for a pull request.
func report(w io.Writer, res results, sets, names []string) {
	if !termz.IsTerminal(w) {
		for _, set := range sets {
			writeMarkdown(w, set, columnsOf(res[set], names))
		}
		return
	}

	color := termz.IsColorTerminal(w)
	for _, set := range sets {
		writeTable(w, set, totalsOf(res[set], names), columnsOf(res[set], names), color)
	}
	fmt.Fprintln(w)
	writeVerdict(w, res, sets, names)
	for _, line := range []string{
		"Each file is tested as it is, and without its first three rows. Fewer errors is better.",
		"For Markdown to put in a pull request, pipe this: make header-eval | pbcopy",
	} {
		fmt.Fprintln(w, indent+"   "+paint(color, dim, line))
	}
}

// writeVerdict says on how many tests the last model has fewer or more errors
// than the first one.
func writeVerdict(w io.Writer, res results, sets, names []string) {
	if len(names) < 2 {
		return
	}
	first, last := names[0], names[len(names)-1]
	var fewer, more, equal, other int
	for _, set := range sets {
		for _, counts := range res[set] {
			a, b := counts[first], counts[last]
			if !canCompare(a, b) {
				other++
				continue
			}
			switch d := b.Missed + b.Read - a.Missed - a.Read; {
			case d < 0:
				fewer++
			case d > 0:
				more++
			default:
				equal++
			}
		}
	}
	total := fewer + more + equal + other
	if equal == total {
		logSuccess(w, fmt.Sprintf("%s and %s have the same number of errors on all %d tests", last, first, total), "")
		return
	}
	var parts []string
	for _, p := range []struct {
		name string
		n    int
	}{
		{"fewer errors on %d", fewer},
		{"more errors on %d", more},
		{"the same number on %d", equal},
		{"no comparison on %d", other},
	} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf(p.name, p.n))
		}
	}
	msg := fmt.Sprintf("%s against %s, of %d tests: %s", last, first, total, strings.Join(parts, ", "))
	if more > 0 || other > 0 {
		logWarning(w, msg, "")
		return
	}
	logSuccess(w, msg, "")
}

// totalsOf says how many tables of one test set have a header, and how many don't.
func totalsOf(byGroup map[string]map[string]*count, names []string) string {
	c := byGroup[groups[0].name][names[len(names)-1]]
	if c == nil {
		return ""
	}
	return fmt.Sprintf("%s tables with a header, and %s without", thousands(c.Headers), thousands(c.Data))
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
		if len(names) > 1 {
			add(kind.title, "change", func(counts map[string]*count) string {
				if counts[last] == nil || counts[names[0]] == nil {
					return ""
				}
				switch d := kind.get(counts[last]) - kind.get(counts[names[0]]); {
				case !canCompare(counts[last], counts[names[0]]):
					return notComparable
				case d > 0:
					return "+" + thousands(d)
				case d < 0:
					return "-" + thousands(-d)
				default:
					return same
				}
			})
		}
		if kind.total != nil {
			add(kind.title, "of", func(counts map[string]*count) string {
				if counts[last] == nil {
					return ""
				}
				return thousands(kind.total(counts[last]))
			})
		}
	}
	return columns
}

// writeTable writes an aligned table with the titles on a line of their own. To
// fit in a terminal, it leaves out the totals of each row, which Markdown has.
func writeTable(w io.Writer, set, totals string, columns []column, color bool) {
	columns = slices.DeleteFunc(slices.Clone(columns), func(c column) bool { return c.name == "of" })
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
			return "   "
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
	fmt.Fprintf(w, "\n%s%s  %s\n\n", indent, paint(color, blue, set), paint(color, dim, totals))
	fmt.Fprintln(w, indent+paint(color, white, strings.TrimRight(titles.String(), " ")))
	fmt.Fprintln(w, indent+paint(color, dim, heads.String()))
	fmt.Fprintln(w, indent+paint(color, dim, strings.Repeat("─", utf8.RuneCountInString(heads.String()))))

	for row := range columns[0].cells {
		fmt.Fprint(w, indent)
		for i, c := range columns {
			cell := pad(c.cells[row], widths[i], i > 0)
			switch {
			case c.name != "change":
			case strings.HasPrefix(c.cells[row], "-"):
				cell = paint(color, green, cell) // Fewer errors.
			case strings.HasPrefix(c.cells[row], "+"):
				cell = paint(color, red, cell) // More errors.
			case c.cells[row] == same:
				cell = paint(color, dim+green, cell)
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
