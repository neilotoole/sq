package explore

import (
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	humanize "github.com/dustin/go-humanize"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

const minTableGroup = 10

var tableSuffix = regexp.MustCompile(`[_-]([0-9]{4}[_-][0-9]{1,2}([_-][0-9]{1,2})?|[0-9]+)$`)

// tableStems keeps the separator in each prefix. Prefer a whole date so
// events_2025_12 and events_2026_1 share a group. If any sibling has an
// invalid date, keep the entire numbered series together instead.
func tableStems(tables []*schemaNode) []string {
	stems := make([]string, len(tables))
	byNumber := make(map[string]string)
	for i, table := range tables {
		name := table.tableName
		match := tableSuffix.FindStringIndex(name)
		if match == nil {
			continue
		}
		stem := name[:match[0]+1]
		if strings.IndexFunc(stem, unicode.IsLetter) == -1 {
			continue
		}
		numbered := name[:strings.LastIndexAny(name, "_-")+1]
		stems[i] = numbered
		if stem != numbered {
			date := strings.ReplaceAll(name[len(stem):], "_", "-")
			layout := "2006-1"
			if strings.Count(date, "-") == 2 {
				layout = "2006-1-2"
			}
			if _, err := time.Parse(layout, date); err != nil {
				stem = numbered
			}
		}
		if prev, ok := byNumber[numbered]; ok && prev != stem {
			stem = numbered
		}
		byNumber[numbered] = stem
	}
	for i, numbered := range stems {
		stems[i] = byNumber[numbered]
	}
	return stems
}

// groupTables puts a heading at the first member's position. Drivers use
// different collations, so members need not be adjacent. Keep the driver's
// order both within groups and among the remaining entries.
func groupTables(tables []*schemaNode) []*schemaNode {
	if len(tables) < minTableGroup {
		return tables
	}
	groups := make(map[string]*schemaNode)
	for i, stem := range tableStems(tables) {
		if stem == "" {
			continue
		}
		t := tables[i]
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
	tr.setExpanded(g, false)
	tr.rebuild(g)
	return true
}
