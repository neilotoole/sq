// Package themebrowse implements "sq config theme browse": an interactive
// list of themes, with a live preview of sq's output in the highlighted
// theme.
package themebrowse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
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
	// used, such as "broken". The theme is listed muted and struck through,
	// can't be chosen, and its preview shows Problem (or if that's empty,
	// Unusable) instead of examples.
	Unusable string

	// Problem is the full reason an Unusable theme can't be used, such as
	// the error from loading it. If the theme's Preview is empty, it's shown
	// wrapped in the preview, in the error style.
	Problem string

	// EditPath is the file the e key opens in Config.Editor, or empty if
	// the item can't be edited, such as a built-in theme. For a broken
	// theme, it's the file with the problem, which can be a theme it
	// extends.
	EditPath string

	// Active is true for the active theme.
	Active bool

	// User is true for a user theme. User themes are listed after the
	// built-in themes, under a "user" subheading; Items must be in that
	// order.
	User bool

	// placeholder is true for Config.NoUserThemes, listed when there are
	// no user themes.
	placeholder bool
}

// Config configures the browser.
type Config struct {
	// Pr styles the browser's own text: the list and the help line.
	Pr *output.Printing

	// Status describes the terminal, such as "Terminal: dark background,
	// truecolor". It's shown muted after the key help.
	Status string

	// Preview returns the body of the preview pane for Items[i]: the theme's
	// details and, for a usable theme, sq's output styled with it, or for an
	// Unusable theme, what's wrong and how to fix it. The browser draws the
	// pane's header row (the theme's title), and above the body the
	// description, or for an Unusable theme with no body, its Problem. width is
	// the pane's width, for wrapping long values such as paths (see
	// WrapPath); other lines wider than the pane are cut. Preview is called
	// once per item until the pane's width changes.
	Preview func(i, width int) string

	// NoUserThemes, if its Name is set, is listed under the "user"
	// subheading when there are no user themes, so that it's clear they're
	// possible. It can be highlighted, showing its Title, its Description
	// and NoUserThemesBody, but not chosen.
	NoUserThemes Item

	// NoUserThemesBody returns the body of NoUserThemes's preview pane, such
	// as how to add a theme, for a pane width columns wide.
	NoUserThemesBody func(width int) string

	// Reload, if non-nil, reads the themes again and returns new Items and
	// a new Preview, for the r key.
	Reload func() ([]Item, func(i, width int) string, error)

	// Editor, if non-nil, opens the file at path in the user's editor, for
	// the e key on an item with an EditPath, and returns when the editor
	// exits. The browser releases the terminal while it runs, then reloads
	// the themes, which needs Reload. The editor uses the process's own
	// stdin and stdout, the terminal the browser runs in.
	Editor func(path string) error

	// Create, if non-nil, creates a user theme, for the c key while
	// NoUserThemes is highlighted. It returns the new theme's name, and its
	// file's path, whose base name the notice shows. The browser then
	// reloads the themes, which needs Reload, and highlights the new theme.
	Create func() (name, path string, err error)

	// Items are the themes to list.
	Items []Item
}

// Run runs the browser on in and out until the user chooses a theme or
// quits. It returns the chosen theme's name, or empty if the user quit.
func Run(ctx context.Context, in io.Reader, out io.Writer, cfg Config) (string, error) {
	m := newModel(cfg)
	// sq has already fitted the preview's colors to the terminal, so Bubble
	// Tea passes them through as they are. sq handles signals itself, by
	// canceling ctx: Bubble Tea's own handler could treat SIGTERM as a quit.
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out),
		tea.WithColorProfile(colorprofile.TrueColor), tea.WithoutSignalHandler())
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
	Create key.Binding
	Edit   key.Binding
	Reload key.Binding
	Quit   key.Binding
}

func defaultKeys() keyMap {
	return keyMap{
		Up:     key.NewBinding(key.WithKeys("k", "up"), key.WithHelp("↑/k", "up")),
		Down:   key.NewBinding(key.WithKeys("j", "down"), key.WithHelp("↓/j", "down")),
		Top:    key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g", "top")),
		Bottom: key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom")),
		Choose: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "use theme")),
		Create: key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "create theme")),
		Edit:   key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit theme")),
		Reload: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reload themes")),
		Quit:   key.NewBinding(key.WithKeys("q", "esc", "ctrl+c"), key.WithHelp("q", "quit")),
	}
}

type model struct {
	// previews caches Preview's result for each item, for previewWidth.
	previews map[int]string
	chosen   string
	// notice, if set, is the result of a reload, create or edit, shown until
	// the next key: in the row above the help line, or in a window too
	// short for that row, in the help line instead of the status.
	notice string
	keys   keyMap
	cfg    Config
	cursor int
	offset int
	width  int
	height int
	// previewWidth is the pane width that previews were built for.
	previewWidth int
	// descHeight is the most rows any built-in theme's description wraps to
	// at previewWidth. Shorter built-in descriptions are padded to it, so
	// that a theme's details don't move up and down as the cursor moves
	// through the built-in themes. A user theme's description isn't padded
	// or cut, and doesn't add rows to the others.
	descHeight int
}

func newModel(cfg Config) *model {
	m := &model{
		cfg:      cfg,
		keys:     defaultKeys(),
		previews: map[int]string{},
		width:    80,
		height:   24,
	}
	m.cfg.Items = m.withPlaceholder(cfg.Items)
	for i, it := range m.cfg.Items {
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
	case editedMsg:
		m.edited(msg)
	case tea.KeyPressMsg:
		m.notice = ""
		n := len(m.cfg.Items)
		switch {
		case key.Matches(msg, m.keys.Reload) && m.cfg.Reload != nil:
			m.reload("")
		case key.Matches(msg, m.keys.Create) && m.canCreate():
			m.create()
		case key.Matches(msg, m.keys.Edit) && m.canEdit():
			return m, m.edit()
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
			if m.canChoose() {
				m.chosen = m.cfg.Items[m.cursor].Name
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

// withPlaceholder returns items, with Config.NoUserThemes appended if
// there are no user themes and it's set.
func (m *model) withPlaceholder(items []Item) []Item {
	if m.cfg.NoUserThemes.Name == "" {
		return items
	}
	for _, it := range items {
		if it.User {
			return items
		}
	}
	ph := m.cfg.NoUserThemes
	ph.User, ph.placeholder, ph.Active = true, true, false
	return append(slices.Clone(items), ph)
}

// edited handles the editor's exit: it reads the themes again, staying on
// the theme edited, and says which file was read, and if the theme is
// broken now. If the theme is gone, because the file was renamed for
// example, the notice is the reload's, not one about whichever theme is
// highlighted now.
func (m *model) edited(msg editedMsg) {
	if !m.reload(msg.name) {
		return
	}
	if msg.err != nil {
		m.notice = m.failed("edit theme: " + msg.err.Error())
		return
	}
	if !m.highlighted(msg.name) {
		return
	}
	reloaded := m.hint("Reloaded ") + m.file(msg.file)
	switch {
	case m.cfg.Items[m.cursor].Unusable != "":
		m.notice = m.warned(reloaded + m.hint(": it's broken."))
	case m.cfg.Items[m.cursor].Active:
		m.notice = m.done(reloaded + m.hint("."))
	case strings.TrimSuffix(msg.file, filepath.Ext(msg.file)) != msg.name:
		// The file is another theme's, the one this theme extends, so name
		// the theme that enter uses.
		m.notice = m.done(reloaded + m.hint(": press ") + m.key("enter") + m.hint(" to use "+
			stringz.Printable(msg.name)+"."))
	default:
		// The theme isn't in use yet: say how to use it.
		m.notice = m.done(reloaded + m.hint(": press ") + m.key("enter") + m.hint(" to use it."))
	}
}

// highlighted returns true if the highlighted item is theme name.
func (m *model) highlighted(name string) bool {
	return m.cursor >= 0 && m.cursor < len(m.cfg.Items) && m.cfg.Items[m.cursor].Name == name
}

// editedMsg is sent when the editor started by the e key exits: name is
// the theme edited, file the name of the file edited, and err the error
// running the editor, if any.
type editedMsg struct {
	err  error
	name string
	file string
}

// edit returns the command that runs Config.Editor on the highlighted
// item's file, pausing the browser until the editor exits.
func (m *model) edit() tea.Cmd {
	run, name := m.editRun()
	file := filepath.Base(m.cfg.Items[m.cursor].EditPath)
	return tea.Exec(run, func(err error) tea.Msg {
		return editedMsg{name: name, file: file, err: err}
	})
}

// editRun returns what the e key runs, Config.Editor on the highlighted
// item's file, and the item's name.
func (m *model) editRun() (editorRun, string) {
	it, editor := m.cfg.Items[m.cursor], m.cfg.Editor
	return func() error { return editor(it.EditPath) }, it.Name
}

// editorRun runs an editor for tea.Exec. The editor uses the process's own
// stdin and stdout, so the streams tea.Exec offers are ignored.
type editorRun func() error

// Run implements tea.ExecCommand.
func (r editorRun) Run() error { return r() }

// SetStdin implements tea.ExecCommand.
func (editorRun) SetStdin(io.Reader) {}

// SetStdout implements tea.ExecCommand.
func (editorRun) SetStdout(io.Writer) {}

// SetStderr implements tea.ExecCommand.
func (editorRun) SetStderr(io.Writer) {}

// create creates a user theme with Config.Create, reloads the themes, and
// highlights the new theme. The notice says what was created, or what went
// wrong.
func (m *model) create() {
	name, path, err := m.cfg.Create()
	if err != nil {
		m.notice = m.failed("create theme: " + err.Error())
		return
	}
	if !m.reload(name) || !m.highlighted(name) {
		// The notice is the reload's: an error, or if the new theme isn't
		// there, what is.
		return
	}
	// The new theme can be used as it is, or edited: the notice offers
	// both, with the keys for them. The details' Source line shows the
	// full path, so the file name is enough here.
	how := m.hint(" to use it, or edit the file and press ") + m.key("r") + m.hint(".")
	if m.canEdit() {
		how = m.hint(" to use it, or ") + m.key("e") + m.hint(" to edit it.")
	}
	m.notice = m.done(m.hint("Created ") + m.file(filepath.Base(path)) + m.hint(": press ") + m.key("enter") + how)
}

// reload reads the themes again, putting the cursor on theme name, or if
// that's empty, keeping it on the same theme if it's still there. It
// returns false if the themes couldn't be read, which the notice says.
func (m *model) reload(name string) bool {
	items, preview, err := m.cfg.Reload()
	if err != nil {
		m.notice = m.failed("reload: " + err.Error())
		return false
	}
	if name == "" && m.cursor < len(m.cfg.Items) {
		name = m.cfg.Items[m.cursor].Name
	}
	m.cfg.Items, m.cfg.Preview = m.withPlaceholder(items), preview
	m.previews = map[int]string{}
	m.previewWidth = 0 // Recompute descHeight for the new items.
	m.cursor = min(m.cursor, max(len(m.cfg.Items)-1, 0))
	for i, it := range m.cfg.Items {
		if it.Name == name {
			m.cursor = i
			break
		}
	}
	m.notice = m.done(m.hint(m.reloadedNotice()))
	return true
}

// done, warned and failed return a notice for the row above the help line,
// with a status mark: a check in the success style for what worked, an
// exclamation mark in the warning style for what worked but left a
// problem, and a cross in the error style for what failed. For done and
// warned, styled is the notice's text, styled with hint, file and key;
// for failed, text is styled as a whole in the error style. The row is
// quiet, but apart from the help line's descriptions.
func (m *model) done(styled string) string {
	return m.cfg.Pr.Success.Sprint("✓") + " " + styled
}

func (m *model) warned(styled string) string {
	return m.cfg.Pr.Warning.Sprint("!") + " " + styled
}

// hint, file and key style the parts of a notice: its text in the quiet
// hint style; a file name or path like the details' Source line; and a
// key, such as "r", in bold, as the browser shows keys in its text.
func (m *model) hint(s string) string {
	return m.cfg.Pr.Hint.Sprint(s)
}

func (m *model) file(s string) string {
	return Quiet(m.cfg.Pr, m.cfg.Pr.Location)(stringz.Printable(s))
}

func (m *model) key(s string) string {
	if m.cfg.Pr.IsMonochrome() {
		return s
	}
	return colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrBold}).Sprint(s)
}

func (m *model) failed(text string) string {
	// An error can have a line break, from a file name for example, which
	// would push the help line down a row.
	return m.cfg.Pr.Error.Sprint("✗ " + stringz.Printable(text))
}

// reloadedNotice says what a reload found: how many themes of your own
// there are, and how many of them are broken. The built-in themes don't
// change.
func (m *model) reloadedNotice() string {
	var user, broken int
	for _, it := range m.cfg.Items {
		if !it.User || it.placeholder {
			continue
		}
		user++
		if it.Unusable != "" {
			broken++
		}
	}
	switch {
	case user == 0:
		return "Reloaded: no themes of your own yet."
	case broken == 0:
		return fmt.Sprintf("Reloaded your themes: %d.", user)
	default:
		return fmt.Sprintf("Reloaded your themes: %d, %d broken.", user, broken)
	}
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

	// minNoticeGap is the fewest columns between the help line's keys and a
	// notice, when the notice is in the help line.
	minNoticeGap = 3
)

// content returns the screen content: a blank row, the headers, a blank
// row, the list and the preview side by side, two blank rows, the second
// of them for a notice, and the help line. On a short screen the blank rows
// go first, and the content is never taller than the screen.
func (m *model) content() string {
	if len(m.cfg.Items) == 0 {
		return "No themes.\n"
	}
	pr := m.cfg.Pr
	const listHeader = "THEMES"

	// Padding rows: above the headers, under them, and above the help line.
	// Drop them, in this order, to leave the list at least three rows.
	topPad, headPad, helpPad := 1, 1, 2
	body := func() int { return m.height - 2 - topPad - headPad - helpPad }
	for _, p := range []*int{&helpPad, &topPad, &headPad, &helpPad} {
		if body() >= 3 || *p == 0 {
			continue
		}
		*p--
	}
	bodyHeight := max(body(), 1)

	// The list gets at most half the screen; longer names are cut.
	nameLimit := max((m.width-minGap-rightMargin)/2-4, 8)
	all, isItem, cursorRow := m.listRows(nameLimit)
	// The width comes from every row, including the widest possible "more"
	// row, not only the visible ones, so the divider doesn't move as the list
	// scrolls.
	listWidth := max(len(listHeader), len(fmt.Sprintf("↑ %d more", len(m.cfg.Items)))) + 2
	for _, line := range all {
		listWidth = max(listWidth, ansi.StringWidth(line))
	}
	list := m.scroll(all, isItem, cursorRow, bodyHeight)

	gap := maxGap
	for gap > minGap && m.width-listWidth-gap-rightMargin < minPreview {
		gap--
	}
	avail := m.width - listWidth - gap - rightMargin

	pad := func(s string) string {
		return s + strings.Repeat(" ", max(listWidth-ansi.StringWidth(s), 0))
	}
	// A notice, the result of a reload, create or edit, goes in the padding
	// row right above the help line, so the help line always shows the keys.
	// It has a status mark; see done, warned and failed.
	// In a window too short for that row, the help line shows it instead.
	helpRows := make([]string, helpPad)
	noticeAbove := helpPad > 0 && m.notice != ""
	if noticeAbove {
		helpRows[helpPad-1] = " " + ansi.Truncate(m.notice, max(m.width-rightMargin-1, 1), "…")
	}
	rows := make([]string, 0, m.height)
	rows = append(rows, make([]string, topPad)...)

	if avail < 10 {
		// No room for the preview.
		rows = append(rows, "  "+pr.Header.Sprint(listHeader))
		rows = append(rows, make([]string, headPad)...)
		rows = append(rows, list...)
		rows = append(rows, make([]string, bodyHeight-len(list))...)
		rows = append(rows, helpRows...)
	} else {
		preview := m.previewView(avail, bodyHeight)
		left := (gap - 1) / 2
		rule := strings.Repeat(" ", left) + pr.Muted.Sprint("│") + strings.Repeat(" ", gap-1-left)
		noRule := strings.Repeat(" ", gap)
		title := pr.Header.Sprint(ansi.Truncate(m.title(), avail, "…"))

		// The rule runs from the header row to the end of the longer pane.
		rows = append(rows, pad("  "+pr.Header.Sprint(listHeader))+rule+title)
		if headPad > 0 {
			rows = append(rows, pad("")+rule)
		}
		ruled := max(len(list), len(preview))
		for i := range bodyHeight {
			var l, p string
			if i < len(list) {
				l = list[i]
			}
			if i < len(preview) {
				p = preview[i]
			}
			sep := noRule
			if i < ruled {
				sep = rule
			}
			rows = append(rows, pad(l)+sep+p)
		}
		rows = append(rows, helpRows...)
	}
	rows = append(rows, m.helpLine(noticeAbove))

	for i, row := range rows {
		rows[i] = strings.TrimRight(row, " ")
	}
	if m.height > 0 && len(rows) > m.height {
		rows = rows[:m.height]
	}
	return strings.Join(rows, "\n")
}

// maxDescHeight returns the most rows any usable built-in theme's
// description wraps to at width.
func (m *model) maxDescHeight(width int) int {
	most := 0
	for _, it := range m.cfg.Items {
		if it.User || it.Unusable != "" || it.placeholder || it.Description == "" {
			continue
		}
		most = max(most, strings.Count(ansi.Wrap(stringz.Printable(it.Description), width, ""), "\n")+1)
	}
	return most
}

// title returns the display name of the item at the cursor.
func (m *model) title() string {
	it := m.cfg.Items[m.cursor]
	if it.Title != "" {
		return stringz.Printable(it.Title)
	}
	return it.Name
}

// listRows returns every row of the list of themes, whether each row is a
// theme (rather than a blank row or subheading), and the index of the
// cursor's row. User themes follow the built-in themes, after a blank row and
// a "user" subheading. Names wider than nameLimit are cut.
func (m *model) listRows(nameLimit int) (rows []string, isItem []bool, cursorRow int) {
	pr := m.cfg.Pr
	names := make([]string, len(m.cfg.Items))
	for i, it := range m.cfg.Items {
		names[i] = ansi.Truncate(it.Name, nameLimit, "…")
	}

	for i, it := range m.cfg.Items {
		if it.User && (i == 0 || !m.cfg.Items[i-1].User) {
			if i > 0 {
				rows, isItem = append(rows, ""), append(isItem, false)
			}
			// The subheading is styled like the list's THEMES heading, so that
			// it differs from the hint-styled placeholder and the muted names
			// of broken themes under it, in any theme.
			user := pr.Header.Sprint("user")
			rows, isItem = append(rows, "  "+user), append(isItem, false)
		}
		marker := "  "
		if i == m.cursor {
			marker, cursorRow = "▸ ", len(rows)
		}
		// An unusable theme looks unavailable, muted and struck through,
		// rather than urgent: its preview pane shows why. The muted style is
		// distinct from the name style in every built-in theme, which the
		// warning style isn't.
		name, mark := pr.Name.Sprint(names[i]), " "
		switch {
		case it.placeholder:
			name = pr.Hint.Sprint(names[i])
		case it.Unusable != "":
			name = Restyle(pr, pr.Muted, colorz.AttrStrikethrough, 0)(names[i])
		case it.Active:
			name, mark = pr.Active.Sprint(names[i]), pr.Muted.Sprint("*")
		}
		row := marker + name + mark
		// The placeholder isn't a theme, so "more" rows don't count it.
		rows, isItem = append(rows, row), append(isItem, !it.placeholder)
	}

	return rows, isItem, cursorRow
}

// scroll returns at most height rows of rows to show, scrolled so that the
// cursor's row is among them. If the list doesn't fit, a muted row at either
// end, such as "↓ 6 more", counts the themes out of view that way, room
// permitting; isItem says which rows are themes.
func (m *model) scroll(rows []string, isItem []bool, cursorRow, height int) []string {
	if len(rows) <= height {
		m.offset = 0
		return rows
	}

	// Don't leave empty rows at the end, as after the screen grows: the last
	// screen of the list shows its final height-1 rows, under "↑ N more".
	m.offset = min(m.offset, len(rows)-max(height-1, 1))

	// Rows for the list itself: height, less a row for each indicator
	// shown. The indicators depend on the offset, and the offset on the
	// rows available, so settle them together. The cursor's row always
	// fits: an indicator is dropped before it.
	var top, bottom bool
	var inner int
	for range 4 {
		top = m.offset > 0 && height >= 2
		inner = height
		if top {
			inner--
		}
		bottom = m.offset+inner < len(rows) && inner >= 2
		if bottom {
			inner--
		}
		switch {
		case cursorRow < m.offset:
			m.offset = cursorRow
		case cursorRow >= m.offset+inner:
			m.offset = cursorRow - inner + 1
		default:
			return m.withIndicators(rows, isItem, inner, top, bottom)
		}
	}
	return m.withIndicators(rows, isItem, inner, top, bottom)
}

// withIndicators returns inner rows of rows from m.offset, with the "↑ N
// more" row if top, and the "↓ N more" row if bottom.
func (m *model) withIndicators(rows []string, isItem []bool, inner int, top, bottom bool) []string {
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
	if top {
		out = append(out, "  "+m.cfg.Pr.Muted.Sprint(fmt.Sprintf("↑ %d more", count(0, m.offset))))
	}
	out = append(out, rows[m.offset:end]...)
	if bottom && end < len(rows) {
		out = append(out, "  "+m.cfg.Pr.Muted.Sprint(fmt.Sprintf("↓ %d more", count(end, len(rows)))))
	}
	return out
}

// previewView returns the rows of the preview of the item at the cursor,
// cut to fit width columns and height rows.
func (m *model) previewView(width, height int) []string {
	it := m.cfg.Items[m.cursor]
	if width != m.previewWidth {
		m.previews, m.previewWidth = map[int]string{}, width
		m.descHeight = m.maxDescHeight(width)
	}
	text, ok := m.previews[m.cursor]
	switch {
	case it.placeholder:
		if m.cfg.NoUserThemesBody != nil {
			text = m.cfg.NoUserThemesBody(width)
		}
	case !ok:
		text = m.cfg.Preview(m.cursor, width)
		m.previews[m.cursor] = text
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")

	// The description is prose: wrap it to the pane, rather than cut it. An
	// unusable theme's preview explains the problem itself; if it's empty,
	// the problem is shown instead.
	// Text from a theme file is made printable; the placeholder's text is
	// sq's own, and can be styled.
	top := it.Description
	if !it.placeholder {
		top = stringz.Printable(top)
	}
	switch {
	case it.Unusable != "" && strings.TrimSpace(text) != "":
		top = ""
	case it.Unusable != "":
		top = stringz.Printable(it.Problem)
		if top == "" {
			top = it.Unusable
		}
		top = ansi.Wrap(top, width, "")
		var styled []string
		for _, line := range strings.Split(top, "\n") {
			styled = append(styled, m.cfg.Pr.Error.Sprint(line))
		}
		top = strings.Join(styled, "\n")
	case it.placeholder:
		if top != "" {
			top = ansi.Wrap(top, width, "")
		}
	default:
		// A usable built-in theme's description is padded to the tallest
		// one's height; a user theme's takes the rows it needs.
		var desc []string
		if top != "" {
			desc = strings.Split(ansi.Wrap(top, width, ""), "\n")
		}
		for !it.User && len(desc) < m.descHeight {
			desc = append(desc, "")
		}
		top = strings.Join(desc, "\n")
		if len(desc) > 0 {
			// Keep the blank row below, even if the description is blank.
			top += "\n"
		}
	}
	if top != "" {
		lines = append(append(strings.Split(strings.TrimSuffix(top, "\n"), "\n"), ""), lines...)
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

// shortHelp is each key's description in the help line when the full ones
// don't fit: the arrows alone, and one word for the rest.
var shortHelp = map[string]string{
	"↑/↓":   "",
	"enter": "use",
	"c":     "create",
	"e":     "edit",
	"r":     "reload",
	"q":     "quit",
}

// canCreate returns true if the c key creates a theme: the placeholder for
// no user themes is highlighted, and Config has Create and Reload.
func (m *model) canCreate() bool {
	return m.cfg.Create != nil && m.cfg.Reload != nil &&
		m.cursor >= 0 && m.cursor < len(m.cfg.Items) && m.cfg.Items[m.cursor].placeholder
}

// canEdit returns true if the e key edits the highlighted item: it has an
// EditPath, and Config has Editor and Reload.
func (m *model) canEdit() bool {
	return m.cfg.Editor != nil && m.cfg.Reload != nil &&
		m.cursor >= 0 && m.cursor < len(m.cfg.Items) && m.cfg.Items[m.cursor].EditPath != ""
}

// canChoose returns true if the highlighted item can be chosen with enter:
// it's a usable theme, not a broken one or the placeholder for no user
// themes.
func (m *model) canChoose() bool {
	if m.cursor < 0 || m.cursor >= len(m.cfg.Items) {
		return false
	}
	it := m.cfg.Items[m.cursor]
	return it.Unusable == "" && !it.placeholder
}

// helpLine returns the key help: each key in the normal text color, and
// what it does, muted, and the terminal status if it fits. If noticeAbove
// is false, it shows the notice, if any, instead of the status.
func (m *model) helpLine(noticeAbove bool) string {
	pr := m.cfg.Pr
	var sb strings.Builder
	sb.WriteString(" ")
	// Up and down share one entry; j, k, g and G also work, and are
	// described in the command's help. Enter, c and e are listed only if
	// they do something for the highlighted item.
	move := key.NewBinding(key.WithHelp("↑/↓", "up/down"))
	bindings := []key.Binding{move}
	if m.canChoose() {
		bindings = append(bindings, m.keys.Choose)
	}
	if m.canCreate() {
		bindings = append(bindings, m.keys.Create)
	}
	if m.canEdit() {
		bindings = append(bindings, m.keys.Edit)
	}
	if m.cfg.Reload != nil {
		bindings = append(bindings, m.keys.Reload)
	}
	bindings = append(bindings, m.keys.Quit)
	// The keys' full descriptions, or if they don't all fit, the short
	// ones, all together, so the line doesn't look half abbreviated.
	keys := func(short bool) string {
		var kb strings.Builder
		for i, b := range bindings {
			if i > 0 {
				kb.WriteString("   ")
			}
			h := b.Help()
			desc := h.Desc
			if s, ok := shortHelp[h.Key]; short && ok {
				desc = s
			}
			kb.WriteString(h.Key)
			if desc != "" {
				kb.WriteString(pr.Muted.Sprint(" " + desc))
			}
		}
		return kb.String()
	}
	// With a notice here, the short ones also leave it room.
	line := keys(false)
	need := 1 + ansi.StringWidth(line)
	if m.notice != "" && !noticeAbove {
		need += minNoticeGap + ansi.StringWidth(m.notice)
	}
	if need > m.width-rightMargin {
		line = keys(true)
	}
	sb.WriteString(line)
	// A notice is normally in the row above. If there's no room for that
	// row, it's right-aligned here at the margin, cut short if need be, so
	// that a failed reload doesn't look like nothing happened. Otherwise
	// the status is, if it fits with a few columns to spare: the keys
	// matter more.
	used := ansi.StringWidth(sb.String())
	if m.notice != "" && !noticeAbove {
		if avail := m.width - rightMargin - used - minNoticeGap; avail > 0 {
			notice := ansi.Truncate(m.notice, avail, "…")
			sb.WriteString(strings.Repeat(" ", m.width-rightMargin-used-ansi.StringWidth(notice)) + notice)
		}
		return sb.String()
	}
	status := pr.Muted.Sprint(m.cfg.Status)
	if m.cfg.Status != "" {
		space := m.width - rightMargin - used - ansi.StringWidth(status)
		if space >= 4 {
			sb.WriteString(strings.Repeat(" ", space) + status)
		}
	}
	return sb.String()
}
