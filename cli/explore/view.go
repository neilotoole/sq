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

const betaLabel = "EARLY BETA"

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
	if m.help {
		return m.helpView()
	}
	pr := m.cfg.Pr
	f := browse.Frame{
		Pr: pr, Width: m.width, Height: m.height,
		FooterLabel: betaLabel,
		Title:       stringz.Printable(m.currentAddress()), Preview: m.detailView,
		PreviewFocused: m.focused == paneDetail, Notice: m.notice, Keys: m.helpKeys(), ShortHelp: shortHelp,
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
		rows = m.schema.rows(pr, f.NameLimit())
		if m.namesErr != nil {
			rows = []string{"  " + pr.Hint.Sprint("Unavailable")}
		}
		cursor, offset = m.schema.selected, &m.schema.offset
		if m.focused == paneDetail {
			f.Title = "▸ " + f.Title
		}
		if n := m.schema.selectedNode(); n != nil && n.kind == nodeColumn && m.preview == nil {
			f.Title += "." + stringz.Printable(n.label)
		}
		if m.preview != nil {
			label := "rows"
			if len(m.preview.rows) == 1 {
				label = "row"
			}
			f.Title += fmt.Sprintf("   ·   %d %s", len(m.preview.rows), label)
		}
		if f.Title == "" {
			f.Title = m.focusedSrc.Handle
		}
		if m.schema.loaded && len(m.schema.root.children) > 0 {
			f.Status = fmt.Sprintf("%d tables and views", len(m.schema.root.children))
		}
	}
	if m.filtering {
		f.Notice = "/" + pr.Name.Sprint(stringz.Printable(m.filter())) + "▏"
	} else if m.filter() != "" && f.Notice == "" {
		f.Notice = pr.Hint.Sprint("Filter  /"+stringz.Printable(m.filter())) + "   esc" + pr.Muted.Sprint(" clear")
	}
	return f.Content(rows, nil, cursor, offset)
}

var shortHelp = map[string]string{
	"↑/↓": "", "←/→": "", "/": "filter", "r": "rows", "y": "copy", "R": "reload", "?": "keys",
}

func (m *Model) helpKeys() []key.Binding {
	h := func(k, d string) key.Binding { return key.NewBinding(key.WithHelp(k, d)) }
	k := m.keys
	if m.filtering {
		return []key.Binding{h("enter", "apply"), h("esc", "clear")}
	}
	keys := []key.Binding{h("↑/↓", "up/down")}
	switch m.focused {
	case paneSources:
		if m.sources.selectedSource() != nil {
			keys = append(keys, h("enter", "tables"))
		}
		keys = append(keys, k.Filter)
	case paneSchema:
		keys = append(keys, h("←/→", "sources/details"))
		if n := m.schema.selectedNode(); n.expandable() {
			action := "expand"
			if n.expanded {
				action = "collapse"
			}
			keys = append(keys, h("enter", action))
		}
		keys = append(keys, k.Filter)
	case paneDetail:
		keys = []key.Binding{h("↑/↓", "scroll"), h("←/→", "pan"), k.Back}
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
	return append(keys, k.Help, k.Quit)
}

func (m *Model) helpView() string {
	pr := m.cfg.Pr
	lines := []string{"", "  " + pr.Header.Sprint("KEYS"), ""}
	for _, line := range [][2]string{
		{"↑/↓  k/j", "Move or scroll"},
		{"g/G  home/end", "First or last"},
		{"←/→  h/l", "Sources, tables, details"},
		{"tab  shift+tab", "Next or previous pane"},
		{"enter  space", "Open a source or expand/collapse"},
		{"/", "Filter the list, then enter to keep"},
		{"esc", "Clear filter or go back"},
		{"r", "Preview rows or run the query again"},
		{"←/→  h/l", "Pan across a row preview"},
		{"pgup/pgdown", "Scroll details by a page"},
		{"R", "Reload metadata"},
		{"y", "Copy the selected address"},
		{"q", "Quit and accept the selection"},
		{"ctrl+c", "Quit without selecting"},
	} {
		lines = append(lines, fmt.Sprintf("  %-16s", line[0])+pr.Muted.Sprint(line[1]))
	}
	lines = append(lines, "", " ?"+pr.Muted.Sprint(" back    "+betaLabel))
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, m.width, "…")
	}
	return strings.Join(lines[:min(max(m.height, 0), len(lines))], "\n")
}
