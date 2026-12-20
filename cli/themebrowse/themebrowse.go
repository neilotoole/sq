// Package themebrowse implements "sq config theme browse": an interactive
// list of themes, with a live preview of sq's output in the highlighted
// theme.
package themebrowse

import (
	"context"
	"errors"
	"io"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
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
	style    lipgloss.Style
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
	// The browser's own borders are drawn without color: the colors on
	// screen are the previewed theme's and the active theme's.
	m := &model{
		cfg:      cfg,
		keys:     defaultKeys(),
		previews: map[int]string{},
		style:    lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1),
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
	// Box height: the screen less the help line, and two border rows.
	inner := max(m.height-1-2, 1)

	list := m.listView(inner)
	// In lipgloss v2, a box's size includes its border and padding.
	listBox := m.style.Height(inner + 2).Render(list)

	// Preview width: what's left of the screen after the list box, less the
	// preview box's borders and padding.
	avail := m.width - lipgloss.Width(listBox) - 4
	if avail < 10 {
		return listBox + "\n" + help
	}
	preview := m.previewView(avail, inner)
	previewBox := m.style.Height(inner + 2).Width(avail + 4).Render(preview)
	return lipgloss.JoinHorizontal(lipgloss.Top, listBox, previewBox) + "\n" + help
}

// listView returns the list of themes, scrolled so that the cursor is
// within the height rows shown.
func (m *model) listView(height int) string {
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

	var sb strings.Builder
	end := min(m.offset+height, len(m.cfg.Items))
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
		info := it.Info
		if it.Unusable != "" {
			info = pr.Warning.Sprint(it.Unusable)
		} else {
			info = pr.Muted.Sprint(info)
		}
		pad := strings.Repeat(" ", nameWidth-len(it.Name)-1)
		sb.WriteString(marker + name + mark + pad + "  " + info)
		if i < end-1 {
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

// previewView returns the preview of the item at the cursor, cut to fit
// width columns and height rows.
func (m *model) previewView(width, height int) string {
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
	return strings.Join(lines, "\n")
}

func (m *model) helpLine() string {
	var parts []string
	for _, b := range []key.Binding{m.keys.Up, m.keys.Down, m.keys.Choose, m.keys.Quit} {
		h := b.Help()
		parts = append(parts, h.Key+" "+h.Desc)
	}
	return m.cfg.Pr.Muted.Sprint(" " + strings.Join(parts, "   "))
}
