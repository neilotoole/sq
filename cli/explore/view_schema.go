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
	tables  map[string]*schemaNode // Real tables and views, including hidden ones.
	pending *fkTarget

	handle       string
	restoreGroup string // Heading to restore, retained if it disappeared on reload.

	// filter is the active case-insensitive substring filter; "" = none.
	filter string

	ordered []*schemaNode // Unique tables in driver order, used for filtering.
	entries []*schemaNode // Top-level tables and group headings.
	visible []*schemaNode // Selectable rows after expansion and filtering.
	history []fkVisit

	// selected is the visible-row index, or -1 after a group disappears.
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
			tr.setExpanded(g, true)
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
	tr.ordered = make([]*schemaNode, 0, len(names))
	for _, name := range names {
		// A temporary table can shadow a persistent one at the same address.
		if tr.tables[name] != nil {
			continue
		}
		n := &schemaNode{kind: nodeTable, label: name, tableName: name}
		if name == "" {
			n.label = `""`
		}
		tr.tables[name] = n
		tr.ordered = append(tr.ordered, n)
	}
	tr.entries = groupTables(tr.ordered)
	tr.offset, tr.loaded = 0, true
	var current *schemaNode
	if tr.restoreGroup != "" {
		for _, n := range tr.entries {
			if n.kind == nodeTableGroup && n.label == tr.restoreGroup {
				current = n
				tr.restoreGroup = ""
				break
			}
		}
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
	tr.rememberBranch(n)
	n.children = n.buildTableChildren()
	tr.rebuild(current)
}

// buildTableChildren builds the per-table child nodes from metadata.
// Empty groups are omitted.
func (n *schemaNode) buildTableChildren() []*schemaNode {
	md := n.tableMeta
	depth := n.depth + 1
	if md == nil {
		return nil
	}
	out := []*schemaNode{}
	if len(md.Columns) > 0 {
		g := &schemaNode{
			kind:      nodeGroupColumns,
			label:     fmt.Sprintf("columns (%d)", len(md.Columns)),
			depth:     depth,
			tableName: n.tableName,
		}
		for _, c := range md.Columns {
			g.children = append(g.children, &schemaNode{
				kind:      nodeColumn,
				label:     c.Name,
				depth:     depth + 1,
				tableName: n.tableName,
			})
		}
		out = append(out, g)
	}
	if len(md.Indexes) > 0 {
		g := &schemaNode{
			kind:      nodeGroupIndexes,
			label:     fmt.Sprintf("indexes (%d)", len(md.Indexes)),
			depth:     depth,
			tableName: n.tableName,
		}
		for _, i := range md.Indexes {
			g.children = append(g.children, &schemaNode{
				kind:      nodeIndex,
				label:     i.Name,
				depth:     depth + 1,
				tableName: n.tableName,
			})
		}
		out = append(out, g)
	}
	if md.FK != nil && (len(md.FK.Outgoing) > 0 || len(md.FK.Incoming) > 0) {
		label := fmt.Sprintf("fk (%d↗ %d↙)", len(md.FK.Outgoing), len(md.FK.Incoming))
		g := &schemaNode{kind: nodeGroupFK, label: label, depth: depth, tableName: n.tableName}
		for _, fk := range md.FK.Outgoing {
			g.children = append(g.children, &schemaNode{
				kind: nodeFK, label: "↗ " + fkRefName(fk), depth: depth + 1, tableName: n.tableName,
			})
		}
		for _, fk := range md.FK.Incoming {
			g.children = append(g.children, &schemaNode{
				kind: nodeFK, label: "↙ " + fk.Table, depth: depth + 1, tableName: n.tableName,
			})
		}
		out = append(out, g)
	}
	if len(md.UniqueConstraints) > 0 {
		g := &schemaNode{
			kind:      nodeGroupUniques,
			label:     fmt.Sprintf("unique (%d)", len(md.UniqueConstraints)),
			depth:     depth,
			tableName: n.tableName,
		}
		for _, uc := range md.UniqueConstraints {
			g.children = append(g.children, &schemaNode{
				kind:      nodeUnique,
				label:     uc.Name,
				depth:     depth + 1,
				tableName: n.tableName,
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
		tr.setExpanded(n.group, true)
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
	// Groups can straddle unrelated names. Search the original list so the
	// first match is independent of which groups happen to be expanded.
	roots := tr.entries
	if filter != "" {
		roots = tr.ordered
	}
	for _, n := range roots {
		visit(n, filter == "")
	}
	if tr.restoreGroup != "" {
		if filter == "" || len(tr.visible) == 0 {
			tr.selected = -1
			return
		}
		tr.restoreGroup = ""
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
	if len(vs) == 0 || tr.selected < 0 {
		return nil
	}
	if tr.selected >= len(vs) {
		tr.selected = len(vs) - 1
	}
	return vs[tr.selected]
}

// selectedTable returns the enclosing table, including tables with empty
// names. Group headings and missing selections have no table.
func (tr *schemaTree) selectedTable() *schemaNode {
	n := tr.selectedNode()
	if n == nil || n.kind == nodeTableGroup {
		return nil
	}
	return tr.table(n.tableName)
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
	tr.setExpanded(n, !n.expanded)
	tr.rebuild(n)
}

func (tr *schemaTree) rememberBranch(n *schemaNode) {
	if len(tr.history) > 0 {
		// Record only the branches touched since the last jump. A newly
		// built subtree can change filter matches even after it's collapsed.
		prev := tr.history[len(tr.history)-1].branches
		if _, ok := prev[n]; !ok {
			prev[n] = branchState{expanded: n.expanded, children: n.children}
		}
	}
}

func (tr *schemaTree) setExpanded(n *schemaNode, expanded bool) {
	tr.rememberBranch(n)
	n.expanded = expanded
	if n.expanded && n.kind == nodeTable && n.tableMeta != nil && n.children == nil {
		n.children = n.buildTableChildren()
	}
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
		width := max(1, limit-len(indent))
		tail := "…"
		if n.group != nil {
			// Keep the distinguishing number or date, even in a narrow list.
			suffix := strings.TrimPrefix(n.label, strings.TrimSuffix(n.group.label, "*"))
			tail += suffix[max(0, len(suffix)-width+1):]
		}
		label := ansi.Truncate(stringz.Printable(n.label), width, tail)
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
	table := tr.selectedTable()
	if table == nil || table.tableMeta == nil {
		return nil, nil
	}
	if n := tr.selectedNode(); n.kind == nodeColumn {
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
	if tr.selectedNode() != nil {
		tr.restoreGroup = ""
	}
}
