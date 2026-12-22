package explore

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
)

func TestPreview_CursorAndInspector(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.meta[1] = record.NewFieldMeta(&record.ColumnTypeData{Name: "title", Kind: kind.Text}, "")
	p.rows[1][1] = "first\n\t\x1b[31m" + strings.Repeat("長", 80) + "tail"
	press(m, "1", "j")
	lines := m.previewView(30, 5)
	require.Contains(t, lines[2], "▸first")
	require.NotContains(t, lines[2], "tail")
	press(m, "t")
	require.Contains(t, m.previewView(40, 5)[0], "title s")
	press(m, "t")
	require.Contains(t, m.previewView(40, 5)[0], "title text")
	press(m, "t", "enter")
	lines = m.previewView(30, 5)
	require.Contains(t, lines[0], "title (text) · row 2")
	require.Contains(t, lines[1], "first\\n\\t\\x1b[31m")
	require.NotContains(t, strings.Join(lines, ""), "\x1b")
	require.Contains(t, lines[4], "Lines 1-3/")
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	require.Contains(t, m.previewView(30, 5)[4], "Lines 4-6/")
	press(m, "G")
	require.Contains(t, strings.Join(m.previewView(30, 5), ""), "tail")
	for _, width := range []int{1, 5, 12, 90} {
		for _, line := range m.previewView(width, 5) {
			require.LessOrEqual(t, ansi.StringWidth(line), width)
		}
	}
	press(m, "esc")
	require.Contains(t, m.previewView(30, 5)[2], "▸first")
	press(m, "left")
	require.Contains(t, m.previewView(30, 5)[2], "▸2")
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	require.Equal(t, 4, p.row)
	require.Contains(t, m.previewView(30, 5)[4], "R3-5/24")
	press(m, "g", "?")
	require.Contains(t, m.content(), "Fetched rows only")
	press(m, "?")
	require.Zero(t, p.row)
}

func TestPreview_Find(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.rows[4][3] = strings.Repeat("x", 50) + "QuÉbec"
	p.rows[23][1] = "québec"
	press(m, "/", "q", "u", "é", "b", "e", "z")
	require.Contains(t, m.content(), "no matches")
	press(m, "backspace", "c", "enter")
	require.Empty(t, m.finalHandle)
	require.Contains(t, m.content(), "Preview only   /québec  1/2")
	require.Equal(t, 4, p.row)
	require.Equal(t, 3, p.col)
	press(m, "enter")
	require.Contains(t, m.content(), "QuÉbec")
	press(m, "esc", "n")
	require.Equal(t, 23, p.row)
	require.Equal(t, 1, p.col)
	require.Contains(t, m.content(), "▸québec")
	press(m, "n")
	require.Equal(t, 4, p.row)
	press(m, "N")
	require.Equal(t, 23, p.row)
	press(m, "0", "d")
	require.Contains(t, m.content(), "↓ id")
	press(m, "n")
	require.Equal(t, 0, p.row)
	require.Equal(t, 1, p.col)
	press(m, "esc")
	require.Empty(t, p.query)
	require.NotEmpty(t, p.order)
	press(m, "/", "q", "esc")
	require.Empty(t, p.query)
	require.Empty(t, p.matches)
	press(m, "esc")
	require.Nil(t, m.preview)
	require.Equal(t, paneSchema, m.focused)
}

func TestPreview_Sort(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.rows = p.rows[:7]
	for i, v := range []any{int64(10), int64(2), nil, decimal.RequireFromString("2.25"), 2.5, int64(2), int64(-3)} {
		p.rows[i][1] = v
	}
	press(m, "right", "a")
	require.Equal(t, []int{2, 6, 1, 5, 3, 4, 0}, p.order)
	require.Contains(t, m.content(), "Preview only   ↑ title")
	require.Contains(t, m.content(), "▸NULL")
	press(m, "d")
	require.Equal(t, []int{0, 4, 3, 1, 5, 6, 2}, p.order)
	require.Contains(t, m.content(), "▸10")
	press(m, "G", "u")
	require.Nil(t, p.order)
	require.Zero(t, p.row)
	require.Equal(t, int64(10), p.rows[0][1])
	require.NotContains(t, m.content(), "undo")
	p.done = false
	for _, k := range []string{"a", "/", "c"} {
		press(m, k)
		require.Contains(t, m.content(), "finish loading")
		require.Equal(t, previewTable, p.mode)
	}
	require.Nil(t, p.order)
	m.Update(previewRowsAppendedMsg{rows: []record.Record{p.rows[0]}, done: true})
	press(m, "a")
	require.Len(t, p.order, 8)
}

func TestPreview_SortValues(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		a, b any
		k    kind.Kind
	}{
		{nil, false, kind.Unknown},
		{false, true, kind.Bool},
		{math.NaN(), math.Inf(-1), kind.Float},
		{math.Inf(-1), int64(1), kind.Float},
		{int64(1), math.Inf(1), kind.Float},
		{int64(1 << 53), int64(1<<53 + 1), kind.Int},
		{"2", "10", kind.Decimal},
		{"10", "2", kind.Text},
		{now, now.Add(time.Second), kind.Datetime},
		{[]byte(nil), []byte{}, kind.Bytes},
		{[]byte{0}, []byte{255}, kind.Bytes},
	} {
		a, b := previewKey(tc.k, tc.a), previewKey(tc.k, tc.b)
		require.Negative(t, a.compare(b))
		require.Positive(t, b.compare(a))
		require.Zero(t, a.compare(a))
	}
}

func TestPreview_Copy(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	long := strings.Repeat("a", 50) + ",\t\"\nx"
	p.rows = []record.Record{
		{int64(2), long, nil, "", "NULL", []byte{0, 1, 2}, []byte(nil)},
		{int64(10), "ten", "", nil, nil, nil, nil},
	}
	var copied string
	m.copyFn = func(s string) error { copied = s; return nil }
	press(m, "c")
	require.Contains(t, m.content(), "v cell")
	press(m, "r")
	require.Contains(t, m.content(), "c CSV")
	press(m, "c")
	escaped := "\"" + strings.Repeat("a", 50) + ",\t\"\"\nx\""
	require.Equal(t, "2,"+escaped+",NULL,\"\",\"NULL\",AAEC,NULL", copied)
	require.Contains(t, m.content(), "Copied row as CSV")
	press(m, "c", "r", "t")
	require.Equal(t, "2\t"+escaped+"\tNULL\t\"\"\t\"NULL\"\tAAEC\tNULL", copied)
	press(m, "right", "enter", "c", "v", "enter")
	require.Equal(t, long, copied)
	require.True(t, p.inspecting)
	press(m, "esc", "c", "v", "t")
	require.Equal(t, escaped, copied)
	press(m, "right", "c", "v", "c")
	require.Equal(t, "NULL", copied)
	press(m, "right", "c", "v", "c")
	require.Equal(t, "\"\"", copied)
	press(m, "0", "d", "right", "c", "c", "t")
	require.Equal(t, "ten\n"+escaped, copied)
	press(m, "right", "c", "c", "c")
	require.Equal(t, "\"\"\nNULL", copied)
	press(m, "c", "r", "esc")
	require.Equal(t, "\"\"\nNULL", copied)
	press(m, "y")
	require.Equal(t, "@test.film", copied)
	m.copyFn = func(string) error { return errors.New("no clipboard") }
	press(m, "c", "c", "t")
	require.Contains(t, m.content(), "copy to clipboard failed")
	require.Contains(t, m.content(), "no clipboard")
	require.NotNil(t, press(m, "q"))
	require.Equal(t, "@test.film", m.finalHandle)
}

func TestPreview_FreezeLongTitle(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.rows[0][1] = strings.Repeat("界", 30)
	press(m, "2", "right")
	lines := m.previewView(36, 5)
	require.Contains(t, lines[4], "2 frozen")
	require.Contains(t, lines[1], "…")
	require.Contains(t, lines[1], "│▸2020")
	require.Contains(t, m.previewView(80, 5)[1], strings.Repeat("界", 18))
	require.NotContains(t, m.previewView(10, 5)[0], "│")
	require.Contains(t, m.previewView(36, 5)[4], "2 frozen")
}
