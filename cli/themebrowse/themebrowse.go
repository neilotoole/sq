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
	"github.com/neilotoole/sq/libsq/core/errz"
)

// Item is a theme in the browser's list.
type Item struct {
	// Name is the theme name.
	Name string

	// Title is the theme's display name, shown over its preview. If empty,
	// Name is shown.
	Title string

	// Description is the theme's description, shown wrapped at the top of
	// its preview.
	Description string

	// Unusable, if non-empty, is a short word for why the theme can't be
	// used, such as "broken", shown next to it in the list. The theme can't
	// be chosen, and its preview shows Problem instead of examples.
	Unusable string

	// Problem is the full reason an Unusable theme can't be used, such as
	// the error from loading it. It's shown wrapped at the top of the
	// preview, in the error style.
	Problem string

	// Active is true for the active theme.
	Active bool

	// User is true for a user theme. User themes are listed after the
	// built-in themes, under a "user" subheading; Items must be in that
	// order.
	User bool
}

// Config configures the browser.
type Config struct {
	// Pr styles the browser's own text: the list and the help line.
	Pr *output.Printing

	// Status describes the terminal, such as "Terminal: dark background,
	// truecolor". It's shown muted after the key help.
	Status string

	// Preview returns the body of the preview pane for Items[i]: the theme's
	// details and, for a usable theme, sq's output styled with it. The
	// browser draws the pane's header row (the theme's title), and above the
	// body the description, or for an Unusable theme its Problem. Preview is
	// called at most once per item.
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
	// preview, with the rule in the middle (or a column left of it, for an
	// even gap). The gap shrinks from maxGap to leave the preview at least
	// minPreview columns.
	maxGap, minGap = 8, 3
	minPreview     = 56

	// rightMargin is the number of columns kept empty at the right edge, so
	// that wrapped and cut lines don't touch it.
	rightMargin = 2
)

// content returns the screen content: a blank row, the headers, the list
// and the preview side by side, two blank rows, and the help line.
func (m *model) content() string {
	if len(m.cfg.Items) == 0 {
		return "No themes.\n"
	}
	pr := m.cfg.Pr
	const listHeader = "THEMES"

	help := m.helpLine()
	// Rows between the blank top row and the two blank rows above the help
	// line, and of those, the rows below the header row and the blank row
	// under it.
	height := max(m.height-4, 3)
	bodyHeight := height - 2

	all, isItem, cursorRow := m.listRows()
	// The width comes from every row, not only the visible ones, so the
	// divider doesn't move as the list scrolls.
	listWidth := len(listHeader) + 2
	for _, line := range all {
		listWidth = max(listWidth, ansi.StringWidth(line))
	}
	list := m.scroll(all, isItem, cursorRow, bodyHeight)

	gap := maxGap
	for gap > minGap && m.width-listWidth-gap-rightMargin < minPreview {
		gap--
	}
	avail := m.width - listWidth - gap - rightMargin

	if avail < 10 {
		// No room for the preview.
		rows := append([]string{"  " + pr.Header.Sprint(listHeader), ""}, list...)
		return "\n" + strings.Join(rows, "\n") + strings.Repeat("\n", height-len(rows)+3) + help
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
	rows = append(rows, pad("  "+pr.Header.Sprint(listHeader))+rule+pr.Header.Sprint(m.title()), pad("")+rule)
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
	return sb.String() + "\n\n" + help
}

// title returns the display name of the item at the cursor.
func (m *model) title() string {
	it := m.cfg.Items[m.cursor]
	if it.Title != "" {
		return it.Title
	}
	return it.Name
}

// listRows returns every row of the list of themes, whether each row is a
// theme (rather than a blank row or subheading), and the index of the
// cursor's row. User themes follow the built-in themes, after a blank row and
// a "user" subheading.
func (m *model) listRows() (rows []string, isItem []bool, cursorRow int) {
	pr := m.cfg.Pr
	nameWidth := 0
	for _, it := range m.cfg.Items {
		nameWidth = max(nameWidth, len(it.Name)+1)
	}

	for i, it := range m.cfg.Items {
		if it.User && (i == 0 || !m.cfg.Items[i-1].User) {
			if i > 0 {
				rows, isItem = append(rows, ""), append(isItem, false)
			}
			rows, isItem = append(rows, "  "+pr.Muted.Sprint("user")), append(isItem, false)
		}
		marker := "  "
		if i == m.cursor {
			marker, cursorRow = "▸ ", len(rows)
		}
		// An unusable theme's name keeps the normal style: the word next to
		// it, in the error style, marks it.
		name, mark := pr.Name.Sprint(it.Name), " "
		if it.Active && it.Unusable == "" {
			name, mark = pr.Active.Sprint(it.Name), pr.Muted.Sprint("*")
		}
		row := marker + name + mark
		if it.Unusable != "" {
			pad := strings.Repeat(" ", nameWidth-len(it.Name)-1)
			row += pad + " " + pr.Error.Sprint(it.Unusable)
		}
		rows, isItem = append(rows, row), append(isItem, true)
	}

	return rows, isItem, cursorRow
}

// scroll returns the height rows of rows to show, scrolled so that the
// cursor's row is among them. If the list doesn't fit, a muted row at either
// end, such as "↓ 6 more", counts the themes out of view that way; isItem
// says which rows are themes.
func (m *model) scroll(rows []string, isItem []bool, cursorRow, height int) []string {
	if len(rows) <= height {
		m.offset = 0
		return rows
	}
	if height < 3 {
		// No room for the indicators.
		m.offset = min(max(m.offset, cursorRow-height+1), cursorRow)
		return rows[m.offset:min(m.offset+height, len(rows))]
	}

	// Rows for the list itself: height, less a row for each indicator
	// shown. The indicators depend on the offset, and the offset on the
	// rows available, so settle them together.
	var inner int
	for range 4 {
		top := m.offset > 0
		inner = height
		if top {
			inner--
		}
		if m.offset+inner < len(rows) {
			inner--
		}
		switch {
		case cursorRow < m.offset:
			m.offset = cursorRow
		case cursorRow >= m.offset+inner:
			m.offset = cursorRow - inner + 1
		default:
			return m.withIndicators(rows, isItem, inner)
		}
	}
	return m.withIndicators(rows, isItem, inner)
}

// withIndicators returns inner rows of rows from m.offset, with the "↑ N
// more" and "↓ N more" rows where themes are out of view.
func (m *model) withIndicators(rows []string, isItem []bool, inner int) []string {
	count := func(from, to int) (n int) {
		for _, item := range isItem[from:to] {
			if item {
				n++
			}
		}
		return n
	}
	end := min(m.offset+inner, len(rows))
	var out []string
	if m.offset > 0 {
		out = append(out, "  "+m.cfg.Pr.Muted.Sprint(fmt.Sprintf("↑ %d more", count(0, m.offset))))
	}
	out = append(out, rows[m.offset:end]...)
	if end < len(rows) {
		out = append(out, "  "+m.cfg.Pr.Muted.Sprint(fmt.Sprintf("↓ %d more", count(end, len(rows)))))
	}
	return out
}

// previewView returns the rows of the preview of the item at the cursor,
// cut to fit width columns and height rows.
func (m *model) previewView(width, height int) []string {
	it := m.cfg.Items[m.cursor]
	text, ok := m.previews[m.cursor]
	if !ok {
		text = m.cfg.Preview(m.cursor)
		m.previews[m.cursor] = text
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")

	// The description, or for an unusable theme the problem, is prose: wrap
	// it to the pane, rather than cut it.
	top := it.Description
	if it.Unusable != "" {
		top = it.Problem
		if top == "" {
			top = it.Unusable
		}
		top = ansi.Wordwrap(top, width, "")
		var styled []string
		for _, line := range strings.Split(top, "\n") {
			styled = append(styled, m.cfg.Pr.Error.Sprint(line))
		}
		top = strings.Join(styled, "\n")
	} else if top != "" {
		top = ansi.Wordwrap(top, width, "")
	}
	if top != "" {
		lines = append(append(strings.Split(top, "\n"), ""), lines...)
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "…")
	}
	if len(lines) > height {
		// Cut off: the last row says so.
		lines = append(lines[:max(height-1, 0)], m.cfg.Pr.Muted.Sprint("↓ more"))
		lines = lines[:min(len(lines), max(height, 1))]
	}
	return lines
}

// helpLine returns the key help: each key in the normal text color, and
// what it does, muted.
func (m *model) helpLine() string {
	pr := m.cfg.Pr
	var sb strings.Builder
	sb.WriteString(" ")
	// Up and down share one entry; j, k, g and G also work, and are
	// described in the command's help.
	move := key.NewBinding(key.WithHelp("↑/↓", "up/down"))
	for i, b := range []key.Binding{move, m.keys.Choose, m.keys.Quit} {
		if i > 0 {
			sb.WriteString("   ")
		}
		h := b.Help()
		sb.WriteString(h.Key + pr.Muted.Sprint(" "+h.Desc))
	}
	status := pr.Muted.Sprint("        " + m.cfg.Status)
	if m.cfg.Status != "" && ansi.StringWidth(sb.String()+status) <= m.width {
		// Only if it fits: the keys matter more.
		sb.WriteString(status)
	}
	return sb.String()
}
