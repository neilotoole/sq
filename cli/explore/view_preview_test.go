package explore

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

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

func TestPreview_FreezePanResize(t *testing.T) {
	m := widePreview(t)
	press(m, "2", "right")
	lines := m.previewView(40, 5)
	require.Len(t, lines, 5)
	require.Contains(t, lines[0], "id  title │ release_year")
	require.NotContains(t, lines[0], "description")
	require.Contains(t, lines[1], "東京")
	require.Contains(t, lines[1], "2020")
	require.Equal(t, "Rows 1-3/24   Cols 4-5/7   2 frozen", lines[4])
	// Wide characters and ANSI styles must not displace the divider.
	for _, line := range lines[:4] {
		before, _, ok := strings.Cut(line, "│")
		require.True(t, ok)
		require.Equal(t, 11, ansi.StringWidth(before))
	}
	press(m, "G", "right", "right", "right", "right")
	lines = m.previewView(40, 5)
	require.Contains(t, lines[0], "last_update")
	require.Contains(t, lines[3], "24 ")
	require.Contains(t, lines[4], "Rows 22-24/24")
	require.Contains(t, lines[4], "-7/7")
	require.NotContains(t, m.previewView(10, 5)[0], "│")
	require.Contains(t, m.previewView(40, 5)[0], "id  title │")
	lines = m.previewView(120, 30)
	require.Contains(t, lines[0], "description")
	require.Contains(t, lines[0], "last_update")
	require.Zero(t, m.preview.top)
	require.Contains(t, lines[24], "▸today")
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
