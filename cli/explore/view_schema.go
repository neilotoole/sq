package explore

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// schemaNodeKind identifies a node's role in the tree. It governs
// rendering, expansion, and what "open" means in the detail pane.
type schemaNodeKind int

const (
	nodeTable schemaNodeKind = iota
	nodeTableGroup
	nodeGroupColumns
	nodeColumn
	nodeGroupIndexes
	nodeIndex
	nodeGroupFK
	nodeFK
	nodeGroupUniques
	nodeUnique
)

// schemaNode is one row in the tree. Depth is relative to the table so
// filtering can hide table group headings without rebuilding the children.
type schemaNode struct {
	// table metadata back-reference for nodeTable. Set by setTableMeta.
	tableMeta *metadata.Table
	group     *schemaNode // For grouped tables only.

	// Identity for messages and detail-pane focus.
	tableName string // set on nodeTable and descendants.

	label string // rendered text, without depth indent.

	// Table groups have children immediately. Tables get them on expand.
	children []*schemaNode

	kind  schemaNodeKind
	depth int
	// member identifies a leaf within its group even when labels repeat.
	member int

	expanded bool
}

// schemaTree is the list of tables and their expandable groups.
type schemaTree struct {
	tables map[string]*schemaNode // Real tables and views, including hidden ones.

	handle       string
	restoreGroup string // Heading to restore when a reload finishes.

	// filter is the active case-insensitive substring filter; "" = none.
	filter string

	entries []*schemaNode // Top-level tables and group headings.
	visible []*schemaNode // Selectable rows after expansion and filtering.

	// selected is the visible-row index of the cursor.
	selected, offset int

	// loaded is true once setTableNames has been called.
	loaded bool
}

// setFilter narrows visible nodes to those whose label (or any
// descendant label) contains f (case-insensitive). Empty f clears.
func (tr *schemaTree) setFilter(f string) {
	current := tr.selectedNode()
	tr.filter = f
	if f == "" {
		if g := tr.enclosingGroup(current); g != nil {
			g.expanded = true
		}
	}
	tr.rebuild(current)
}

func newSchemaTree(handle string) *schemaTree {
	return &schemaTree{handle: handle}
}

// setTableNames replaces the list with unexpanded tables.
func (tr *schemaTree) setTableNames(names []string) {
	tr.tables = make(map[string]*schemaNode, len(names))
	tables := make([]*schemaNode, len(names))
	for i, name := range names {
		tables[i] = &schemaNode{kind: nodeTable, label: name, tableName: name}
		tr.tables[name] = tables[i]
	}
	tr.entries = groupTables(tables)
	tr.offset, tr.loaded = 0, true
	var current *schemaNode
	if tr.restoreGroup != "" {
		for _, n := range tr.entries {
			if n.kind == nodeTableGroup && n.label == tr.restoreGroup {
				current = n
				break
			}
		}
		tr.restoreGroup = ""
	}
	tr.rebuild(current)
}

// setTableMeta fills in an expanded table without moving the cursor
// when new rows appear above the selection.
func (tr *schemaTree) setTableMeta(tableName string, md *metadata.Table) {
	n := tr.table(tableName)
	if n == nil {
		return
	}
	n.tableMeta = md
	if !n.expanded {
		return
	}
	current := tr.selectedNode()
	n.children = buildTableChildren(md, 1)
	tr.rebuild(current)
}

// buildTableChildren builds the per-table child nodes from metadata.
// Empty groups are omitted.
func buildTableChildren(md *metadata.Table, depth int) []*schemaNode {
	if md == nil {
		return nil
	}
	out := []*schemaNode{}
	if len(md.Columns) > 0 {
		g := &schemaNode{
			kind:      nodeGroupColumns,
			label:     fmt.Sprintf("columns (%d)", len(md.Columns)),
			depth:     depth,
			tableName: md.Name,
		}
		for _, c := range md.Columns {
			g.children = append(g.children, &schemaNode{
				kind:      nodeColumn,
				label:     c.Name,
				depth:     depth + 1,
				tableName: md.Name,
			})
		}
		out = append(out, g)
	}
	if len(md.Indexes) > 0 {
		g := &schemaNode{
			kind:      nodeGroupIndexes,
			label:     fmt.Sprintf("indexes (%d)", len(md.Indexes)),
			depth:     depth,
			tableName: md.Name,
		}
		for _, i := range md.Indexes {
			g.children = append(g.children, &schemaNode{
				kind:      nodeIndex,
				label:     i.Name,
				depth:     depth + 1,
				tableName: md.Name,
			})
		}
		out = append(out, g)
	}
	if md.FK != nil && (len(md.FK.Outgoing) > 0 || len(md.FK.Incoming) > 0) {
		label := fmt.Sprintf("fk (%d↗ %d↙)", len(md.FK.Outgoing), len(md.FK.Incoming))
		g := &schemaNode{kind: nodeGroupFK, label: label, depth: depth, tableName: md.Name}
		for _, fk := range md.FK.Outgoing {
			g.children = append(g.children, &schemaNode{
				kind: nodeFK, label: "↗ " + fk.RefTable, depth: depth + 1, tableName: md.Name,
			})
		}
		for _, fk := range md.FK.Incoming {
			g.children = append(g.children, &schemaNode{
				kind: nodeFK, label: "↙ " + fk.Table, depth: depth + 1, tableName: md.Name,
			})
		}
		out = append(out, g)
	}
	if len(md.UniqueConstraints) > 0 {
		g := &schemaNode{
			kind:      nodeGroupUniques,
			label:     fmt.Sprintf("unique (%d)", len(md.UniqueConstraints)),
			depth:     depth,
			tableName: md.Name,
		}
		for _, uc := range md.UniqueConstraints {
			g.children = append(g.children, &schemaNode{
				kind:      nodeUnique,
				label:     uc.Name,
				depth:     depth + 1,
				tableName: md.Name,
			})
		}
		out = append(out, g)
	}
	for _, group := range out {
		for i, child := range group.children {
			child.member = i
		}
	}
	return out
}

func (tr *schemaTree) table(name string) *schemaNode {
	return tr.tables[name]
}

func (tr *schemaTree) selectTable(name string) bool {
	n := tr.table(name)
	if n == nil {
		return false
	}
	if n.group != nil {
		n.group.expanded = true
	}
	tr.rebuild(n)
	return true
}

// rebuild runs only when the tree or filter changes. Keep a matching
// table's subtree intact so opening it still reveals all its columns.
func (tr *schemaTree) rebuild(current *schemaNode) {
	tr.visible = tr.visible[:0]
	filter := strings.ToLower(tr.filter)
	var visit func(*schemaNode, bool)
	visit = func(n *schemaNode, matched bool) {
		// Search real names even when their group is collapsed. Leave the
		// heading out so the first match is immediately selectable.
		if n.kind == nodeTableGroup && filter != "" {
			for _, table := range n.children {
				visit(table, false)
			}
			return
		}
		matched = matched || strings.Contains(strings.ToLower(n.label), filter)
		if !matched && !matchesDescendant(n, filter) {
			return
		}
		tr.visible = append(tr.visible, n)
		if n.expanded {
			for _, child := range n.children {
				visit(child, matched)
			}
		}
	}
	for _, n := range tr.entries {
		visit(n, filter == "")
	}
	tr.selected = max(0, slices.Index(tr.visible, current))
}

func matchesDescendant(n *schemaNode, filter string) bool {
	for _, child := range n.children {
		if strings.Contains(strings.ToLower(child.label), filter) || matchesDescendant(child, filter) {
			return true
		}
	}
	return false
}

func (tr *schemaTree) visibleCount() int { return len(tr.visible) }

// selectedNode returns the visible node at tr.selected.
func (tr *schemaTree) selectedNode() *schemaNode {
	vs := tr.visible
	if len(vs) == 0 {
		return nil
	}
	if tr.selected >= len(vs) {
		tr.selected = len(vs) - 1
	}
	return vs[tr.selected]
}

// selectedTableName returns the nearest enclosing table's name, or "".
func (tr *schemaTree) selectedTableName() string {
	n := tr.selectedNode()
	if n == nil {
		return ""
	}
	return n.tableName
}

// move adjusts the cursor by delta (positive = down). Clamps to range.
func (tr *schemaTree) move(delta int) {
	maxIdx := tr.visibleCount() - 1
	if maxIdx < 0 {
		maxIdx = 0
	}
	tr.selected += delta
	if tr.selected < 0 {
		tr.selected = 0
	}
	if tr.selected > maxIdx {
		tr.selected = maxIdx
	}
}

func (n *schemaNode) expandable() bool {
	return n != nil && (n.kind == nodeTable || len(n.children) > 0)
}

func (n *schemaNode) expandAction() string {
	if n.expanded {
		return "collapse"
	}
	return "expand"
}

// toggleExpand shows the children once the table metadata is available.
func (tr *schemaTree) toggleExpand() {
	n := tr.selectedNode()
	if !n.expandable() {
		return
	}
	n.expanded = !n.expanded
	if n.expanded && n.kind == nodeTable && n.tableMeta != nil && len(n.children) == 0 {
		n.children = buildTableChildren(n.tableMeta, 1)
	}
	tr.rebuild(n)
}

func (tr *schemaTree) rows(pr *output.Printing, limit int) []string {
	if !tr.loaded {
		return []string{"  " + pr.Hint.Sprint("Loading…")}
	}
	nodes := tr.visible
	if len(nodes) == 0 {
		label := "No tables"
		if tr.filter != "" {
			label = "No matches"
		}
		return []string{"  " + pr.Hint.Sprint(label)}
	}
	rows := make([]string, len(nodes))
	for i, n := range nodes {
		if n.kind == nodeTableGroup {
			rows[i] = marker(i == tr.selected) + n.groupRow(pr, limit)
			continue
		}
		depth := n.depth
		if tr.filter == "" && tr.enclosingGroup(n) != nil {
			depth++
		}
		indent := strings.Repeat("  ", depth)
		label := ansi.Truncate(stringz.Printable(n.label), limit-len(indent), "…")
		text := pr.Name.Sprint(label)
		if n.depth == 1 {
			text = pr.Muted.Sprint(label)
		}
		if n.expanded {
			text += pr.Muted.Sprint(" ▾")
		}
		rows[i] = marker(i == tr.selected) + indent + text
	}
	return rows
}

// selectedDetail returns the enclosing table and the selected column, if any.
func (tr *schemaTree) selectedDetail() (*metadata.Table, *metadata.Column) {
	n := tr.selectedNode()
	if n == nil {
		return nil, nil
	}
	table := tr.table(n.tableName)
	if table == nil || table.tableMeta == nil {
		return nil, nil
	}
	if n.kind == nodeColumn {
		return table.tableMeta, table.tableMeta.Column(n.label)
	}
	return table.tableMeta, nil
}

func (tr *schemaTree) update(msg tea.KeyPressMsg, keys keyMap) {
	switch {
	case key.Matches(msg, keys.Down):
		tr.move(1)
	case key.Matches(msg, keys.Up):
		tr.move(-1)
	case key.Matches(msg, keys.Top):
		tr.selected = 0
	case key.Matches(msg, keys.Bottom):
		tr.selected = max(0, tr.visibleCount()-1)
	case key.Matches(msg, keys.Space, keys.Enter):
		tr.toggleExpand()
	}
}
