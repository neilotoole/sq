package explore

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// A visit belongs to one schema tree. Reloading or changing sources
// discards the tree along with its history and any pending jump.
type fkVisit struct {
	node                *schemaNode
	branches            map[*schemaNode]branchState
	filter              string
	pane                paneID
	offset, scroll, pan int
}

type branchState struct {
	children []*schemaNode
	expanded bool
}

type fkTarget struct {
	table    *schemaNode
	incoming *metadata.ForeignKey // Postgres only, until the declaring table is verified.
	column   string
	showKeys bool
}

func (tr *schemaTree) checkingFK() bool {
	return tr.pending != nil && tr.pending.incoming != nil
}

// interruptFollow cancels a pending jump on navigation and reports
// whether the jump itself consumed the key. Ignore unbound keys.
func (m *Model) interruptFollow(msg tea.KeyPressMsg) bool {
	k := m.keys
	navigating := key.Matches(msg, k.Refresh, k.Preview, k.Back, k.JumpBack, k.Tab, k.ShiftTab,
		k.Enter, k.Space, k.Up, k.Down, k.Left, k.Right, k.Top, k.Bottom) ||
		m.focused == paneSchema && key.Matches(msg, k.Filter) ||
		m.focused == paneDetail && (msg.Code == tea.KeyPgUp || msg.Code == tea.KeyPgDown)
	if !navigating {
		return false
	}
	// During verification, Enter is already in progress and Back cancels
	// the request without unwinding the previous jump.
	checking := m.schema.checkingFK()
	if checking {
		if key.Matches(msg, k.Enter) {
			return true
		}
		m.cancelTable()
	}
	m.schema.pending = nil
	return checking && key.Matches(msg, k.Back, k.JumpBack)
}

func fkRefName(fk *metadata.ForeignKey) string {
	name := fk.RefTable
	if fk.RefSchema != "" {
		name = fk.RefSchema + "." + name
	}
	if fk.RefCatalog != "" {
		name = fk.RefCatalog + "." + name
	}
	return name
}

func (tr *schemaTree) hasForeignKeys() bool {
	t := tr.selectedTable()
	if t == nil || t.tableMeta == nil || t.tableMeta.FK == nil {
		return false
	}
	fk := t.tableMeta.FK
	return len(fk.Outgoing)+len(fk.Incoming) > 0
}

func (tr *schemaTree) onForeignKey() bool {
	n := tr.selectedNode()
	return n != nil && n.kind == nodeFK
}

// reveal selects a leaf without opening unrelated groups. A filter can
// match just one descendant, so only choose a leaf the list will show.
func (tr *schemaTree) reveal(table *schemaNode, kind schemaNodeKind, match func(*schemaNode) bool) bool {
	filter := strings.ToLower(tr.filter)
	visible := func(n *schemaNode) bool { return strings.Contains(strings.ToLower(n.label), filter) }
	wasExpanded := table.expanded
	tr.setExpanded(table, true)
	for _, g := range table.children {
		if g.kind != kind {
			continue
		}
		all := visible(table) || visible(g)
		for _, child := range g.children {
			if (all || visible(child)) && match(child) {
				tr.setExpanded(g, true)
				tr.rebuild(child)
				return true
			}
		}
	}
	tr.setExpanded(table, wasExpanded)
	return false
}

func (m *Model) showForeignKeys() {
	tr := m.schema
	t := tr.selectedTable()
	if t == nil {
		return
	}
	if m.stopTable != nil {
		if tr.pending == nil {
			tr.pending = &fkTarget{table: t}
		}
		tr.pending.showKeys = true
		return
	}
	if !tr.hasForeignKeys() {
		if t.tableMeta != nil {
			m.notice = m.cfg.Pr.Hint.Sprint("No foreign keys for this table.")
		}
		return
	}
	// On a referencing column, start at its own outgoing key. Otherwise
	// start at the first visible key, including incoming references.
	match := func(*schemaNode) bool { return true }
	if current := tr.selectedNode(); current.kind == nodeColumn {
		out := t.tableMeta.FK.Outgoing
		want := m.fkName(current.label)
		references := func(fk *metadata.ForeignKey) bool {
			return slices.ContainsFunc(fk.Columns, func(col string) bool { return m.fkName(col) == want })
		}
		// A filter may hide this column's key while leaving others visible.
		if slices.ContainsFunc(out, references) {
			match = func(n *schemaNode) bool { return n.member < len(out) && references(out[n.member]) }
		}
	}
	if !tr.onForeignKey() && !tr.reveal(t, nodeGroupFK, match) {
		m.notice = m.cfg.Pr.Hint.Sprint("Foreign keys hidden by filter. Press esc to clear.")
		return
	}
	m.focused, m.scroll, m.pan = paneSchema, 0, 0
}

// A REFERENCES clause can use different casing from the catalog. Match
// the same engines as sq diff, which fold only ASCII letters.
func (m *Model) fkName(name string) string {
	typ := m.focusedSrc.Type
	if typ != drivertype.SQLite && typ != drivertype.Rqlite && typ != drivertype.DuckDB && typ != drivertype.Databricks {
		return name
	}
	// SQLite identifiers can contain bytes that aren't valid UTF-8.
	buf := []byte(name)
	for i, c := range buf {
		if c >= 'A' && c <= 'Z' {
			buf[i] += 'a' - 'A'
		}
	}
	return string(buf)
}

func (m *Model) fkTable(name string) *schemaNode {
	if t := m.schema.table(name); t != nil {
		return t
	}
	want := m.fkName(name)
	for _, t := range m.schema.ordered {
		if m.fkName(t.tableName) == want {
			return t
		}
	}
	return nil
}

// followForeignKey uses the same outgoing-then-incoming order as the
// tree. Multiple constraints can share the very same displayed label.
func (m *Model) followForeignKey() tea.Cmd {
	tr := m.schema
	n := tr.selectedNode()
	keys := tr.selectedTable().tableMeta.FK
	var target fkTarget
	var name string
	var cols []string
	if n.member < len(keys.Outgoing) {
		fk := keys.Outgoing[n.member]
		// Drivers omit qualifiers for references within the current schema.
		if fk.RefCatalog != "" || fk.RefSchema != "" {
			m.notice = m.cfg.Pr.Warning.Sprint("Foreign key points outside the current schema.")
			return nil
		}
		name, cols = fk.RefTable, fk.RefColumns
	} else {
		fk := keys.Incoming[n.member-len(keys.Outgoing)]
		if m.focusedSrc.Type == drivertype.Pg {
			target.incoming = fk
		}
		name, cols = fk.Table, fk.Columns
	}
	target.table = m.fkTable(name)
	if target.table == nil {
		m.notice = m.cfg.Pr.Warning.Sprint("! Table not found: " + stringz.Printable(name))
		return nil
	}
	if len(cols) == 1 {
		target.column = cols[0]
	}
	// A same-named local table might be unrelated. Keep the origin
	// selected for preview, copy and quit until we know the key is local.
	if target.incoming != nil && target.table.tableMeta == nil && m.fetcher != nil {
		tr.pending = &target
		return m.loadTable(target.table.tableName)
	}
	return m.visitForeignKey(&target, target.table.tableMeta)
}

func (m *Model) visitForeignKey(target *fkTarget, md *metadata.Table) tea.Cmd {
	tr := m.schema
	if target.incoming != nil {
		if !target.declaresKey(md) {
			m.notice = m.cfg.Pr.Warning.Sprint("Foreign key not found in the current schema.")
			return nil
		}
		target.incoming = nil
	}
	tr.history = append(tr.history, fkVisit{
		node: tr.selectedNode(), filter: tr.filter, offset: tr.offset, branches: make(map[*schemaNode]branchState),
		pane: m.focused, scroll: m.scroll, pan: m.pan,
	})
	m.focused, m.scroll, m.pan = paneSchema, 0, 0
	tr.filter = ""
	if md != nil && target.table.tableMeta == nil {
		tr.setTableMeta(target.table.tableName, md)
	}
	tr.selectTable(target.table.tableName)
	tr.pending = target
	cmd := m.syncTable()
	if target.table.tableMeta != nil {
		m.finishFollow()
	}
	return cmd
}

// finishFollow handles both cached targets (including self references)
// and metadata that arrives after the jump. Composite keys stay on the
// table because no one column represents the entire relationship.
func (m *Model) finishFollow() {
	tr := m.schema
	dest := tr.pending
	tr.pending = nil
	if dest == nil || dest.table != tr.selectedNode() || dest.table.tableMeta == nil || m.tableErr != nil {
		return
	}
	if dest.column != "" {
		want := m.fkName(dest.column)
		if !tr.reveal(dest.table, nodeGroupColumns, func(n *schemaNode) bool { return m.fkName(n.label) == want }) {
			m.notice = m.cfg.Pr.Warning.Sprint("! Column not found: " + stringz.Printable(dest.column))
		}
	}
	if dest.showKeys {
		m.showForeignKeys()
	}
}

// Incoming keys omit the declaring schema. Verify that the local table
// still declares the same key before following a cached Postgres link.
func (dest *fkTarget) declaresKey(md *metadata.Table) bool {
	if md == nil || md.FK == nil {
		return false
	}
	ref := dest.incoming
	for _, fk := range md.FK.Outgoing {
		if fk.Name == ref.Name && fk.RefTable == ref.RefTable && fk.RefSchema == "" && fk.RefCatalog == "" &&
			slices.Equal(fk.Columns, ref.Columns) && slices.Equal(fk.RefColumns, ref.RefColumns) {
			return true
		}
	}
	return false
}

func (m *Model) jumpBack() {
	tr := m.schema
	i := len(tr.history) - 1
	if i < 0 {
		return
	}
	prev := tr.history[i]
	tr.history = slices.Delete(tr.history, i, i+1)
	for n, state := range prev.branches {
		n.expanded, n.children = state.expanded, state.children
	}
	tr.filter, tr.offset = prev.filter, prev.offset
	tr.rebuild(prev.node)
	m.focused, m.scroll, m.pan = prev.pane, prev.scroll, prev.pan
	// The originating table was already loaded to show its foreign keys.
	m.syncTable()
}
