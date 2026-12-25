package explore

import "charm.land/bubbles/v2/key"

// keyMap holds every key binding the TUI uses. It is the single source
// of truth for both Update routing and the help footer.
type keyMap struct {
	Up       key.Binding
	Down     key.Binding
	Left     key.Binding
	Right    key.Binding
	Top      key.Binding
	Bottom   key.Binding
	Enter    key.Binding
	Space    key.Binding
	Tab      key.Binding
	ShiftTab key.Binding
	Filter   key.Binding
	Back     key.Binding
	FK       key.Binding
	JumpBack key.Binding
	Preview  key.Binding
	Freeze   key.Binding
	Types    key.Binding
	Asc      key.Binding
	Desc     key.Binding
	Unsort   key.Binding
	Next     key.Binding
	Previous key.Binding
	CopyData key.Binding
	Refresh  key.Binding
	Copy     key.Binding
	Help     key.Binding
	Quit     key.Binding
}

func defaultKeys() keyMap {
	return keyMap{
		Up:       key.NewBinding(key.WithKeys("k", "up"), key.WithHelp("↑/k", "up")),
		Down:     key.NewBinding(key.WithKeys("j", "down"), key.WithHelp("↓/j", "down")),
		Left:     key.NewBinding(key.WithKeys("h", "left"), key.WithHelp("←/h", "pane left")),
		Right:    key.NewBinding(key.WithKeys("l", "right"), key.WithHelp("→/l", "pane right")),
		Top:      key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g", "top")),
		Bottom:   key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom")),
		Enter:    key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "expand/collapse")),
		Space:    key.NewBinding(key.WithKeys("space", " "), key.WithHelp("space", "expand/collapse")),
		Tab:      key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next pane")),
		ShiftTab: key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "prev pane")),
		Filter:   key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		Back:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		FK:       key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "foreign keys")),
		JumpBack: key.NewBinding(key.WithKeys("b"), key.WithHelp("b", "back")),
		Preview:  key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "preview rows")),
		Freeze: key.NewBinding(
			key.WithKeys("0", "1", "2", "3", "4", "5", "6", "7", "8", "9"), key.WithHelp("0-9", "freeze"),
		),
		Types:    key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "types")),
		Asc:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "ascending")),
		Desc:     key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "descending")),
		Unsort:   key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "unsort")),
		Next:     key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "next")),
		Previous: key.NewBinding(key.WithKeys("N"), key.WithHelp("N", "previous")),
		CopyData: key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "copy data")),
		Refresh:  key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "refresh metadata")),
		Copy:     key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy handle")),
		Help:     key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "keys")),
		Quit:     key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit")),
	}
}
