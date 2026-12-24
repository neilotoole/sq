package explore

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	humanize "github.com/dustin/go-humanize"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

const minTableGroup = 10

// Keep the separator in the stem. Match a whole date before considering
// its final number so events_2025_12 and events_2026_01 share a group.
var tableSuffix = regexp.MustCompile(`[_-]([0-9]{4}[_-][0-9]{2}([_-][0-9]{2})?|[0-9]+)$`)

// groupTables puts a heading at the first member's position. Drivers use
// different collations, so members need not be adjacent. Keep the driver's
// order both within groups and among the remaining entries.
func groupTables(tables []*schemaNode) []*schemaNode {
	if len(tables) < minTableGroup {
		return tables
	}
	groups := make(map[string]*schemaNode)
	for _, t := range tables {
		match := tableSuffix.FindStringIndex(t.tableName)
		if match == nil {
			continue
		}
		stem := t.tableName[:match[0]+1]
		if strings.IndexFunc(stem, unicode.IsLetter) == -1 {
			continue
		}
		g := groups[stem]
		if g == nil {
			g = &schemaNode{kind: nodeTableGroup, label: stem + "*"}
			groups[stem] = g
		}
		g.children = append(g.children, t)
		t.group = g
	}

	var entries []*schemaNode
	for _, t := range tables {
		g := t.group
		switch {
		case g == nil || len(g.children) < minTableGroup:
			t.group = nil
			entries = append(entries, t)
		case t == g.children[0]:
			entries = append(entries, g)
		}
	}
	return entries
}

func (n *schemaNode) groupCount() string {
	return humanize.Comma(int64(len(n.children)))
}

func (n *schemaNode) groupRow(pr *output.Printing, limit int) string {
	arrow := " ▸"
	if n.expanded {
		arrow = " ▾"
	}
	suffix := " (" + n.groupCount() + ")" + arrow
	// Even when the stem is clipped, keep the wildcard, count and arrow.
	space := max(1, limit-ansi.StringWidth(suffix)-1)
	stem := stringz.Printable(strings.TrimSuffix(n.label, "*"))
	return pr.Name.Sprint(ansi.Truncate(stem, space, "…")+"*") + pr.Muted.Sprint(suffix)
}

func (tr *schemaTree) groupLabel() string {
	if n := tr.selectedNode(); n != nil && n.kind == nodeTableGroup {
		return n.label
	}
	return tr.restoreGroup
}

// enclosingGroup includes columns and other descendants of a member table.
func (tr *schemaTree) enclosingGroup(n *schemaNode) *schemaNode {
	if n == nil {
		return nil
	}
	if t := tr.table(n.tableName); t != nil {
		return t.group
	}
	return nil
}

func (tr *schemaTree) collapseGroup() bool {
	n := tr.selectedNode()
	g := tr.enclosingGroup(n)
	if n != nil && n.kind == nodeTableGroup && n.expanded {
		g = n
	}
	if g == nil {
		return false
	}
	g.expanded = false
	tr.rebuild(g)
	return true
}
