package explore

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
)

// sourcesPane is the leftmost pane: a vim-navigable list of sources.
type sourcesPane struct { //nolint:govet // field grouping favors readability over alignment.
	offset   int
	active   *source.Source // optionally bolded (e.g. the active source).
	sources  []*source.Source
	filter   string
	selected int
}

func newSourcesPane(sources []*source.Source, focused, active *source.Source) *sourcesPane {
	p := &sourcesPane{sources: sources, active: active}
	for i, s := range sources {
		if s.Handle == focused.Handle {
			p.selected = i
			break
		}
	}
	return p
}

// setFilter narrows the displayed sources to handles containing f
// (case-insensitive). An empty f clears the filter.
func (p *sourcesPane) setFilter(f string) {
	current := p.selectedSource()
	p.filter = f
	p.selected = max(0, slices.Index(p.visibleSources(), current))
}

// visibleSources returns the sources currently visible under the
// active filter (or every source if no filter is set).
func (p *sourcesPane) visibleSources() []*source.Source {
	if p.filter == "" {
		return p.sources
	}
	filter := strings.ToLower(p.filter)
	out := make([]*source.Source, 0, len(p.sources))
	for _, s := range p.sources {
		if strings.Contains(strings.ToLower(s.Handle), filter) {
			out = append(out, s)
		}
	}
	return out
}

// selectedSource returns the currently highlighted source, or nil if
// the list is empty.
func (p *sourcesPane) selectedSource() *source.Source {
	vs := p.visibleSources()
	if len(vs) == 0 {
		return nil
	}
	if p.selected >= len(vs) {
		p.selected = len(vs) - 1
	}
	return vs[p.selected]
}

// update handles a key message scoped to this pane.
func (p *sourcesPane) update(msg tea.KeyPressMsg, keys keyMap) {
	vs := p.visibleSources()
	switch {
	case key.Matches(msg, keys.Down):
		if p.selected < len(vs)-1 {
			p.selected++
		}
	case key.Matches(msg, keys.Up):
		if p.selected > 0 {
			p.selected--
		}
	case key.Matches(msg, keys.Top):
		p.selected = 0
	case key.Matches(msg, keys.Bottom):
		if len(vs) > 0 {
			p.selected = len(vs) - 1
		}
	}
}

func (p *sourcesPane) rows(pr *output.Printing, limit int) []string {
	vs := p.visibleSources()
	if len(vs) == 0 {
		return []string{"  " + pr.Hint.Sprint("No matches")}
	}
	rows := make([]string, len(vs))
	for i, s := range vs {
		name := ansi.Truncate(stringz.Printable(s.Handle), limit, "…")
		label := pr.Handle.Sprint(name) + " "
		if p.active != nil && s.Handle == p.active.Handle {
			label = pr.Active.Sprint(name) + pr.Muted.Sprint("*")
		}
		rows[i] = marker(i == p.selected) + label
	}
	return rows
}
