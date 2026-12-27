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
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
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

	// DeletePath is the theme's own file, which the d key deletes with
	// Config.Delete, or empty if the item can't be deleted, such as a
	// built-in theme.
	DeletePath string

	// DeleteNote, if non-empty, says what else deleting the theme does, such
	// as "In use (switches to default).". It's shown after the question
	// that the d key asks.
	DeleteNote string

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

// PreviewFunc returns the body of the preview pane for Items[i], for a pane
// width columns wide, in the theme's colors for mode, dark or light.
type PreviewFunc func(i, width int, mode theme.Background) string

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
	// once per item and mode until the pane's width changes.
	Preview PreviewFunc

	// NoUserThemes, if its Name is set, is listed under the "user"
	// subheading when there are no user themes, so that it's clear they're
	// possible. It can be highlighted, showing its Title, its Description
	// and NoUserThemesBody, but not chosen.
	NoUserThemes Item

	// NoUserThemesBody returns the body of NoUserThemes's preview pane, such
	// as how to add a theme, for a pane width columns wide.
	NoUserThemesBody func(width int) string

	// Example, if non-nil, returns the text of the example theme that
	// NoUserThemesBody shows, for the y key, which copies it to the clipboard
	// while NoUserThemes is highlighted.
	Example func() string

	// Reload, if non-nil, reads the themes again and returns new Items and
	// a new Preview: when State changes, and after the c, d and e keys.
	Reload func() ([]Item, PreviewFunc, error)

	// State, if non-nil, returns a string that changes when the user's theme
	// files do. The browser calls it regularly, and reloads the themes when
	// it changes, which needs Reload. It's called from other goroutines.
	State func() string

	// LoadedState is what State returned just before Items were read.
	LoadedState string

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

	// Delete, if non-nil, deletes user theme it, for the d key on an item
	// with a DeletePath, once the user confirms. It returns what else
	// changed, such as "sq now uses default", or empty. The browser then
	// reloads the themes, which needs Reload.
	Delete func(it Item) (result string, err error)

	// Items are the themes to list.
	Items []Item

	// Mode is the mode, dark or light, that the previews start in. The m key
	// switches them to the other one.
	Mode theme.Background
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
	Mode   key.Binding
	Create key.Binding
	Copy   key.Binding
	Edit   key.Binding
	Delete key.Binding
	Quit   key.Binding
}

func defaultKeys() keyMap {
	return keyMap{
		Up:     key.NewBinding(key.WithKeys("k", "up"), key.WithHelp("↑/k", "up")),
		Down:   key.NewBinding(key.WithKeys("j", "down"), key.WithHelp("↓/j", "down")),
		Top:    key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g", "top")),
		Bottom: key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom")),
		Choose: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "use theme")),
		Mode:   key.NewBinding(key.WithKeys("m")), // For its help, see helpKeys.
		Create: key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "create theme")),
		Copy:   key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy example")),
		Edit:   key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit theme")),
		Delete: key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "delete theme")),
		Quit:   key.NewBinding(key.WithKeys("q", "esc", "ctrl+c"), key.WithHelp("q", "quit")),
	}
}

// previewKey identifies a preview: the index of its item, and its mode.
type previewKey struct {
	item int
	mode theme.Background
}

type model struct {
	// previews caches Preview's results for previewWidth.
	previews map[previewKey]string
	chosen   string
	// deleting, if set, is the item that the d key has asked about. The next
	// key answers.
	deleting *Item
	// loadedState is Config.State from just before the themes were read, and
	// seenState is from the latest check.
	loadedState string
	seenState   string
	// notice, if set, is the result of a reload, create, copy, edit or delete, or
	// the question that the d key asks, shown until the next key: in the row
	// above the help line, or in a window too short for that row, in the help
	// line instead of the status.
	notice string
	keys   keyMap
	cfg    Config
	cursor int
	offset int
	width  int
	height int
	// previewWidth is the pane width that previews were built for.
	previewWidth int
	// answeredYes is true if the last key was the y that confirmed a delete.
	answeredYes bool
	// mode is the mode that the previews show. It's the same for every theme.
	mode theme.Background
	// descHeight is the most rows any built-in theme's description wraps to
	// at previewWidth. Shorter built-in descriptions are padded to it, so
	// that a theme's details don't move up and down as the cursor moves
	// through the built-in themes. A user theme's description isn't padded
	// or cut, and doesn't add rows to the others.
	descHeight int
}

func newModel(cfg Config) *model {
	m := &model{
		cfg:         cfg,
		keys:        defaultKeys(),
		loadedState: cfg.LoadedState,
		seenState:   cfg.LoadedState,
		previews:    map[previewKey]string{},
		mode:        cfg.Mode,
		width:       80,
		height:      24,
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
	return m.watch()
}

// watchInterval is the time between checks for changed theme files. A
// change is loaded at the second check that finds it, so that an editor's
// several writes for one save aren't read partway through.
const watchInterval = 400 * time.Millisecond

// stateMsg is the result of a check for changed theme files: what
// Config.State returned.
type stateMsg string

// watch returns the command that makes the next check for changed theme
// files, or nil if the browser can't check. The files are polled, instead of
// using the OS's file events, because the themes dir might not exist yet,
// and a theme file can be a symlink to a file in another dir.
func (m *model) watch() tea.Cmd {
	state := m.cfg.State
	if state == nil || m.cfg.Reload == nil {
		return nil
	}
	return tea.Tick(watchInterval, func(time.Time) tea.Msg { return stateMsg(state()) })
}

// checked handles a check for changed theme files. It reloads the themes if
// the files have changed since they were loaded and are the same as at the
// last check. While the d key's question is open, it waits, so that the
// theme in question stays as it was when the user was asked.
func (m *model) checked(state string) {
	settled := state == m.seenState
	m.seenState = state
	if state != m.loadedState && settled && m.deleting == nil {
		m.reload("")
	}
}

// Update implements tea.Model.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case editedMsg:
		m.edited(msg)
	case stateMsg:
		m.checked(string(msg))
		return m, m.watch()
	case tea.KeyPressMsg:
		again := m.answeredYes && msg.String() == "y"
		m.answeredYes = false
		if again {
			// Most likely a double press of the y that confirmed a delete. If
			// that was the last user theme, the cursor is now on the
			// placeholder, where y would replace what's on the clipboard.
			return m, nil
		}
		m.notice = ""
		if m.deleting != nil && msg.String() != "ctrl+c" {
			m.answerDelete(msg.String() == "y")
			return m, nil
		}
		n := len(m.cfg.Items)
		switch {
		case key.Matches(msg, m.keys.Mode) && m.canSwitchMode():
			m.mode = m.otherMode()
		case key.Matches(msg, m.keys.Create) && m.canCreate():
			m.create()
		case key.Matches(msg, m.keys.Copy) && m.canCopy():
			return m, m.copyExample()
		case key.Matches(msg, m.keys.Edit) && m.canEdit():
			return m, m.edit()
		case key.Matches(msg, m.keys.Delete) && m.canDelete():
			m.askDelete()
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
	how := m.hint(" to use it, or edit the file to change it.")
	if m.canEdit() {
		how = m.hint(" to use it, or ") + m.key("e") + m.hint(" to edit it.")
	}
	m.notice = m.done(m.hint("Created ") + m.file(filepath.Base(path)) + m.hint(": press ") + m.key("enter") + how)
}

// copyExample returns the command that copies the example theme to the
// clipboard. It uses the terminal's own clipboard support (OSC 52), which
// also works over SSH. The terminal doesn't say whether it worked, so the
// notice doesn't promise that it did.
func (m *model) copyExample() tea.Cmd {
	m.notice = m.done(m.hint("Copied the example, if your terminal allows it."))
	return tea.SetClipboard(m.cfg.Example())
}

// askDelete asks whether to delete the highlighted theme. answerDelete
// handles the answer. The themes are reloaded first, so that DeleteNote is up
// to date. If that fails, or the theme is gone, the notice is the reload's.
func (m *model) askDelete() {
	name := m.cfg.Items[m.cursor].Name
	if !m.reload(name) || !m.highlighted(name) || !m.canDelete() {
		return
	}
	it := m.cfg.Items[m.cursor]
	m.deleting = &it
	m.notice = m.warned(m.hint("Delete ") + m.file(filepath.Base(it.DeletePath)) + m.hint("?"))
	if it.DeleteNote != "" {
		m.notice += m.hint(" " + stringz.Printable(it.DeleteNote))
	}
}

// answerDelete deletes the theme that askDelete asked about if yes is true,
// and reloads the themes. The cursor stays on the theme's row, for the next
// theme, unless another theme has taken its name.
func (m *model) answerDelete(yes bool) {
	it := *m.deleting
	m.deleting = nil
	if !yes {
		return
	}
	m.answeredYes = true
	result, err := m.cfg.Delete(it)
	// Reload even after an error: the file can be gone all the same.
	reloaded := m.reload("")
	switch {
	case err != nil:
		m.notice = m.failed("delete theme: " + err.Error())
	case reloaded:
		if result != "" {
			result = ": " + stringz.Printable(result)
		}
		m.notice = m.done(m.hint("Deleted ") + m.file(filepath.Base(it.DeletePath)) + m.hint(result+"."))
	}
}

// reload reads the themes again, putting the cursor on theme name, or if
// that's empty, keeping it on the same theme if it's still there. It
// returns false if the themes couldn't be read, which the notice says.
func (m *model) reload(name string) bool {
	if m.cfg.State != nil {
		// Checked before the files are read, so that a change made while
		// they're read is noticed. After an error, the themes are read again
		// only when something changes.
		m.loadedState = m.cfg.State()
		m.seenState = m.loadedState
	}
	items, preview, err := m.cfg.Reload()
	if err != nil {
		m.notice = m.failed("reload: " + err.Error())
		return false
	}
	if name == "" && m.cursor < len(m.cfg.Items) {
		name = m.cfg.Items[m.cursor].Name
	}
	m.cfg.Items, m.cfg.Preview = m.withPlaceholder(items), preview
	m.previews = map[previewKey]string{}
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
// key, such as "e", in bold, as the browser shows keys in its text.
func (m *model) hint(s string) string {
	return m.cfg.Pr.Hint.Sprint(s)
}

func (m *model) file(s string) string {
	return browse.Quiet(m.cfg.Pr, m.cfg.Pr.Location)(stringz.Printable(s))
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

func (m *model) content() string {
	if len(m.cfg.Items) == 0 {
		return "No themes.\n"
	}
	frame := browse.Frame{
		Pr: m.cfg.Pr, Header: "THEMES", Title: m.title(), Width: m.width, Height: m.height,
		Notice: m.notice, Status: m.cfg.Status, Preview: m.previewView,
		Keys: m.helpKeys(), ShortHelp: m.shortHelp(),
	}
	if m.deleting != nil {
		// The question's keys are short already, and its y isn't copy.
		frame.ShortHelp = nil
	}
	// Allow the 60-column schema comment in the example, and a column of
	// padding on each side of it.
	// If both panes won't fit, give the example the full width while
	// "none yet" is selected. Moving back to a theme restores the list.
	if m.cfg.Items[len(m.cfg.Items)-1].placeholder {
		frame.MinPreviewWidth = 62
		frame.PreviewFocused = m.cfg.Items[m.cursor].placeholder
	}
	rows, items, cursor := m.listRows(frame.NameLimit())
	return frame.Content(rows, items, cursor, &m.offset)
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
			name = browse.Restyle(pr, pr.Muted, colorz.AttrStrikethrough, 0)(names[i])
		case it.Active:
			name, mark = pr.Active.Sprint(names[i]), pr.Muted.Sprint("*")
		}
		row := marker + name + mark
		// The placeholder isn't a theme, so "more" rows don't count it.
		rows, isItem = append(rows, row), append(isItem, !it.placeholder)
	}

	return rows, isItem, cursorRow
}

// previewView returns the rows of the preview of the item at the cursor,
// cut to fit width columns and height rows.
func (m *model) previewView(width, height int) []string {
	it := m.cfg.Items[m.cursor]
	if width != m.previewWidth {
		m.previews, m.previewWidth = map[previewKey]string{}, width
		m.descHeight = m.maxDescHeight(width)
	}
	shown := previewKey{item: m.cursor, mode: m.mode}
	text, ok := m.previews[shown]
	switch {
	case it.placeholder:
		if m.cfg.NoUserThemesBody != nil {
			text = m.cfg.NoUserThemesBody(width)
		}
	case !ok:
		text = m.cfg.Preview(m.cursor, width, m.mode)
		m.previews[shown] = text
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
		// Drop the introduction before cutting off the example.
		top = ansi.Wrap(top, width, "")
		if strings.Count(top, "\n")+2+len(lines) > height {
			top = ""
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

// shortHelp returns each key's description in the help line when the full ones
// don't fit: the arrows alone, and one word for the rest.
func (m *model) shortHelp() map[string]string {
	return map[string]string{
		"↑/↓":   "",
		"enter": "use",
		"m":     m.otherMode().String(),
		"c":     "create",
		"y":     "copy",
		"e":     "edit",
		"d":     "delete",
		"q":     "quit",
	}
}

// otherMode returns the mode that the m key switches the previews to.
func (m *model) otherMode() theme.Background {
	if m.mode == theme.Light {
		return theme.Dark
	}
	return theme.Light
}

// canSwitchMode returns true if the m key switches the previews to the other
// mode: the highlighted item is a theme with a preview in its colors, not a
// broken one or the placeholder for no user themes.
func (m *model) canSwitchMode() bool {
	return m.canChoose()
}

// canCreate returns true if the c key creates a theme: the placeholder for
// no user themes is highlighted, and Config has Create and Reload.
func (m *model) canCreate() bool {
	return m.cfg.Create != nil && m.cfg.Reload != nil &&
		m.cursor >= 0 && m.cursor < len(m.cfg.Items) && m.cfg.Items[m.cursor].placeholder
}

// canCopy returns true if the y key copies the example theme: the placeholder
// for no user themes is highlighted, and Config has Example.
func (m *model) canCopy() bool {
	return m.cfg.Example != nil &&
		m.cursor >= 0 && m.cursor < len(m.cfg.Items) && m.cfg.Items[m.cursor].placeholder
}

// canEdit returns true if the e key edits the highlighted item: it has an
// EditPath, and Config has Editor and Reload.
func (m *model) canEdit() bool {
	return m.cfg.Editor != nil && m.cfg.Reload != nil &&
		m.cursor >= 0 && m.cursor < len(m.cfg.Items) && m.cfg.Items[m.cursor].EditPath != ""
}

// canDelete returns true if the d key deletes the highlighted item: it has a
// DeletePath, and Config has Delete and Reload.
func (m *model) canDelete() bool {
	return m.cfg.Delete != nil && m.cfg.Reload != nil &&
		m.cursor >= 0 && m.cursor < len(m.cfg.Items) && m.cfg.Items[m.cursor].DeletePath != ""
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

func (m *model) helpKeys() []key.Binding {
	if m.deleting != nil {
		return []key.Binding{
			key.NewBinding(key.WithHelp("y", "delete")),
			key.NewBinding(key.WithHelp("any other key", "cancel")),
		}
	}
	// Up and down share one entry; j, k, g and G also work, and are
	// described in the command's help. Enter, m, c, y, e and d are listed only
	// if they do something for the highlighted item.
	move := key.NewBinding(key.WithHelp("↑/↓", "up/down"))
	bindings := []key.Binding{move}
	if m.canChoose() {
		bindings = append(bindings, m.keys.Choose)
	}
	if m.canSwitchMode() {
		bindings = append(bindings, key.NewBinding(key.WithHelp("m", m.otherMode().String()+" mode")))
	}
	if m.canCreate() {
		bindings = append(bindings, m.keys.Create)
	}
	if m.canCopy() {
		bindings = append(bindings, m.keys.Copy)
	}
	if m.canEdit() {
		bindings = append(bindings, m.keys.Edit)
	}
	if m.canDelete() {
		bindings = append(bindings, m.keys.Delete)
	}
	bindings = append(bindings, m.keys.Quit)
	return bindings
}
