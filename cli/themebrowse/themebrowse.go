// Package themebrowse implements "sq config theme browse": an interactive
// list of themes, with a live preview of sq's output in the highlighted
// theme.
package themebrowse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// Item is a theme in the browser's list.
type Item struct {
	// Name is the theme name.
	Name string

	// Unusable, if non-empty, is why the theme can't be used, such as
	// "broken". The theme is listed, but can't be chosen or previewed.
	Unusable string

	// Active is true for the active theme.
	Active bool
}

// Config configures the browser.
type Config struct {
	// Pr styles the browser's own text: the list and the help line.
	Pr *output.Printing

	// Status describes the terminal, such as "Terminal: dark background,
	// truecolor". It's shown muted after the key help.
	Status string

	// Preview returns the preview for Items[i]: sq's output styled with that
	// theme. It's called at most once per item.
	Preview func(i int) string

	// Items are the themes to list.
	Items []Item
}

// Run runs the browser on in and out until the user chooses a theme or
// quits. It returns the chosen theme's name, or empty if the user quit.
func Run(ctx context.Context, in io.Reader, out io.Writer, cfg Config) (string, error) {
	m := newModel(cfg)
	// sq has already fitted the preview's colors to the terminal, so Bubble
	// Tea passes them through as they are.
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out),
		tea.WithColorProfile(colorprofile.TrueColor))
	final, err := p.Run()
	if err != nil {
		if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
			return "", errz.Err(ctx.Err())
		}
		return "", errz.Wrap(err, "theme browser")
	}
	fm, ok := final.(*model)
	if !ok {
		return "", errz.Errorf("theme browser: unexpected model %T", final)
	}
	return fm.chosen, nil
}

type keyMap struct {
	Up     key.Binding
	Down   key.Binding
	Top    key.Binding
	Bottom key.Binding
	Choose key.Binding
	Quit   key.Binding
}

func defaultKeys() keyMap {
	return keyMap{
		Up:     key.NewBinding(key.WithKeys("k", "up"), key.WithHelp("↑/k", "up")),
		Down:   key.NewBinding(key.WithKeys("j", "down"), key.WithHelp("↓/j", "down")),
		Top:    key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g", "top")),
		Bottom: key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom")),
		Choose: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "use theme")),
		Quit:   key.NewBinding(key.WithKeys("q", "esc", "ctrl+c"), key.WithHelp("q", "quit")),
	}
}

type model struct {
	previews map[int]string
	chosen   string
	keys     keyMap
	cfg      Config
	cursor   int
	offset   int
	width    int
	height   int
}

func newModel(cfg Config) *model {
	m := &model{
		cfg:      cfg,
		keys:     defaultKeys(),
		previews: map[int]string{},
		width:    80,
		height:   24,
	}
	for i, it := range cfg.Items {
		if it.Active {
			m.cursor = i
		}
	}
	return m
}

// Init implements tea.Model.
func (m *model) Init() tea.Cmd {
	return nil
}

// Update implements tea.Model.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		n := len(m.cfg.Items)
		switch {
		case key.Matches(msg, m.keys.Quit):
			return m, tea.Quit
		case key.Matches(msg, m.keys.Up):
			if m.cursor > 0 {
				m.cursor--
			}
		case key.Matches(msg, m.keys.Down):
			if m.cursor < n-1 {
				m.cursor++
			}
		case key.Matches(msg, m.keys.Top):
			m.cursor = 0
		case key.Matches(msg, m.keys.Bottom):
			m.cursor = max(n-1, 0)
		case key.Matches(msg, m.keys.Choose):
			if n > 0 && m.cfg.Items[m.cursor].Unusable == "" {
				m.chosen = m.cfg.Items[m.cursor].Name
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

// View implements tea.Model.
func (m *model) View() tea.View {
	v := tea.NewView(m.content())
	v.AltScreen = true
	return v
}

const (
	// maxGap and minGap bound the number of columns between the list and the
	// preview, with the rule in the middle. The gap shrinks from maxGap to
	// leave the preview at least minPreview columns.
	maxGap, minGap = 7, 3
	minPreview     = 56
)

// content returns the screen content: a blank row, the headers, the list
// and the preview side by side, and the help line.
func (m *model) content() string {
	if len(m.cfg.Items) == 0 {
		return "No themes.\n"
	}
	pr := m.cfg.Pr
	const listHeader, previewHeader = "THEMES", "PREVIEW"

	help := m.helpLine()
	// Rows between the blank top row and the help line, and of those, the
	// rows below the header row and the blank row under it.
	height := max(m.height-2, 3)
	bodyHeight := height - 2

	list := m.listView(bodyHeight)
	listWidth := len(listHeader) + 2
	for _, line := range list {
		listWidth = max(listWidth, ansi.StringWidth(line))
	}

	gap := maxGap
	for gap > minGap && m.width-listWidth-gap < minPreview {
		gap--
	}
	avail := m.width - listWidth - gap

	if avail < 10 {
		// No room for the preview.
		rows := append([]string{"  " + pr.Header.Sprint(listHeader), ""}, list...)
		return "\n" + strings.Join(rows, "\n") + strings.Repeat("\n", height-len(rows)+1) + help
	}
	preview := m.previewView(avail, bodyHeight)

	left := (gap - 1) / 2
	rule := strings.Repeat(" ", left) + pr.Muted.Sprint("│") + strings.Repeat(" ", gap-1-left)
	noRule := strings.Repeat(" ", gap)
	pad := func(s string) string {
		return s + strings.Repeat(" ", max(listWidth-ansi.StringWidth(s), 0))
	}

	// The rule runs from the header row to the end of the longer pane.
	ruleRows := 2 + max(len(list), len(preview))
	rows := make([]string, 0, height)
	rows = append(rows, pad("  "+pr.Header.Sprint(listHeader))+rule+pr.Header.Sprint(previewHeader), pad("")+rule)
	for i := range bodyHeight {
		var l, p string
		if i < len(list) {
			l = list[i]
		}
		if i < len(preview) {
			p = preview[i]
		}
		sep := noRule
		if 2+i < ruleRows {
			sep = rule
		}
		rows = append(rows, pad(l)+sep+p)
	}

	var sb strings.Builder
	sb.WriteString("\n")
	for _, row := range rows {
		sb.WriteString(strings.TrimRight(row, " ") + "\n")
	}
	return sb.String() + help
}

// listView returns the rows of the list of themes, scrolled so that the
// cursor is within the height rows shown.
func (m *model) listView(height int) []string {
	pr := m.cfg.Pr
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+height {
		m.offset = m.cursor - height + 1
	}

	nameWidth := 0
	for _, it := range m.cfg.Items {
		nameWidth = max(nameWidth, len(it.Name)+1)
	}

	end := min(m.offset+height, len(m.cfg.Items))
	rows := make([]string, 0, end-m.offset)
	for i := m.offset; i < end; i++ {
		it := m.cfg.Items[i]
		marker := "  "
		if i == m.cursor {
			marker = "▸ "
		}
		name, mark := pr.Name.Sprint(it.Name), " "
		switch {
		case it.Unusable != "":
			name = pr.Muted.Sprint(it.Name)
		case it.Active:
			name, mark = pr.Active.Sprint(it.Name), pr.Muted.Sprint("*")
		}
		row := marker + name + mark
		if it.Unusable != "" {
			pad := strings.Repeat(" ", nameWidth-len(it.Name)-1)
			row += pad + " " + pr.Warning.Sprint(it.Unusable)
		}
		rows = append(rows, row)
	}
	return rows
}

// previewView returns the rows of the preview of the item at the cursor,
// cut to fit width columns and height rows.
func (m *model) previewView(width, height int) []string {
	it := m.cfg.Items[m.cursor]
	var text string
	if it.Unusable != "" {
		text = m.cfg.Pr.Warning.Sprint(it.Name + ": " + it.Unusable)
	} else {
		var ok bool
		if text, ok = m.previews[m.cursor]; !ok {
			text = m.cfg.Preview(m.cursor)
			m.previews[m.cursor] = text
		}
	}

	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "…")
	}
	return lines
}

// helpLine returns the key help, muted, with the key that chooses a theme
// in bold.
func (m *model) helpLine() string {
	pr := m.cfg.Pr
	bold := fmt.Sprint
	if !pr.IsMonochrome() {
		bold = colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrBold}).Sprint
	}

	var sb strings.Builder
	sb.WriteString(" ")
	for i, b := range []key.Binding{m.keys.Up, m.keys.Down, m.keys.Choose, m.keys.Quit} {
		if i > 0 {
			sb.WriteString("   ")
		}
		h := b.Help()
		k := pr.Muted.Sprint(h.Key)
		if i == 2 {
			k = bold(h.Key)
		}
		sb.WriteString(k + pr.Muted.Sprint(" "+h.Desc))
	}
	status := pr.Muted.Sprint("        " + m.cfg.Status)
	if m.cfg.Status != "" && ansi.StringWidth(sb.String()+status) <= m.width {
		// Only if it fits: the keys matter more.
		sb.WriteString(status)
	}
	return sb.String()
}
