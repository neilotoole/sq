package explore

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/record"
)

func widePreview(t *testing.T) *Model {
	t.Helper()
	m := newTestModel(t)
	m.focused = paneDetail
	m.focusedTbl = "film"
	p := &previewBuffer{done: true}
	for _, name := range []string{"id", "title", "description", "release_year", "language", "rating", "last_update"} {
		p.meta = append(p.meta, record.NewFieldMeta(&record.ColumnTypeData{Name: name}, ""))
	}
	for i := 1; i <= 24; i++ {
		p.rows = append(p.rows, record.Record{int64(i), "東京", "some details", int64(2020), "English", "PG", "today"})
	}
	m.preview = p
	return m
}

func TestPreview_RowHighlight(t *testing.T) {
	m := widePreview(t)
	pr := m.cfg.Pr
	pr.EnableColor(true)
	p := m.preview
	p.meta = p.meta[:2]
	p.rows = []record.Record{{int64(1), "東京"}, {int64(2), ""}}

	lines := m.previewView(80, 5)
	require.Equal(t, "  id   title", ansi.Strip(lines[0]))
	require.Equal(t, "▸ 1    東京 ", ansi.Strip(lines[1]))
	row := p.grid.rowStyle
	require.False(t, row.Spec().Bg.IsZero())
	id := row.Sprint(p.grid.rows[0][0] + " ")
	title := row.Sprint(p.grid.rows[0][1] + " ")
	require.Contains(t, lines[1], id+row.Sprint("   ")+title)
	for _, i := range []int{0, 2, 3} {
		require.NotContains(t, lines[i], string(row.Seqs().Prefix))
	}

	// Only the arrow moves. Both cells keep their type colors and row shading.
	press(m, "right")
	lines = m.previewView(80, 5)
	require.Equal(t, "  1  ▸ 東京 ", ansi.Strip(lines[1]))
	require.Contains(t, lines[1], id)
	require.Contains(t, lines[1], title)

	// The arrow still marks an empty cell.
	press(m, "j")
	lines = m.previewView(80, 5)
	require.Contains(t, lines[1], p.grid.rows[0][0])
	require.NotContains(t, lines[1], string(row.Seqs().Prefix))
	require.Equal(t, "  2  ▸      ", ansi.Strip(lines[2]))
	require.Contains(t, lines[2], row.Sprint(p.grid.rows[1][0]+" "))
	require.True(t, strings.HasSuffix(lines[2], row.Sprint("     ")))
}

func TestPreview_RowStyle(t *testing.T) {
	m := widePreview(t)
	pr := m.cfg.Pr
	require.Nil(t, previewRowStyle(pr))
	require.NotContains(t, strings.Join(m.previewView(80, 5), ""), "\x1b")

	pr.EnableColor(true)
	dark := previewRowStyle(pr).Spec()
	pr.SetTheme(theme.NewPalette(theme.Default(), theme.Light, colorz.DepthTrue))
	light := previewRowStyle(pr).Spec()
	require.Greater(t, light.Bg.R, dark.Bg.R)
	pr.SetTheme(theme.NewPalette(theme.Default(), theme.Dark, colorz.Depth256))
	require.Equal(t, colorz.ColorIndex, previewRowStyle(pr).Spec().Bg.Kind)
	pr.SetTheme(theme.NewPalette(theme.Default(), theme.Dark, colorz.Depth16))
	require.Equal(t, colorz.Spec{Attrs: colorz.AttrUnderline}, previewRowStyle(pr).Spec())
}

func TestPreview_FreezePanResize(t *testing.T) {
	m := widePreview(t)
	press(m, "2", "right")
	lines := m.previewView(40, 5)
	require.Len(t, lines, 5)
	require.Contains(t, lines[0], "id   title │   release_year")
	require.NotContains(t, lines[0], "description")
	require.Contains(t, lines[1], "東京")
	require.Contains(t, lines[1], "2020")
	require.Equal(t, "Rows 1-3/24   Cols 4-5/7   2 frozen", lines[4])
	// Wide characters and ANSI styles must not displace the divider.
	for _, line := range lines[:4] {
		before, _, ok := strings.Cut(line, "│")
		require.True(t, ok)
		require.Equal(t, 13, ansi.StringWidth(before))
	}
	press(m, "G", "right", "right", "right", "right")
	lines = m.previewView(40, 5)
	require.Contains(t, lines[0], "last_update")
	require.Contains(t, lines[3], "24 ")
	require.Contains(t, lines[4], "Rows 22-24/24")
	require.Contains(t, lines[4], "-7/7")
	require.NotContains(t, m.previewView(10, 5)[0], "│")
	require.Contains(t, m.previewView(40, 5)[0], "id   title │")
	lines = m.previewView(120, 30)
	require.Contains(t, lines[0], "description")
	require.Contains(t, lines[0], "last_update")
	require.Zero(t, m.preview.top)
	require.Contains(t, lines[24], "▸ today")
	press(m, "0", "right")
	lines = m.previewView(40, 5)
	require.NotContains(t, lines[0], "│")
	require.NotContains(t, lines[0], "id")
	require.Contains(t, lines[0], "title")
	require.NotContains(t, lines[4], "frozen")
}

func TestPreview_SizeBounds(t *testing.T) {
	for _, color := range []bool{false, true} {
		m := widePreview(t)
		m.cfg.Pr.EnableColor(color)
		press(m, "9", "G")
		for _, width := range []int{1, 3, 10, 20, 47, 81, 120} {
			for _, height := range []int{1, 2, 3, 4, 20} {
				lines := m.previewView(width, height)
				require.LessOrEqual(t, len(lines), height)
				for _, line := range lines {
					require.True(t, utf8.ValidString(line))
					require.LessOrEqual(t, ansi.StringWidth(line), width, "%q", line)
				}
			}
		}
	}
}

func TestPreview_Limit(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.rows = nil
	p.done = false
	require.Contains(t, m.content(), "Loading rows")
	m.Update(previewRowsAppendedMsg{done: true})
	require.Contains(t, m.content(), "No rows.")
	for i := 1; i <= 16; i++ {
		m.Update(previewRowsAppendedMsg{rows: []record.Record{{int64(i), "title", "", nil, "", "", ""}}})
	}
	require.Contains(t, m.content(), "16 rows loaded")
	m.Update(previewRowsAppendedMsg{done: true})
	require.Contains(t, m.content(), "all 16 rows")
	m.cfg.PreviewRows = 16
	m.focusedTbl = strings.Repeat("very_long_name", 8)
	require.Contains(t, m.content(), "16 rows (limit reached)")
	require.NotContains(t, m.content(), "all 16")
	m.Update(previewErrMsg{err: errors.New("scan failed")})
	require.Contains(t, m.content(), "scan failed")
	require.NotContains(t, m.content(), "limit reached")
}

func TestPreview_ErrorScrubbed(t *testing.T) {
	m := widePreview(t)
	// A short secret is matched only as a whole word, so it has to be masked
	// before color codes are added around it.
	scrubbing(m, "hunter2pass", "pw")
	m.cfg.Pr.EnableColor(true)
	m.Update(previewErrMsg{err: errors.New("pw rejected: hunter2pass")})
	lines := m.previewView(80, 10)
	require.Len(t, lines, 1)
	require.Equal(t, "xxxxx rejected: xxxxx", ansi.Strip(lines[0]))

	// Masked before truncation, so no part of the password is left.
	require.NotContains(t, ansi.Strip(m.previewView(22, 10)[0]), "hunt")
}

func TestPreview_NarrowStatusAndCopy(t *testing.T) {
	m := widePreview(t)
	m.cfg.PreviewRows = 24
	press(m, "2", "right")
	for _, width := range []int{60, 80} {
		resize(m, width, 18)
		screen := m.content()
		require.Contains(t, screen, "limit reached")
		require.Regexp(t, "R(ows )?1-10/24", screen)
		require.Regexp(t, "C(ols )?4(-[5-7])?/7", screen)
		press(m, "c")
		for _, key := range []string{"v cell", "r row", "c col"} {
			require.Contains(t, m.content(), key)
		}
		press(m, "v")
		for _, key := range []string{"enter", "c CSV", "t TSV"} {
			require.Contains(t, m.content(), key)
		}
		press(m, "esc")
	}
}

func TestPreview_CompactStatusAndCopy(t *testing.T) {
	m := widePreview(t)
	press(m, "2", "right")
	lines := m.previewView(26, 12)
	require.Contains(t, lines[11], "R1-10/24")
	require.Contains(t, lines[11], "C4/7")
	press(m, "c")
	require.Equal(t, "v cell  r row  c col", m.preview.notice(23))
	press(m, "v")
	require.Equal(t, "enter text c CSV t TSV", m.preview.notice(23))
}
