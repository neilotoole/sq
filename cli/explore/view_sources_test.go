package explore

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/source"
)

func mkSources(handles ...string) []*source.Source {
	out := make([]*source.Source, len(handles))
	for i, h := range handles {
		out[i] = &source.Source{Handle: h}
	}
	return out
}

func TestSourcesPane_InitialSelection(t *testing.T) {
	srcs := mkSources("@a", "@b", "@c")
	p := newSourcesPane(srcs, srcs[1], nil)
	require.Equal(t, 1, p.selected, "initial selection should be focused source index")
}

func TestSourcesPane_DownUp(t *testing.T) {
	srcs := mkSources("@a", "@b", "@c")
	p := newSourcesPane(srcs, srcs[0], nil)

	p.update(tea.KeyPressMsg{Code: 'j'}, defaultKeys())
	require.Equal(t, 1, p.selected)

	p.update(tea.KeyPressMsg{Code: 'j'}, defaultKeys())
	require.Equal(t, 2, p.selected)

	p.update(tea.KeyPressMsg{Code: 'j'}, defaultKeys())
	require.Equal(t, 2, p.selected, "j past end clamps")

	p.update(tea.KeyPressMsg{Code: 'k'}, defaultKeys())
	require.Equal(t, 1, p.selected)
}

func TestSourcesPane_Filter(t *testing.T) {
	srcs := mkSources("@alpha", "@beta", "@gamma", "@delta")
	p := newSourcesPane(srcs, srcs[0], nil)

	p.setFilter("a")
	visible := p.visibleSources()
	require.Len(t, visible, 4) // all 4 handles contain 'a'

	p.setFilter("be")
	visible = p.visibleSources()
	require.Len(t, visible, 1)
	require.Equal(t, "@beta", visible[0].Handle)

	p.setFilter("")
	visible = p.visibleSources()
	require.Len(t, visible, 4)
}

func TestSourcesPane_View_NoNestedStyleArtifacts(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	srcs := mkSources("@a", "@duck")
	p := newSourcesPane(srcs, srcs[0], srcs[1])
	out := strings.Join(p.rows(pr, 40), "\n")
	require.Contains(t, out, pr.Active.Sprint("@duck"))
	require.Equal(t, "▸ @a \n  @duck*", ansi.Strip(out))
}

func TestSourcesPane_View_ListsHandles(t *testing.T) {
	srcs := mkSources("@one", "@two", "@three")
	p := newSourcesPane(srcs, srcs[0], nil)
	out := strings.Join(p.rows(output.NewPrinting(), 40), "\n")
	for _, h := range []string{"@one", "@two", "@three"} {
		require.True(t, strings.Contains(out, h), "view should contain %q; got: %s", h, out)
	}
}
