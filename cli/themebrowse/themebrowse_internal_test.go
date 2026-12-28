package themebrowse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	teatest "github.com/charmbracelet/x/exp/teatest/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

func testConfig(t *testing.T) (Config, *int) {
	t.Helper()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	calls := new(int)
	items := []Item{
		{Name: "catppuccin", Title: "Catppuccin"},
		{Name: "default", Title: "Default", Active: true},
		{Name: "nord"},
		{Name: "mine", Unusable: "broken", Problem: "invalid YAML: [2:9] sequence end token ']' not found", User: true},
	}
	return Config{
		Items: items,
		Pr:    pr,
		Preview: func(i, _ int, _ theme.Background) string {
			*calls++
			return "preview of " + items[i].Name + "\nactor_id  first_name"
		},
	}, calls
}

func keyMsg(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	default:
		r := []rune(s)[0]
		return tea.KeyPressMsg{Code: r, Text: s}
	}
}

func send(m *model, keys ...string) {
	for _, k := range keys {
		m.Update(keyMsg(k))
	}
}

func TestModel_startsOnActive(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	require.Equal(t, 1, m.cursor)
}

func TestModel_navigation(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)

	send(m, "k", "k")
	require.Equal(t, 0, m.cursor, "stops at the top")
	send(m, "j", "j", "j", "j", "j")
	require.Equal(t, 3, m.cursor, "stops at the bottom")
	send(m, "g")
	require.Equal(t, 0, m.cursor)
	send(m, "G")
	require.Equal(t, 3, m.cursor)
}

func TestModel_choose(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)

	send(m, "j", "enter")
	require.Equal(t, "nord", m.chosen)
}

func TestModel_chooseUnusable(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)

	send(m, "G") // Mine, which is broken.
	_, cmd := m.Update(keyMsg("enter"))
	require.Nil(t, cmd, "a broken theme can't be chosen")
	require.Empty(t, m.chosen)
}

func TestModel_quit(t *testing.T) {
	for _, k := range []string{"q", "esc"} {
		cfg, _ := testConfig(t)
		m := newModel(cfg)
		_, cmd := m.Update(keyMsg(k))
		require.NotNil(t, cmd, k)
		require.IsType(t, tea.QuitMsg{}, cmd(), k)
		require.Empty(t, m.chosen, k)
	}
}

func TestModel_view(t *testing.T) {
	cfg, calls := testConfig(t)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 12})

	v := m.content()
	t.Logf("\n%s", v)
	require.Contains(t, v, "▸ default*")
	require.Contains(t, v, "preview of default")
	require.Contains(t, v, "mine")
	require.NotContains(t, v, "broken", "a broken theme's name isn't tagged")
	for i, line := range strings.Split(v, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 70, "line %d is too wide", i)
	}
	require.Len(t, strings.Split(v, "\n"), 12)

	// Previews are cached.
	m.content()
	require.Equal(t, 1, *calls)

	// A new width rebuilds the preview.
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 12})
	require.Contains(t, m.content(), "preview of default")
	require.Equal(t, 2, *calls)

	// A broken theme's preview explains it, so the browser doesn't repeat
	// its problem.
	send(m, "G")
	v = m.content()
	require.Contains(t, v, "preview of mine")
	require.NotContains(t, v, "invalid YAML")
	require.Equal(t, 3, *calls)
}

func TestModel_viewScrolls(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	// At height 5 the padding rows go, leaving three list rows.
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 5})

	send(m, "G")
	v := m.content()
	require.Contains(t, v, "▸ mine")
	require.NotContains(t, v, "catppuccin")
}

func TestModel_viewNarrow(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 25, Height: 10})

	v := m.content()
	require.Contains(t, v, "default")
	require.NotContains(t, v, "preview of", "no room for the preview")
}

// TestRun drives the program through teatest: move down, choose.
func TestRun(t *testing.T) {
	cfg, _ := testConfig(t)
	tm := teatest.NewTestModel(t, newModel(cfg), teatest.WithInitialTermSize(80, 24))
	teatest.WaitFor(t, tm.Output(), func(out []byte) bool {
		return bytes.Contains(out, []byte("preview of default"))
	}, teatest.WithDuration(2*time.Second), teatest.WithCheckInterval(10*time.Millisecond))

	tm.Send(keyMsg("j"))
	tm.Send(keyMsg("enter"))
	tm.WaitFinished(t, teatest.WithFinalTimeout(2*time.Second))
	fm, ok := tm.FinalModel(t).(*model)
	require.True(t, ok)
	require.Equal(t, "nord", fm.chosen)
}

// TestRun_canceled checks that a canceled context ends the browser with the
// context's error.
func TestRun_canceled(t *testing.T) {
	cfg, _ := testConfig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, &bytes.Buffer{}, &bytes.Buffer{}, cfg)
	require.ErrorIs(t, err, context.Canceled)
}

// TestPreview checks that the preview contains each part of the sample.
func TestPreview(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	got, err := Preview(pr)
	require.NoError(t, err)
	t.Logf("\n%s", got)
	plain := ansi.Strip(got)
	require.Contains(t, plain, cmdText+"\nid  name      rating  active  updated     notes")
	require.Contains(t, plain, cmdJSON+"\n"+`{"id": 1, "name": "PENELOPE", "notes": null}`)
	require.Contains(t, plain, cmdSQL+"\n"+previewSQL)
	require.Contains(t, plain, cmdDiff+"\n--- @prod.actor\n+++ @dev.actor\n@@ -1,2 +1,2 @@")
	require.Contains(t, plain, "+2  NICK      2.99  false  2026-12-19  Drama")
	require.Contains(t, got, "\x1b[", "the preview is colored")
	for _, line := range strings.Split(plain, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 56, line)
	}
}

// TestModel_viewColors checks the browser's own styling: muted borders, and
// the key that chooses a theme in bold.
func TestModel_viewColors(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Pr = output.NewPrinting()
	cfg.Pr.EnableColor(true)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 14})

	v := m.content()
	require.Contains(t, v, cfg.Pr.Muted.Sprint("│"), "the rule between the panes is muted")
	for k, desc := range map[string]string{"↑/↓": "up/down", "enter": "use theme", "q": "quit"} {
		require.Contains(t, v, " "+k+cfg.Pr.Muted.Sprint(" "+desc),
			"key %s is in the normal text color, its description muted", k)
	}
	require.Contains(t, v, cfg.Pr.Muted.Sprint(" use theme"))
	require.Contains(t, v, browse.Restyle(cfg.Pr, cfg.Pr.Muted, colorz.AttrStrikethrough, 0)("mine"),
		"a broken theme's name is muted and struck through")
	require.NotContains(t, v, "broken")
	for i, line := range strings.Split(v, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 70, "line %d is too wide", i)
	}
}

// TestModel_gap checks that the gap between the list and the preview is wide
// on a wide screen, and narrows to leave the preview room on a narrow one.
func TestModel_gap(t *testing.T) {
	// The widest list row is "  catppuccin ": 13 columns.
	const listWidth = 13
	gapAt := func(width int) int {
		cfg, _ := testConfig(t)
		m := newModel(cfg)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 10})
		for _, line := range strings.Split(m.content(), "\n") {
			if i := strings.Index(line, "preview of default"); i >= 0 {
				return ansi.StringWidth(line[:i]) - listWidth
			}
		}
		t.Fatal("preview not found")
		return 0
	}
	require.Equal(t, 8, gapAt(120))
	require.Equal(t, 3, gapAt(70))
	require.Equal(t, 5, gapAt(listWidth+5+56+2))
}

// TestModel_viewRule checks that the rule between the panes runs from the
// header row to the end of the longer pane, not to the bottom of the screen.
func TestModel_viewRule(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})

	var ruled int
	for _, line := range strings.Split(m.content(), "\n") {
		if strings.Contains(line, "│") {
			ruled++
		}
	}
	// The header row, the blank row, and the list: three built-in themes, a
	// blank row, the "user" subheading, and one user theme.
	require.Equal(t, 8, ruled)
}

// TestModel_viewGroups checks that user themes are listed after the built-in
// themes, under a "user" subheading, and that the preview's header row is
// the highlighted theme's title, or its name if it has none.
func TestModel_viewGroups(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})

	lines := strings.Split(m.content(), "\n")
	var names []string
	for _, line := range lines {
		left, _, _ := strings.Cut(line, "│")
		names = append(names, strings.TrimSpace(left))
	}
	require.Equal(t, []string{
		"", "THEMES", "", "catppuccin", "▸ default*", "nord", "", "user", "mine",
	}, names[:9])
	header := func() string {
		_, right, _ := strings.Cut(strings.Split(m.content(), "\n")[1], "│")
		return strings.TrimSpace(right)
	}
	require.Equal(t, "Default", header(), "the header row shows the title")
	send(m, "j")
	require.Equal(t, "nord", header(), "no title: the name")
}

// TestCommandLine checks how an example's command is split and styled.
func TestCommandLine(t *testing.T) {
	require.Equal(t, []string{"$", "sq", "'.actor | .[0:1] | .id, .name'", "--jsonl"},
		splitCommand(`$ sq '.actor | .[0:1] | .id, .name' --jsonl`))

	pr := output.NewPrinting()
	pr.EnableColor(true)
	got := commandLine(pr, cmdDiff)
	require.Equal(t, cmdDiff, ansi.Strip(got))
	tagSpec := pr.Tag.Spec()
	tagSpec.Attrs = (tagSpec.Attrs | colorz.AttrFaint) &^ colorz.AttrBold
	require.True(t, strings.HasPrefix(got, colorz.NewStyle(tagSpec).Sprint("$")+" "), "the prompt is a faint tag color")
	require.Contains(t, got, pr.Muted.Sprint("sq")+" "+pr.Muted.Sprint("diff"), "sq and diff are muted")
	require.Contains(t, got, pr.Muted.Sprint("--data"))

	handleSpec := pr.Handle.Spec()
	handleSpec.Attrs = (handleSpec.Attrs | colorz.AttrFaint) &^ colorz.AttrBold
	require.Contains(t, got, colorz.NewStyle(handleSpec).Sprint("@prod.actor"), "handles are faint")
	strSpec := pr.String.Spec()
	strSpec.Attrs = (strSpec.Attrs | colorz.AttrFaint) &^ colorz.AttrBold
	require.Contains(t, commandLine(pr, cmdText), colorz.NewStyle(strSpec).Sprint("'.actor | .[0:2]'"),
		"the query is faint")

	pr.EnableColor(false)
	require.Equal(t, cmdDiff, commandLine(pr, cmdDiff))
}

// TestModel_viewDividerStable checks that the divider stays in the same
// column as the list scrolls, even when the widest row scrolls out of view.
func TestModel_viewDividerStable(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	// Two list rows: the widest row, "mine  broken", is out of view at the
	// top of the list.
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 7})
	col := func() int {
		left, _, found := strings.Cut(strings.Split(m.content(), "\n")[1], "│")
		require.True(t, found)
		return ansi.StringWidth(left)
	}
	send(m, "g")
	top := col()
	send(m, "G")
	require.Equal(t, top, col())
}

// TestSubheading checks that a subheading has the header color, faint and
// without bold, and is plain when color is off.
func TestSubheading(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	spec := pr.Header.Spec()
	require.NotZero(t, spec.Attrs&colorz.AttrBold, "the test needs a bold header style")
	spec.Attrs = (spec.Attrs | colorz.AttrFaint) &^ colorz.AttrBold
	require.Equal(t, colorz.NewStyle(spec).Sprint("EXAMPLES"), browse.Subheading(pr, "EXAMPLES"))

	pr.EnableColor(false)
	require.Equal(t, "EXAMPLES", browse.Subheading(pr, "EXAMPLES"))
}

// TestModel_viewDescription checks that a description is wrapped to the
// preview pane, above the preview, rather than cut.
func TestModel_viewDescription(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Items[1].Description = "Deep blues with bright accents, after Tokyo at night. Night and Day styles."
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})

	var right []string
	for _, line := range strings.Split(m.content(), "\n") {
		if _, r, ok := strings.Cut(line, "│"); ok {
			right = append(right, strings.TrimSpace(r))
			require.LessOrEqual(t, ansi.StringWidth(line), 60-2, "the last columns stay empty: %q", line)
		}
		require.LessOrEqual(t, ansi.StringWidth(line), 60, line)
	}
	text := strings.Join(right, " ")
	require.Contains(t, text, "Deep blues with bright accents, after Tokyo at night. Night and Day styles.")
	require.NotContains(t, text, "…", "not cut")
	require.Contains(t, right, "preview of default")
}

// TestModel_moreIndicators checks the "↑ N more" and "↓ N more" rows when the
// list doesn't fit, and "↓ more" when the preview is cut off.
func TestModel_moreIndicators(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Preview = func(int, int, theme.Background) string { return strings.Repeat("line\n", 20) }
	m := newModel(cfg)
	// Four list rows: the screen less the blank top row, the header and
	// blank rows, and the two blank rows and help line at the bottom.
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 10})

	left := func() []string {
		var rows []string
		for _, line := range strings.Split(m.content(), "\n")[3:] {
			l, _, ok := strings.Cut(line, "│")
			if !ok {
				break
			}
			rows = append(rows, strings.TrimSpace(l))
		}
		return rows
	}

	send(m, "g")
	require.Equal(t, []string{"▸ catppuccin", "default*", "nord", "↓ 1 more"}, left(),
		"the blank row and user subheading aren't counted")
	send(m, "G")
	require.Equal(t, []string{"↑ 3 more", "", "user", "▸ mine"}, left())

	lines := strings.Split(m.content(), "\n")
	_, last, _ := strings.Cut(lines[6], "│")
	require.Equal(t, "↓ more", strings.TrimSpace(last), "the preview is cut off")

	// A list that fits has no indicators.
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 20})
	for _, row := range left() {
		require.NotContains(t, row, "more")
	}
}

// TestModel_scrollCounts walks a long list down and back up, and checks that
// the cursor is always shown, and that the counts in the indicators and the
// themes shown add up to all the themes.
func TestModel_scrollCounts(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	var items []Item
	for i := range 12 {
		items = append(items, Item{Name: fmt.Sprintf("b%02d", i)})
	}
	for i := range 10 {
		items = append(items, Item{Name: fmt.Sprintf("u%02d", i), User: true})
	}
	m := newModel(Config{Items: items, Pr: pr, Preview: func(int, int, theme.Background) string { return "x" }})
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})

	check := func() {
		t.Helper()
		var shown, more int
		var sawCursor bool
		for _, line := range strings.Split(m.content(), "\n")[3:] {
			l, _, ok := strings.Cut(line, "│")
			if !ok {
				break
			}
			l = strings.TrimSpace(l)
			var n int
			switch {
			case strings.HasPrefix(l, "↑ "), strings.HasPrefix(l, "↓ "):
				_, err := fmt.Sscanf(l[len("↑ "):], "%d more", &n)
				require.NoError(t, err, l)
				more += n
			case strings.HasPrefix(l, "▸ "):
				sawCursor = true
				shown++
			case l == "" || l == "user":
			default:
				shown++
			}
		}
		require.True(t, sawCursor, "cursor %d not shown", m.cursor)
		require.Equal(t, len(items), shown+more, "cursor %d", m.cursor)
	}

	send(m, "g")
	for range len(items) {
		check()
		send(m, "j")
	}
	for range len(items) {
		check()
		send(m, "k")
	}
}

// TestRun_choose drives Run itself, with key presses as input: move down,
// then choose.
func TestRun_choose(t *testing.T) {
	cfg, _ := testConfig(t)
	out := &bytes.Buffer{}
	got, err := Run(context.Background(), strings.NewReader("j\r"), out, cfg)
	require.NoError(t, err)
	require.Equal(t, "nord", got)
}

// bigConfig returns a config with 12 built-in and 10 user themes.
func bigConfig(t *testing.T) Config {
	t.Helper()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	var items []Item
	for i := range 12 {
		items = append(items, Item{Name: fmt.Sprintf("b%02d", i)})
	}
	for i := range 10 {
		items = append(items, Item{Name: fmt.Sprintf("u%02d", i), User: true})
	}
	return Config{Items: items, Pr: pr, Preview: func(int, int, theme.Background) string { return "preview" }}
}

// leftRows returns the list pane's rows below the header, trimmed.
func leftRows(content string) []string {
	var rows []string
	for _, line := range strings.Split(content, "\n") {
		l, _, ok := strings.Cut(line, "│")
		if !ok {
			continue
		}
		rows = append(rows, strings.TrimSpace(l))
	}
	if len(rows) > 2 {
		rows = rows[2:] // The header row and the blank row under it.
	}
	return rows
}

// TestModel_scrollAfterGrow checks that when the screen grows after
// scrolling to the end, the list fills it, rather than leaving empty rows.
func TestModel_scrollAfterGrow(t *testing.T) {
	m := newModel(bigConfig(t))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	send(m, "G")
	m.content()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	rows := leftRows(m.content())
	var empty int
	for _, r := range rows {
		if r == "" {
			empty++
		}
	}
	// One empty row is the blank row before the user subheading.
	require.LessOrEqual(t, empty, 1, "rows: %q", rows)
	require.Contains(t, rows, "▸ u09")
}

// TestModel_viewHeights checks that the content is never taller than the
// screen, and that the cursor's theme is shown whenever there's a list row.
func TestModel_viewHeights(t *testing.T) {
	for _, width := range []int{20, 80} {
		for height := 1; height <= 14; height++ {
			m := newModel(bigConfig(t))
			m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			for _, k := range []string{"g", "j", "G"} {
				send(m, k)
				lines := strings.Split(m.content(), "\n")
				require.LessOrEqual(t, len(lines), height, "%dx%d after %s", width, height, k)
				if height >= 5 {
					require.Contains(t, m.content(), "▸ ", "%dx%d after %s", width, height, k)
				}
			}
		}
	}
}

// TestModel_viewLongNames checks that a long title is cut to the pane, and
// that a long theme name doesn't push the preview off the screen.
func TestModel_viewLongNames(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Items[1].Title = strings.Repeat("界", 30)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	for _, line := range strings.Split(m.content(), "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 60-2, line)
	}

	cfg, _ = testConfig(t)
	cfg.Items = append(cfg.Items, Item{Name: strings.Repeat("x", 79), User: true})
	m = newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	require.Contains(t, m.content(), "preview of default", "the preview is still shown")
}

// TestModel_viewWrapLongWords checks that a description with a word wider
// than the pane is broken, not cut.
func TestModel_viewWrapLongWords(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Items[1].Description = strings.Repeat("界", 25)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 14})
	var right strings.Builder
	for _, line := range strings.Split(m.content(), "\n") {
		if _, r, ok := strings.Cut(line, "│"); ok {
			right.WriteString(strings.TrimSpace(r))
		}
	}
	require.Contains(t, right.String(), strings.Repeat("界", 25))
	require.NotContains(t, right.String(), "界…")
}

// TestDeemphasis checks how text is de-emphasized: faint, unless the theme
// avoids faint by giving its muted style an attribute and no color, as the
// contrast theme does with italic.
func TestDeemphasis(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	require.Equal(t, colorz.AttrFaint, browse.Deemphasis(pr), "default: muted is faint")

	pr.Muted = colorz.NewStyle(colorz.Spec{Fg: colorz.IndexColor(102)})
	require.Equal(t, colorz.AttrFaint, browse.Deemphasis(pr), "a muted color: faint")

	pr.Muted = colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrItalic})
	require.Equal(t, colorz.AttrItalic, browse.Deemphasis(pr), "contrast: italic, not faint")
	got := browse.Quiet(pr, pr.String)("x")
	require.NotRegexp(t, `\x1b\[(\d+;)*2[;m]`, got, "no faint")
	require.Regexp(t, `\x1b\[(\d+;)*3[;m]`, got, "italic")
}

// changeFiles sends the two checks for changed theme files that make the
// browser reload the themes.
func changeFiles(m *model) {
	changed := stateMsg(m.loadedState + "changed")
	m.Update(changed)
	m.Update(changed)
}

// TestModel_noReload checks that without Reload, the browser doesn't check
// for changed theme files.
func TestModel_noReload(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Reload = nil
	cfg.State = func() string { return "" }
	m := newModel(cfg)
	require.Nil(t, m.Init())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 14})
	require.NotContains(t, m.content(), "reload")
	require.Contains(t, m.content(), "enter use theme   m light mode   q quit")
}

// TestModel_reload checks a reload after theme files change: the themes are read again, previews
// are rebuilt, the cursor stays on the same theme, and the help line says
// what happened.
func TestModel_reload(t *testing.T) {
	cfg, calls := testConfig(t)
	var reloadErr error
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		if reloadErr != nil {
			return nil, nil, reloadErr
		}
		items := []Item{{Name: "added"}, {Name: "catppuccin"}, {Name: "default", Active: true}, {Name: "nord"}}
		return items, func(i, _ int, _ theme.Background) string { return "new preview of " + items[i].Name }, nil
	}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 14})
	send(m, "j") // Nord.
	require.Contains(t, m.content(), "preview of nord")
	before := *calls

	changeFiles(m)
	v := m.content()
	require.Equal(t, "nord", m.cfg.Items[m.cursor].Name, "the cursor stays on nord")
	require.Contains(t, v, "new preview of nord")
	require.Contains(t, v, "added")
	require.Contains(t, v, "Reloaded: no themes of your own yet.")
	require.Equal(t, before, *calls, "the old previews aren't used")

	send(m, "j")
	require.NotContains(t, m.content(), "Reloaded", "the notice lasts until the next key")

	reloadErr = errors.New("permission denied")
	changeFiles(m)
	require.Contains(t, m.content(), "Can't reload your themes: permission denied")
	require.Len(t, m.cfg.Items, 4, "a failed reload keeps the themes")
}

// TestModel_noUserThemes checks the placeholder listed when there are no
// user themes: shown under "user", highlighted with its own pane, never
// chosen, not counted as a theme, and gone once a user theme exists.
func TestModel_noUserThemes(t *testing.T) {
	cfg, calls := testConfig(t)
	cfg.Items = cfg.Items[:3] // No user themes.
	cfg.NoUserThemes = Item{Name: "none yet", Title: "Your own themes", Description: "Add one."}
	cfg.NoUserThemesBody = func(int) string { return "Directory:  ~/.config/sq/themes" }
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})

	send(m, "G")
	v := m.content()
	require.Contains(t, leftRows(v), "user")
	require.Contains(t, leftRows(v), "▸ none yet")
	require.Contains(t, v, "Your own themes")
	require.Contains(t, v, "Add one.")
	require.Contains(t, v, "Directory:  ~/.config/sq/themes")
	lines := strings.Split(v, "\n")
	require.NotContains(t, lines[len(lines)-1], "use theme", "the help line doesn't offer enter")
	before := *calls

	_, cmd := m.Update(keyMsg("enter"))
	require.Nil(t, cmd, "the placeholder can't be chosen")
	require.Empty(t, m.chosen)
	require.Equal(t, before, *calls, "no preview is built for it")

	// With a user theme, there's no placeholder.
	cfg, _ = testConfig(t)
	cfg.NoUserThemes = Item{Name: "none yet"}
	m = newModel(cfg)
	require.NotContains(t, m.content(), "none yet")
}

// TestModel_titleRow checks that the row with the theme's title has nothing
// else in it, which would look like information about the theme.
func TestModel_titleRow(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 12})
	send(m, "g")
	for _, title := range []string{"Catppuccin", "Default", "nord", "mine"} {
		row := strings.Split(m.content(), "\n")[1]
		require.Regexp(t, "^  THEMES +│ +"+title+"$", row)
		send(m, "j")
	}
}

// TestModel_userGroupStyles checks the user subheading (muted and bold) and
// the placeholder under it (the hint style), which must differ.
func TestModel_userGroupStyles(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Items = cfg.Items[:3]
	cfg.NoUserThemes = Item{Name: "none yet"}
	cfg.Pr = output.NewPrinting()
	cfg.Pr.EnableColor(true)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	v := m.content()
	require.Contains(t, v, cfg.Pr.Header.Sprint("user"), "the user subheading is styled like THEMES")
	require.Contains(t, v, cfg.Pr.Header.Sprint("THEMES"))
	require.Contains(t, v, cfg.Pr.Hint.Sprint("none yet"))
}

// TestModel_starterPreview checks that the starter gets enough room for
// its schema comment, without hiding the list when browsing other themes.
func TestModel_starterPreview(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	var items []Item
	for _, name := range []string{
		"default", "catppuccin", "contrast", "darcula", "github",
		"gruvbox", "nord", "rose-pine", "solarized", "tokyonight",
	} {
		items = append(items, Item{Name: name, Active: name == "tokyonight"})
	}
	const line = "  # $schema: https://sq.io/jsonschema/latest/theme.schema.json"
	cfg := Config{
		Items: items, Pr: pr, Preview: func(int, int, theme.Background) string { return "preview" },
		NoUserThemes: Item{Name: "none yet", Title: "Your own themes", Description: "Add one."},
		NoUserThemesBody: func(width int) string {
			if width < 62 {
				// A wrapped starter needs all 18 available rows.
				return strings.Repeat("wrapped\n", 17) + "last line"
			}
			return line
		},
	}
	m := newModel(cfg)
	send(m, "G")
	for _, cols := range []int{80, 79, 74, 68, 67, 66, 64, 48, 80} {
		m.Update(tea.WindowSizeMsg{Width: cols, Height: 24})
		view := m.content()
		if cols >= 64 {
			require.Contains(t, view, line, "width %d", cols)
		} else {
			require.Contains(t, view, "last line")
			require.NotContains(t, view, "↓ more")
		}
		if cols >= 80 {
			require.Contains(t, leftRows(view), "▸ none yet")
		}
		send(m, "k")
		require.Contains(t, m.content(), "▸ tokyonight*", "width %d", cols)
		send(m, "G")
	}
}

// TestModel_reloadErrorShown checks that a failed reload is reported at 80
// columns, in full, in the row above the help line, which keeps its keys.
func TestModel_reloadErrorShown(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		return nil, nil, errors.New("read themes dir: permission denied")
	}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 14})
	require.Empty(t, noticeLine(m.content()), "the row above the help line is blank without a notice")

	changeFiles(m)
	require.Equal(t, " ✗ Can't reload your themes: read themes dir: permission denied", noticeLine(m.content()))
	help := lastLine(m.content())
	require.Equal(t, " ↑/↓ up/down   enter use theme   m light mode   q quit", help, "the keys stay")

	send(m, "j")
	require.Empty(t, noticeLine(m.content()), "the notice lasts until the next key")
}

// TestModel_noticeShortWindow checks that in a window too short for a row
// above the help line, the notice is in the help line, beside the keys:
// their full descriptions if the notice fits beside them, else the short
// ones, with the notice cut short if need be.
func TestModel_noticeShortWindow(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		return nil, nil, errors.New("read themes dir: permission denied")
	}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 5})
	changeFiles(m)
	// The full keys fit at 80, but would leave the notice no room.
	help := lastLine(m.content())
	require.Contains(t, help, "enter use   m light   q quit")
	require.Contains(t, help, "✗ Can't reload your")
	require.True(t, strings.HasSuffix(help, "…"), "the notice is cut short: %q", help)
	require.LessOrEqual(t, ansi.StringWidth(help), 80-2)

	m.Update(tea.WindowSizeMsg{Width: 160, Height: 5})
	changeFiles(m)
	help = lastLine(m.content())
	require.Contains(t, help, "enter use theme   m light mode   q quit")
	require.True(t, strings.HasSuffix(help, "permission denied"), help)

	// At height 6 there's a row above the help line for it, and the keys
	// are in full; so too where there's no room for the preview.
	for _, width := range []int{80, 30} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 6})
		changeFiles(m)
		require.Len(t, strings.Split(m.content(), "\n"), 6)
		require.Contains(t, noticeLine(m.content()), "✗ Can't reload your", width)
		require.NotContains(t, lastLine(m.content()), "Can't reload", width)
	}
}

// noticeLine returns the row above the help line in s, where a notice
// goes.
func noticeLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return ansi.Strip(lines[len(lines)-2])
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return lines[len(lines)-1]
}

// TestWrapPath checks that a long path breaks after separators where it
// can, and within a segment only when the segment is too wide.
func TestWrapPath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path  string
		width int
		want  []string
	}{
		{"~/.config/sq/themes", 40, []string{"~/.config/sq/themes"}},
		{
			"/tmp/sq-theme-walkthrough/themes/broken-example.yml", 34,
			[]string{"/tmp/sq-theme-walkthrough/themes/", "broken-example.yml"},
		},
		{"/a/bbbbbbbbbbbb/c", 6, []string{"/a/", "bbbbbb", "bbbbbb", "/c"}},
		{`C:\Users\alice\AppData\sq\themes`, 16, []string{`C:\Users\alice\`, `AppData\sq\`, `themes`}},
		{"x", 0, []string{"x"}},
		// A character wider than the width still makes progress.
		{"/日本/x", 1, []string{"/", "日", "本", "/", "x"}},
		{"/home/日本語/x.yml", 5, []string{"/", "home/", "日本", "語/", "x.yml"}},
	} {
		got := browse.WrapPath(tc.path, tc.width)
		require.Equal(t, tc.want, got, "%q at %d", tc.path, tc.width)
		require.Equal(t, tc.path, strings.Join(got, ""))
	}
}

// TestModel_unusableNoPreview checks that an unusable theme whose preview is
// empty shows its problem, in the error style.
func TestModel_unusableNoPreview(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Pr.EnableColor(true)
	cfg.Preview = func(int, int, theme.Background) string { return "" }
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	send(m, "G")
	require.Contains(t, m.content(), cfg.Pr.Error.Sprint("invalid YAML: [2:9] sequence end token ']' not found"))
}

// TestModel_descPadding checks that a short description is padded to the
// height of the longest, so that the details below start on the same row
// whichever theme is highlighted.
func TestModel_descPadding(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	items := []Item{
		{Name: "one", Description: "Short."},
		{Name: "two", Description: strings.Repeat("A longer description that wraps. ", 3)},
		{Name: "three"},
	}
	cfg := Config{Items: items, Pr: pr, Preview: func(int, int, theme.Background) string { return "Source: built-in" }}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})

	row := func() int {
		for i, line := range strings.Split(m.content(), "\n") {
			if strings.Contains(line, "Source: built-in") {
				return i
			}
		}
		t.Fatal("details not found")
		return 0
	}
	first := row()
	send(m, "j")
	require.Equal(t, first, row(), "the details don't move")
	send(m, "j")
	require.Equal(t, first, row(), "nor for a theme without a description")

	// A user theme's long description doesn't add rows to the built-in
	// themes: it takes its own.
	items = append(items, Item{Name: "mine", User: true, Description: strings.Repeat("Very long. ", 40)})
	cfg.Items = items
	m = newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	require.Equal(t, first, row(), "built-in themes ignore the user theme")
	send(m, "G")
	require.Greater(t, row(), first, "the user theme's description takes more rows")

	// A user theme without a description isn't padded: its details are
	// right below the header.
	items = append(items[:3], Item{Name: "plain", User: true})
	cfg.Items = items
	m = newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	send(m, "G")
	require.Less(t, row(), first, "the user theme's details move up")
}

// TestModel_helpChoose checks that the help line lists enter only for a
// theme it can choose: not for a broken one.
func TestModel_helpChoose(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	help := func() string {
		lines := strings.Split(m.content(), "\n")
		return lines[len(lines)-1]
	}
	require.Contains(t, help(), "enter use theme")
	send(m, "G") // The broken user theme, mine.
	require.NotContains(t, help(), "enter")
	require.Contains(t, help(), "↑/↓ up/down   q quit")
	send(m, "g")
	require.Contains(t, help(), "enter use theme")
}

// TestModel_mode checks the m key: it switches the preview between dark and
// light mode, starting with Config.Mode, and the help line says which mode it
// switches to. The mode stays the same on the next theme, in a resized window
// and after a reload. While the d key is asking, m cancels, like any other key.
func TestModel_mode(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Items[2].DeletePath = "/x/nord.yml"
	cfg.Delete = func(Item) (string, error) { return "", nil }
	built := map[string]int{}
	cfg.Mode = theme.Light
	cfg.Preview = func(i, _ int, mode theme.Background) string {
		text := cfg.Items[i].Name + " in " + mode.String() + " mode"
		built[text]++
		return text
	}
	cfg.Reload = func() ([]Item, PreviewFunc, error) { return cfg.Items, cfg.Preview, nil }
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 14})
	require.Contains(t, m.content(), "default in light mode")
	require.Contains(t, lastLine(m.content()), "enter use theme   m dark mode   q quit")

	send(m, "m")
	require.Contains(t, m.content(), "default in dark mode")
	require.Contains(t, lastLine(m.content()), "enter use theme   m light mode   q quit")

	send(m, "m")
	require.Contains(t, m.content(), "default in light mode")
	require.Equal(t, 1, built["default in light mode"], "it's kept from the first time")

	send(m, "m", "j")
	require.Contains(t, m.content(), "nord in dark mode")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	require.Contains(t, m.content(), "nord in dark mode")
	changeFiles(m)
	require.Contains(t, m.content(), "nord in dark mode")
	require.Equal(t, 3, built["nord in dark mode"], "it's built again for the new width, and after the reload")

	send(m, "d")
	require.NotNil(t, m.deleting)
	send(m, "m")
	require.Nil(t, m.deleting)
	require.Contains(t, m.content(), "nord in dark mode")

	send(m, "enter")
	require.Equal(t, "nord", m.chosen)
}

// TestModel_modeNoExamples checks that there's no m key on a broken theme, or
// on the placeholder for no user themes. Neither has a preview in a theme's
// colors, so m there would only change the other themes, out of sight.
func TestModel_modeNoExamples(t *testing.T) {
	for _, name := range []string{"mine", "none yet"} {
		cfg, _ := testConfig(t)
		if name == "none yet" {
			cfg.Items = cfg.Items[:3]
			cfg.NoUserThemes = Item{Name: name}
		}
		m := newModel(cfg)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 14})
		send(m, "G")
		require.Contains(t, leftRows(m.content()), "▸ "+name)
		require.Contains(t, lastLine(m.content()), "up/down   q quit")
		send(m, "m", "g")
		require.Contains(t, lastLine(m.content()), "m light mode", "still in dark mode after m on %s", name)
	}
}

// TestModel_create checks the c key: on the placeholder for no user
// themes, it creates a theme, reloads, highlights the new theme and shows
// the notice; elsewhere it does nothing, and it's in the help line only on
// the placeholder. A failure is shown as an error.
func TestModel_create(t *testing.T) {
	cfg, _ := testConfig(t)
	builtins := cfg.Items[:3]
	cfg.Items = builtins
	cfg.NoUserThemes = Item{Name: "none yet", Title: "Your own themes"}
	cfg.NoUserThemesBody = func(int) string { return "" }
	var created bool
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		items := slices.Clone(builtins)
		if created {
			items = append(items, Item{Name: "personal", User: true})
		}
		return items, cfg.Preview, nil
	}
	var createErr error
	calls := 0
	cfg.Create = func() (string, string, error) {
		calls++
		if createErr != nil {
			return "", "", createErr
		}
		created = true
		return "personal", "/home/alice/.config/sq/themes/personal.yml", nil
	}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	help := func() string {
		lines := strings.Split(m.content(), "\n")
		return lines[len(lines)-1]
	}

	// On a built-in theme, c does nothing and isn't offered.
	require.NotContains(t, help(), "create theme")
	send(m, "c")
	require.Equal(t, 0, calls)

	send(m, "G")
	require.Equal(t, " ↑/↓ up/down   c create theme   q quit", help())
	createErr = errors.New("permission denied")
	send(m, "c")
	require.Equal(t, 1, calls)
	require.Equal(t, " ✗ Can't create the theme: permission denied", noticeLine(m.content()))
	require.True(t, m.cfg.Items[m.cursor].placeholder, "a failure leaves the cursor where it was")

	createErr = nil
	send(m, "c")
	require.Equal(t, 2, calls)
	require.Equal(t, "personal", m.cfg.Items[m.cursor].Name, "the new theme is highlighted")
	// Without an editor, there's no e key: edit the file elsewhere.
	require.Equal(t, " ✓ Created personal.yml: press enter to use it, or edit the file to change it.",
		noticeLine(m.content()))
	require.NotContains(t, leftRows(m.content()), "none yet")
	require.NotContains(t, help(), "create theme")

	// The new theme is gone by the time the themes are read again: the
	// notice is the reload's, not one about the theme highlighted.
	created = false
	cfg.Create = func() (string, string, error) { return "personal", "/x/personal.yml", nil }
	m = newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	send(m, "G", "c")
	require.Equal(t, " ✓ Reloaded: no themes of your own yet.", noticeLine(m.content()))
}

// TestModel_deleteHelpNarrow checks that while the d key's question is open,
// the help line says that y deletes, even in a window so narrow that the help
// line uses short descriptions.
func TestModel_deleteHelpNarrow(t *testing.T) {
	cfg, _ := testConfig(t)
	m := newModel(cfg)
	m.deleting = &cfg.Items[3]
	for _, width := range []int{80, 30, 20} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 20})
		require.Contains(t, lastLine(m.content()), "y delete", width)
	}
}

// TestModel_edit checks the e key: on an item with an EditPath, it runs the
// editor and, when the editor exits, reloads the themes and stays on the
// theme; on others it does nothing, and it's in the help line only where
// it works. An editor's error is shown.
func TestModel_edit(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Items[3].EditPath = "/x/mine.yml"
	reloads := 0
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		reloads++
		return cfg.Items, cfg.Preview, nil
	}
	var edited []string
	cfg.Editor = func(path string) error {
		edited = append(edited, path)
		return nil
	}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	help := func() string {
		lines := strings.Split(m.content(), "\n")
		return lines[len(lines)-1]
	}

	// A built-in theme can't be edited.
	require.NotContains(t, help(), "edit theme")
	_, cmd := m.Update(keyMsg("e"))
	require.Nil(t, cmd)
	require.Empty(t, edited)

	send(m, "G")
	require.Contains(t, help(), "e edit theme")
	_, cmd = m.Update(keyMsg("e"))
	require.NotNil(t, cmd, "the editor runs, when Bubble Tea runs the command")
	require.Empty(t, edited, "not before")
	// What Bubble Tea runs: the editor, on the highlighted theme's file.
	run, name := m.editRun()
	require.NoError(t, run.Run())
	require.Equal(t, []string{"/x/mine.yml"}, edited)
	require.Equal(t, "mine", name)

	// The reload puts a new theme before the edited one: the cursor stays
	// on the edited theme.
	items := append([]Item{{Name: "aardvark"}}, cfg.Items...)
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		reloads++
		return items, func(i, _ int, _ theme.Background) string { return "preview of " + items[i].Name }, nil
	}
	m.cfg.Reload = cfg.Reload
	m.Update(editedMsg{name: "mine", file: "mine.yml"})
	require.Equal(t, 1, reloads)
	require.Equal(t, "mine", m.cfg.Items[m.cursor].Name)
	// mine is still broken.
	require.Equal(t, "! Reloaded mine.yml: it's broken.", strings.TrimSpace(noticeLine(m.content())))

	// mine works now, but isn't in use: the notice says how to use it.
	items[4].Unusable, items[4].Problem = "", ""
	m.Update(editedMsg{name: "mine", file: "mine.yml"})
	require.Equal(t, "✓ Reloaded mine.yml: press enter to use it.", strings.TrimSpace(noticeLine(m.content())))

	// mine is in use: the notice needn't say more.
	items[4].Active = true
	m.Update(editedMsg{name: "mine", file: "mine.yml"})
	require.Equal(t, "✓ Reloaded mine.yml.", strings.TrimSpace(noticeLine(m.content())))

	// The editor's errors are sentences, so the notice doesn't add to them.
	m.Update(editedMsg{name: "mine", file: "mine.yml", err: errors.New("there was a problem: exit status 1")})
	require.Equal(t, 4, reloads)
	require.Equal(t, " ✗ There was a problem: exit status 1", noticeLine(m.content()))

	// An error or a file name with a line break stays on the notice's row.
	rows := strings.Count(m.content(), "\n")
	m.Update(editedMsg{name: "mine", file: "mine.yml", err: errors.New("bad\nname")})
	require.Equal(t, rows, strings.Count(m.content(), "\n"))
	require.Equal(t, " ✗ Bad·name", noticeLine(m.content()))
	m.Update(editedMsg{name: "mine", file: "mi\nne.yml"})
	require.Equal(t, rows, strings.Count(m.content(), "\n"))
	require.Equal(t, " ✓ Reloaded mi·ne.yml.", noticeLine(m.content()))

	// The file edited was the one mine extends, the one with the problem:
	// the notice names the theme that enter uses.
	items[4].Active = false
	m.Update(editedMsg{name: "mine", file: "parent.yml"})
	require.Equal(t, "✓ Reloaded parent.yml: press enter to use mine.",
		strings.TrimSpace(noticeLine(m.content())))

	// mine is gone, its file renamed in the editor: the notice is the
	// reload's, not one about the theme highlighted now.
	items = slices.Delete(items, 4, 5)
	m.Update(editedMsg{name: "mine", file: "mine.yml"})
	require.NotEqual(t, "mine", m.cfg.Items[m.cursor].Name)
	require.Equal(t, m.done(m.reloadedNotice()), m.notice)
	require.NotContains(t, noticeLine(m.content()), "mine.yml")

	// Without an editor, there's no e key.
	cfg.Editor = nil
	m = newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	send(m, "G")
	require.NotContains(t, help(), "edit theme")
}

// TestEditorRun checks the adapter that runs Config.Editor for tea.Exec:
// Run runs the editor and returns its error.
func TestEditorRun(t *testing.T) {
	t.Parallel()
	var ran bool
	run := editorRun(func() error {
		ran = true
		return errors.New("exit status 1")
	})
	run.SetStdin(nil)
	run.SetStdout(nil)
	run.SetStderr(nil)
	require.EqualError(t, run.Run(), "exit status 1")
	require.True(t, ran)
}

// TestModel_helpShort checks that when the help line's full descriptions
// don't fit, all the keys switch to short ones, and that at 80 columns the
// short ones fit, even with six keys.
func TestModel_helpShort(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Items[3] = Item{Name: "mine", User: true, EditPath: "/x/mine.yml", DeletePath: "/x/mine.yml"}
	cfg.Reload = func() ([]Item, PreviewFunc, error) { return cfg.Items, cfg.Preview, nil }
	cfg.Editor = func(string) error { return nil }
	cfg.Delete = func(Item) (string, error) { return "", nil }
	m := newModel(cfg)
	send(m, "G")

	m.Update(tea.WindowSizeMsg{Width: 90, Height: 20})
	require.Equal(t, " ↑/↓ up/down   enter use theme   m light mode   e edit theme   d delete theme   q quit",
		lastLine(m.content()))

	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	require.Equal(t, " ↑/↓   enter use   m light   e edit   d delete   q quit", lastLine(m.content()))
	send(m, "m")
	require.Equal(t, " ↑/↓   enter use   m dark   e edit   d delete   q quit", lastLine(m.content()))

	// On the placeholder for no user themes, with the c key.
	cfg, _ = testConfig(t)
	cfg.Items = cfg.Items[:3]
	cfg.NoUserThemes = Item{Name: "none yet"}
	cfg.NoUserThemesBody = func(int) string { return "" }
	cfg.Reload = func() ([]Item, PreviewFunc, error) { return cfg.Items, cfg.Preview, nil }
	cfg.Create = func() (string, string, error) { return "", "", errors.New("unused") }
	m = newModel(cfg)
	send(m, "G")
	m.Update(tea.WindowSizeMsg{Width: 34, Height: 20})
	require.Equal(t, " ↑/↓   c create   q quit", lastLine(m.content()))
}

// TestModel_noticeStyle checks a notice's status mark and styles: a check
// in the success style, or an exclamation mark in the warning style, before text
// in the terminal's own text color; and a cross and the text in the error style
// for what failed.
func TestModel_noticeStyle(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Pr.EnableColor(true)
	fail := false
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		if fail {
			return nil, nil, errors.New("permission denied")
		}
		return cfg.Items, cfg.Preview, nil
	}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	changeFiles(m)
	require.Contains(t, m.content(), "\n "+cfg.Pr.Success.Sprint("✓")+" Reloaded your themes: 1, 1 broken.\n")
	// An edited theme that's still broken: what worked, but left a problem.
	m.Update(editedMsg{name: "mine", file: "mine.yml"})
	require.Contains(t, m.content(), "\n "+cfg.Pr.Warning.Sprint("!")+" Reloaded "+
		cfg.Pr.Location.Sprint("mine.yml")+": it's broken.\n")
	fail = true
	changeFiles(m)
	require.Contains(t, m.content(), "\n "+cfg.Pr.Error.Sprint("✗ Can't reload your themes: permission denied")+"\n")
}

// TestModel_noticeNames checks that a theme's name in a notice has the same style
// as in the list, including in the text from Config.
func TestModel_noticeNames(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Pr.EnableColor(true)
	name, file := cfg.Pr.Name.Sprint, cfg.Pr.Location.Sprint
	cfg.Items[3].DeletePath = "/x/mine.yml"
	cfg.Items[3].DeleteNote = "In use (switches to " + name("default") + ")."
	cfg.Reload = func() ([]Item, PreviewFunc, error) { return cfg.Items, cfg.Preview, nil }
	cfg.Delete = func(Item) (string, error) { return "now using " + name("default"), nil }
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	require.Contains(t, m.content(), "\n  "+name("nord")+" ", "the list's style")
	send(m, "G")
	m.cfg.Items[3].Unusable = ""

	m.Update(editedMsg{name: "mine", file: "parent.yml"})
	require.Contains(t, m.content(),
		" Reloaded "+file("parent.yml")+": press "+m.key("enter")+" to use "+name("mine")+".\n")
	send(m, "d")
	require.Contains(t, m.content(), " Delete "+file("mine.yml")+"? In use (switches to "+name("default")+").\n")
	send(m, "y")
	require.Contains(t, m.content(), " Deleted "+file("mine.yml")+": now using "+name("default")+".\n")
}

// TestModel_noticeShade checks the background of a notice: from the left edge
// of the window to a column after the text, also if the text is cut. The row has
// none without a notice, and neither does a notice in the help line, in a window
// too short for a row of its own.
func TestModel_noticeShade(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Pr.EnableColor(true)
	cfg.NoticeShade = colorz.RGBColor(53, 57, 64)
	const on = "\x1b[48;2;53;57;64m"
	cfg.Items[3].DeletePath = "/x/mine.yml"
	cfg.Reload = func() ([]Item, PreviewFunc, error) { return cfg.Items, cfg.Preview, nil }
	cfg.Delete = func(Item) (string, error) { return "", errors.New("permission denied") }
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	require.NotContains(t, m.content(), on)

	for _, tc := range []struct {
		width int
		keys  []string
		want  string
	}{
		{80, []string{"G", "d"}, " ! Delete mine.yml? "},
		{80, []string{"G", "d", "y"}, " ✗ Can't delete mine.yml: permission denied "},
		{30, []string{"G", "d", "y"}, " ✗ Can't delete mine.yml: p… "},
	} {
		m = newModel(cfg)
		m.Update(tea.WindowSizeMsg{Width: tc.width, Height: 20})
		send(m, tc.keys...)
		lines := strings.Split(m.content(), "\n")
		row := lines[len(lines)-2]
		require.Equal(t, tc.want, ansi.Strip(row))
		require.True(t, strings.HasPrefix(row, on+" "), "%q", row)
		require.Regexp(t, ` \x1b\[(0|49)m$`, row, "it's on the background to the end")
		require.NotRegexp(t, `\x1b\[(0|49)m.`, row, "%q", row)
		require.Equal(t, 1, strings.Count(m.content(), on), "only the notice is")
	}

	m.Update(tea.WindowSizeMsg{Width: 80, Height: 5})
	require.Contains(t, lastLine(m.content()), "Can't delete mine.yml")
	require.NotContains(t, m.content(), on)
}

// TestModel_reloadedNotice checks that a reload's notice says what it
// found: how many themes of your own, and how many are broken.
func TestModel_reloadedNotice(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Reload = func() ([]Item, PreviewFunc, error) { return cfg.Items, cfg.Preview, nil }
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	changeFiles(m)
	require.Equal(t, " ✓ Reloaded your themes: 1, 1 broken.", noticeLine(m.content()))

	cfg.Items[3].Unusable = ""
	changeFiles(m)
	require.Equal(t, " ✓ Reloaded your themes: 1.", noticeLine(m.content()))

	cfg.Items = cfg.Items[:3]
	m = newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	changeFiles(m)
	require.Equal(t, " ✓ Reloaded: no themes of your own yet.", noticeLine(m.content()))
}

// TestModel_noticeParts checks the "Created" notice's wording and styles:
// it offers enter to use the new theme, or e to edit it if there's an
// editor; the file is in the location style, and the keys in bold, as elsewhere
// in the browser's text.
func TestModel_noticeParts(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.Pr.EnableColor(true)
	builtins := cfg.Items[:3]
	cfg.Items = builtins
	cfg.NoUserThemes = Item{Name: "none yet"}
	cfg.NoUserThemesBody = func(int) string { return "" }
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		mine := Item{Name: "personal", User: true, EditPath: "/home/alice/.config/sq/themes/personal.yml"}
		return append(slices.Clone(builtins), mine), cfg.Preview, nil
	}
	cfg.Create = func() (string, string, error) { return "personal", "/home/alice/.config/sq/themes/personal.yml", nil }
	cfg.Editor = func(string) error { return nil }
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	send(m, "G", "c")

	pr := cfg.Pr
	bold := colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrBold}).Sprint
	want := pr.Success.Sprint("✓") + " Created " + pr.Location.Sprint("personal.yml") + ": press " +
		bold("enter") + " to use it, or " + bold("e") + " to edit it."
	require.Contains(t, m.content(), want)
	require.Equal(t, " ✓ Created personal.yml: press enter to use it, or e to edit it.", noticeLine(m.content()))
}

// TestModel_watch checks when a change to the theme files reloads the
// themes: once, after the files stop changing, and not while the d key's
// question is open or for a change that the browser has already loaded.
func TestModel_watch(t *testing.T) {
	cfg, _ := testConfig(t)
	state, reloads := "a", 0
	var reloadErr error
	cfg.State = func() string { return state }
	cfg.LoadedState = "a"
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		reloads++
		return cfg.Items, cfg.Preview, reloadErr
	}
	cfg.Items[3].DeletePath = "/x/mine.yml"
	cfg.Delete = func(Item) (string, error) { return "", nil }
	m := newModel(cfg)
	require.NotNil(t, m.Init())
	check := func(s string, want int, msg string) {
		t.Helper()
		state = s
		_, cmd := m.Update(stateMsg(s))
		require.NotNil(t, cmd, "the browser keeps checking")
		require.Equal(t, want, reloads, msg)
	}

	check("a", 0, "no change")
	check("b", 0, "it might still be changing")
	check("c", 0, "it's still changing")
	check("c", 1, "it has settled")
	check("c", 1, "it's loaded")
	require.Contains(t, m.notice, "Reloaded")

	// The browser's own reload loads the change too.
	state = "d"
	m.Update(editedMsg{name: "mine", file: "mine.yml"})
	require.Equal(t, 2, reloads)
	check("c", 2, "a check from before the reload")
	check("d", 2, "it's loaded")
	check("d", 2, "it's loaded")

	send(m, "G", "d")
	require.Equal(t, 3, reloads, "the themes are reloaded before asking")
	check("e", 3, "the question is open")
	check("e", 3, "the question is open")
	require.Contains(t, m.notice, "Delete ")
	send(m, "n")
	check("e", 4, "it's answered")

	reloadErr = errors.New("permission denied")
	check("f", 4, "it might still be changing")
	check("f", 5, "the reload fails")
	check("f", 5, "it isn't tried again until something changes")
	reloadErr = nil
	check("a", 5, "it might still be changing")
	check("a", 6, "the files changed back")
}

// TestRun_watch checks that a running browser notices changed theme files by
// itself.
func TestRun_watch(t *testing.T) {
	cfg, _ := testConfig(t)
	var state atomic.Value
	state.Store("a")
	cfg.State = func() string { return state.Load().(string) }
	cfg.LoadedState = "a"
	cfg.Reload = func() ([]Item, PreviewFunc, error) {
		return cfg.Items, func(int, int, theme.Background) string { return "the new preview" }, nil
	}
	tm := teatest.NewTestModel(t, newModel(cfg), teatest.WithInitialTermSize(100, 20))
	state.Store("b")
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool {
		return bytes.Contains(b, []byte("the new preview"))
	}, teatest.WithDuration(10*time.Second))
	tm.Send(keyMsg("q"))
	tm.WaitFinished(t, teatest.WithFinalTimeout(10*time.Second))
}

// TestModel_delete checks the d key: it's offered only for an item with a
// DeletePath, asks first, and deletes only if the answer is y.
func TestModel_delete(t *testing.T) {
	cfg, _ := testConfig(t)
	items := cfg.Items
	items[3].DeletePath = "/x/mine.yml"
	items[3].DeleteNote = "In use (switches to default). Breaks 2 themes."
	cfg.NoUserThemes = Item{Name: "none yet"}
	cfg.NoUserThemesBody = func(int) string { return "" }
	cfg.Reload = func() ([]Item, PreviewFunc, error) { return items, cfg.Preview, nil }
	var deleted []string
	var result string
	var deleteErr error
	cfg.Delete = func(it Item) (string, error) {
		deleted = append(deleted, it.Name)
		if deleteErr == nil {
			items = items[:3]
		}
		return result, deleteErr
	}
	m := newModel(cfg)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})

	// A built-in theme can't be deleted.
	require.NotContains(t, lastLine(m.content()), "delete")
	send(m, "d", "y")
	require.Empty(t, deleted)

	send(m, "G")
	require.Contains(t, lastLine(m.content()), "d delete theme   q quit")
	send(m, "d")
	require.Equal(t, " ! Delete mine.yml? In use (switches to default). Breaks 2 themes.", noticeLine(m.content()),
		"it fits at 80 columns")
	require.Equal(t, " y delete   any other key cancel", lastLine(m.content()))

	// Any other key cancels, and does nothing else.
	for _, k := range []string{"q", "esc", "enter", "n", "d", "k"} {
		m.deleting = nil
		send(m, "d")
		_, cmd := m.Update(keyMsg(k))
		require.Nil(t, cmd, k)
		require.Nil(t, m.deleting, k)
		require.Equal(t, 3, m.cursor, k)
		require.Empty(t, noticeLine(m.content()), k)
		require.Empty(t, deleted, k)
	}
	// But ctrl+c still quits.
	send(m, "d")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	require.NotNil(t, cmd)
	require.IsType(t, tea.QuitMsg{}, cmd())
	m.deleting = nil

	deleteErr = errors.New("permission denied")
	send(m, "d", "y")
	require.Equal(t, []string{"mine"}, deleted)
	require.Equal(t, " ✗ Can't delete mine.yml: permission denied", noticeLine(m.content()))

	deleteErr, result = nil, "now using default"
	send(m, "d", "y")
	require.Equal(t, " ✓ Deleted mine.yml: now using default.", noticeLine(m.content()))
	require.True(t, m.cfg.Items[m.cursor].placeholder, "mine was the only user theme")
	require.NotContains(t, lastLine(m.content()), "delete")
}
