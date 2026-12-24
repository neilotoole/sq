package explore

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

const (
	minWidth  = 60
	minHeight = 12
)

func marker(selected bool) string {
	if selected {
		return "▸ "
	}
	return "  "
}

// View implements tea.Model.
func (m *Model) View() tea.View {
	v := tea.NewView(m.content())
	v.AltScreen = true
	return v
}

func (m *Model) content() string {
	if m.tooSmall() {
		return m.resizeView()
	}
	if m.help {
		return m.helpView()
	}
	layout := m.loads.layout
	if layout == nil {
		panes := m.layout()
		layout = &panes
		if m.loads.tick != nil {
			m.loads.layout = layout
		}
	}
	return layout.WithNotice(m.footerNotice())
}

func (m *Model) tooSmall() bool {
	return m.width < minWidth || m.height < minHeight
}

func (m *Model) resizeView() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}

	pr := m.cfg.Pr
	quit := "q" + pr.Muted.Sprint(" quit")
	if m.width >= 22 {
		quit += "   ctrl+c" + pr.Muted.Sprint(" cancel")
	}
	prompt := []string{
		pr.Header.Sprint("Terminal too small"),
		"",
		pr.Muted.Sprint("Current   ") + fmt.Sprintf("%d × %d", m.width, m.height),
		pr.Muted.Sprint("Minimum   ") + fmt.Sprintf("%d × %d", minWidth, minHeight),
		"",
		"Resize to continue",
		quit,
	}
	if m.height < len(prompt) || m.width < 18 {
		size := fmt.Sprintf("%d×%d", minWidth, minHeight)
		if m.width >= 15 {
			size = "Resize to " + size
		}
		prompt = []string{size, quit}
		if m.height == 1 {
			prompt = []string{size + "   " + quit}
		}
	}

	// Center the prompt as a block, keeping the two sizes aligned.
	var width int
	for _, line := range prompt {
		width = max(width, ansi.StringWidth(line))
	}
	pad := strings.Repeat(" ", max(0, (m.width-width)/2))
	lines := make([]string, m.height)
	top := (m.height - len(prompt)) / 2
	for i, line := range prompt {
		if line != "" {
			lines[top+i] = pad + ansi.Truncate(line, m.width, "")
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) footerNotice() string {
	pr := m.cfg.Pr
	switch {
	case m.filtering:
		return m.progressNotice("/" + pr.Name.Sprint(stringz.Printable(m.filter())) + "▏")
	case m.notice != "":
		return m.progressNotice(m.notice)
	case m.preview != nil:
		return m.progressNotice(m.preview.notice(m.width - 3))
	}
	// Table metadata can still be loading after the table names arrive.
	// Give that work priority over the confirmation and any saved filter.
	if status := m.progressNotice(""); status != "" {
		return status
	}
	switch {
	case m.reloading:
		return pr.Hint.Sprint("Reloading " + stringz.Printable(m.focusedSrc.Handle) + "…")
	case m.reloaded:
		return pr.Success.Sprint("✓") + pr.Hint.Sprint(" Reloaded tables for "+stringz.Printable(m.focusedSrc.Handle))
	case m.filter() != "":
		return pr.Hint.Sprint("Filter  /"+stringz.Printable(m.filter())) + "   esc" + pr.Muted.Sprint(" clear")
	}
	return ""
}

func (m *Model) layout() browse.Layout {
	pr := m.cfg.Pr
	f := browse.Frame{
		Pr: pr, Width: m.width, Height: m.height,
		Title: stringz.Printable(m.currentAddress()), Preview: m.detailView,
		PreviewFocused: m.focused == paneDetail, Keys: m.helpKeys(), ShortHelp: shortHelp,
	}
	var rows []string
	var cursor int
	var offset *int
	if m.focused == paneSources {
		f.Header = "SOURCES"
		rows = m.sources.rows(pr, f.NameLimit())
		cursor, offset = m.sources.selected, &m.sources.offset
		if s := m.sources.selectedSource(); s != nil {
			f.Status = string(s.Type)
		}
	} else {
		f.Header = "TABLES"
		limit := f.NameLimit()
		if m.preview != nil {
			// While navigating rows, give long table names less space.
			limit = min(limit, max(8, m.width/5))
			f.MinPreviewWidth = 32
		}
		rows = m.schema.rows(pr, limit)
		if m.namesErr != nil {
			rows = []string{"  " + pr.Hint.Sprint("Unavailable")}
		}
		cursor, offset = max(0, m.schema.selected), &m.schema.offset
		n := m.schema.selectedNode()
		if label := m.schema.groupLabel(); label != "" {
			f.Title = stringz.Printable(m.focusedSrc.Handle + " · " + label)
		} else if n != nil && n.tableName == "" {
			f.Title = stringz.Printable(m.focusedSrc.Handle) + `.""`
		}
		if n != nil && n.kind == nodeColumn && m.preview == nil {
			f.Title += "." + stringz.Printable(n.label)
		}
		if m.preview != nil && m.preview.err == nil && len(m.preview.rows) > 0 {
			f.TitleSuffix = m.preview.summary(m.cfg.PreviewRows, m.width-2)
		}
		if f.Title == "" {
			f.Title = m.focusedSrc.Handle
		}
		if m.focused == paneDetail {
			f.Title = "▸ " + f.Title
		}
		if len(m.schema.tables) > 0 {
			f.Status = fmt.Sprintf("%d tables and views", len(m.schema.tables))
		}
	}
	return f.Layout(rows, nil, cursor, offset)
}

var shortHelp = map[string]string{
	"↑/↓": "", "←/→": "", "r": "rows", "y": "copy", "R": "reload", "c": "copy",
	"f": "FKs",
}

func (m *Model) helpKeys() []key.Binding {
	h := func(k, d string) key.Binding { return key.NewBinding(key.WithHelp(k, d)) }
	k := m.keys
	if m.filtering {
		return []key.Binding{h("enter", "apply"), h("esc", "clear")}
	}
	keys := []key.Binding{h("↑/↓", "up/down")}
	help, quit := k.Help, k.Quit
	width := m.width
	var links []key.Binding
	if m.focused != paneSources && m.preview == nil {
		if m.schema.onForeignKey() {
			links = append(links, h("enter", "follow"))
			width -= len(" follow")
		} else if m.schema.hasForeignKeys() {
			links = append(links, k.FK)
			width -= len(" f FKs")
		}
		if len(m.schema.history) > 0 {
			links = append(links, k.JumpBack)
			width -= len(" b back")
		}
	}
	switch m.focused {
	case paneSources:
		if m.sources.selectedSource() != nil {
			keys = append(keys, h("enter", "tables"))
		}
		keys = append(keys, k.Filter)
	case paneSchema:
		n := m.schema.selectedNode()
		member := m.schema.filter == "" && m.schema.enclosingGroup(n) != nil
		// Budget for the compact shortcuts so preview and copy stay visible.
		if !member {
			width += len(" esc collapse")
		}
		if width < 60 {
			keys = []key.Binding{h("↑↓←→", "")}
			help, quit = h("?", ""), h("q", "")
		} else {
			keys = append(keys, h("←/→", "sources/details"))
		}
		if n.expandable() {
			action := n.expandAction()
			if width < 68 {
				action = ""
			}
			keys = append(keys, h("enter", action))
		}
		keys = append(keys, links...)
		filter := k.Filter
		if (member || len(links) > 0) && width <= 80 {
			filter = h("/", "")
		}
		keys = append(keys, filter)
		if member {
			action := "collapse group"
			if width < 80 {
				action = "collapse"
			}
			keys = append(keys, h("esc", action))
		}
	case paneDetail:
		if p := m.preview; p != nil {
			back := k.Back
			if p.query != "" {
				back = h("esc", "clear")
			} else if p.loading(m.cfg.PreviewRows) {
				back = h("esc", "cancel")
			}
			switch {
			case p.mode == previewFind:
				return []key.Binding{h("enter", "keep"), h("esc", "clear")}
			case p.mode == previewCopy:
				return []key.Binding{h("esc", "cancel"), k.Quit}
			case p.err != nil || p.done && len(p.rows) == 0:
				return []key.Binding{k.Preview, back, k.Help, k.Quit}
			case len(p.rows) == 0:
				return []key.Binding{back, h("/", "find"), k.Help, k.Quit}
			case p.inspecting:
				return []key.Binding{h("↑/↓", "scroll"), k.CopyData, k.Back, k.Help, k.Quit}
			default:
				return []key.Binding{
					h("↑↓←→", "move"), h("enter", "value"), h("/", "find"), k.CopyData,
					k.Freeze, back, k.Help, k.Quit,
				}
			}
		}
		keys = []key.Binding{h("↑/↓", "scroll"), h("←/→", "pan"), k.Back}
		keys = append(keys, links...)
	}
	if m.focusedTbl != "" {
		keys = append(keys, k.Preview)
	}
	if m.currentAddress() != "" {
		keys = append(keys, k.Copy)
	}
	if m.focused != paneDetail && m.sources.selectedSource() != nil {
		keys = append(keys, k.Refresh)
	}
	return append(keys, help, quit)
}

func (m *Model) helpView() string {
	pr := m.cfg.Pr
	lines := []string{"", "  " + pr.Header.Sprint("KEYS"), ""}
	bindings := [][2]string{
		{"↑/↓  k/j", "Move or scroll"},
		{"g/G  home/end", "First or last"},
		{"←/→  h/l", "Sources, tables, details"},
		{"tab  shift+tab", "Next or previous pane"},
		{"enter  space", "Open a source or expand/collapse"},
		{"f", "Show the table's foreign keys"},
		{"enter", "Follow the selected foreign key"},
		{"b", "Return to the previous foreign key"},
		{"/", "Filter the list, then enter to keep"},
		{"esc", "Clear filter, collapse group or go back"},
		{"r", "Preview rows or run the query again"},
		{"?", "Show preview keys while viewing rows"},
		{"pgup/pgdown", "Scroll details by a page"},
		{"R", "Reload metadata"},
		{"y", "Copy the selected address"},
		{"q", "Quit and accept the selection"},
		{"ctrl+c", "Quit without selecting"},
	}
	if m.preview != nil {
		lines[1] = "  " + pr.Header.Sprint("PREVIEW KEYS") + "   " + pr.Muted.Sprint("Fetched rows only")
		bindings = [][2]string{
			{"↑↓←→  kjhl", "Move between cells"},
			{"g/G  home/end", "First or last row"},
			{"pgup/pgdown", "Scroll by a page"},
			{"1-9  0", "Freeze first N columns or unfreeze"},
			{"enter  space", "Inspect the full value or return"},
			{"t", "Cycle compact, plain and hidden types"},
			{"/", "Find a value, then enter to keep"},
			{"n  N", "Next or previous match"},
			{"a  d", "Sort column ascending or descending"},
			{"u", "Restore original row order"},
			{"c", "Copy a cell, row or column"},
			{"y", "Copy the table address"},
			{"r", "Fetch rows again"},
			{"R", "Reload metadata"},
			{"esc", "Close value, clear search or go back"},
			{"q", "Quit and accept the selection"},
			{"ctrl+c", "Quit without selecting"},
		}
	}
	for _, line := range bindings {
		lines = append(lines, fmt.Sprintf("  %-16s", line[0])+pr.Muted.Sprint(line[1]))
	}
	lines = append(lines, "", " ?"+pr.Muted.Sprint(" back"))
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, m.width, "…")
	}
	return strings.Join(lines[:min(max(m.height, 0), len(lines))], "\n")
}
