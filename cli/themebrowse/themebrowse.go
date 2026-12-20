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

	// Info is a short description, such as "both  256", shown muted next to
	// the name.
	Info string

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

// content returns the screen content.
func (m *model) content() string {
	if len(m.cfg.Items) == 0 {
		return "No themes.\n"
	}

	help := m.helpLine()
	// Rows inside the boxes: the screen less the help line and the two
	// border rows.
	inner := max(m.height-1-2, 1)

	list := m.listView(inner)
	listWidth := 0
	for _, line := range list {
		listWidth = max(listWidth, ansi.StringWidth(line))
	}
	listBox := m.box(list, listWidth, inner)

	// Preview width: what's left of the screen after the list box, less the
	// preview box's borders and padding.
	avail := m.width - (listWidth + 4) - 4
	if avail < 10 {
		return strings.Join(listBox, "\n") + "\n" + help
	}
	previewBox := m.box(m.previewView(avail, inner), avail, inner)

	var sb strings.Builder
	for i := range listBox {
		sb.WriteString(listBox[i] + previewBox[i] + "\n")
	}
	return sb.String() + help
}

// box draws a rounded border around lines, padded to width columns and
// height rows. The border uses the muted style, so it recedes behind the
// content.
func (m *model) box(lines []string, width, height int) []string {
	border := m.cfg.Pr.Muted
	edge := strings.Repeat("─", width+2)
	out := make([]string, 0, height+2)
	out = append(out, border.Sprint("╭"+edge+"╮"))
	for i := range height {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		pad := strings.Repeat(" ", max(width-ansi.StringWidth(line), 0))
		out = append(out, border.Sprint("│")+" "+line+pad+" "+border.Sprint("│"))
	}
	return append(out, border.Sprint("╰"+edge+"╯"))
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
		info := pr.Muted.Sprint(it.Info)
		if it.Unusable != "" {
			info = pr.Warning.Sprint(it.Unusable)
		}
		pad := strings.Repeat(" ", nameWidth-len(it.Name)-1)
		rows = append(rows, marker+name+mark+pad+"  "+info)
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
	return sb.String()
}
