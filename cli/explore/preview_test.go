package explore

import (
	"context"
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
	require.Contains(t, lines[2], "▸ first")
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
	require.Contains(t, m.previewView(30, 5)[2], "▸ first")
	press(m, "left")
	require.Contains(t, m.previewView(30, 5)[2], "▸ 2")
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
	require.Contains(t, m.content(), "▸ québec")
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
	require.Contains(t, m.content(), "▸ NULL")
	press(m, "d")
	require.Equal(t, []int{0, 4, 3, 1, 5, 6, 2}, p.order)
	require.Contains(t, m.content(), "▸ 10")
	press(m, "G", "u")
	require.Nil(t, p.order)
	require.Zero(t, p.row)
	require.Equal(t, int64(10), p.rows[0][1])
	require.NotContains(t, m.content(), "undo")
	p.done = false
	press(m, "a")
	require.Contains(t, m.content(), "finish loading")
	require.Equal(t, previewTable, p.mode)
	require.Nil(t, p.order)
	m.Update(previewRowsAppendedMsg{rows: []record.Record{p.rows[0]}, done: true})
	require.NotContains(t, m.content(), "finish loading")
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
		{int64(1000000000000000101), float64(1000000000000000128), kind.Unknown},
		{decimal.RequireFromString("0.1"), float64(0.1), kind.Unknown},
		{"-12:00:00", "-01:00:00", kind.Time},
		{"-00:00:00.000001", "00:00:00", kind.Time},
		{"99:59:59.999999", "100:00:00", kind.Time},
		{"12:30", "13:00:00", kind.Time},
		{"12:30:23", "12:31", kind.Time},
		{"100:00:00", "99:59:59", kind.Text},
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

func TestPreview_MixedNumbers(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.meta = p.meta[:1]
	p.rows = []record.Record{{float64(1000000000000000128)}, {int64(1000000000000000101)}}
	press(m, "a")
	lines := m.previewView(40, 5)
	require.Contains(t, lines[1], "1000000000000000101")
	require.Contains(t, lines[2], "1000000000000000128")
	press(m, "/", "0128", "enter", "enter")
	require.Contains(t, m.content(), "1000000000000000128")
	var copied string
	m.copyFn = func(s string) error { copied = s; return nil }
	press(m, "c", "c", "c")
	require.Equal(t, "1000000000000000101\n1000000000000000128", copied)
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

func TestPreview_CopyWhileLoading(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
	m.previewFn = func(context.Context, func(any), string, string, int) {}
	require.NotNil(t, press(m, "enter", "r"))
	t.Cleanup(m.closePreview)
	p := m.preview
	m.Update(previewMetaLoadedMsg{recMeta: record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "id"}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "title"}, ""),
	}})
	m.Update(previewRowsAppendedMsg{rows: []record.Record{{int64(1), "one"}, {int64(2), "two"}}})
	var copied string
	m.copyFn = func(s string) error { copied = s; return nil }

	press(m, "j", "/", "three", "enter", "c")
	require.Nil(t, press(m, "r"), "the row shortcut must not start another query")
	require.Same(t, p, m.preview)
	// The first search match must not change the selection mid-copy.
	m.Update(previewRowsAppendedMsg{rows: []record.Record{{int64(3), "three"}}})
	press(m, "t")
	require.Equal(t, "2\ttwo", copied)
	press(m, "c", "v", "enter")
	require.Equal(t, "2", copied)
	press(m, "n", "c", "c", "t")
	require.Equal(t, "2", copied, "a partial column must not reach the clipboard")
	require.Contains(t, m.content(), "finish loading")
	m.Update(previewRowsAppendedMsg{rows: []record.Record{{int64(4), "four"}}, done: true})
	require.Contains(t, m.content(), "t TSV")
	press(m, "t")
	require.Equal(t, "one\ntwo\nthree\nfour", copied)
}

func TestPreview_CopyBeforeFirstRow(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.rows, p.meta, p.done = nil, nil, false
	m.copyFn = func(string) error { t.Fatal("copied from an empty preview"); return nil }
	press(m, "c", "r", "t")
	require.Equal(t, previewCopy, p.mode)
	require.Contains(t, m.content(), "cancel")
	m.Update(previewRowsAppendedMsg{done: true})
	require.Equal(t, previewTable, p.mode)
	require.Contains(t, m.content(), "No rows")
}

func TestPreview_FreezeLongTitle(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.rows[0][1] = strings.Repeat("界", 30)
	press(m, "2", "right")
	lines := m.previewView(36, 5)
	require.Contains(t, lines[4], "2 frozen")
	require.Contains(t, lines[1], "…")
	require.Contains(t, lines[1], "│ ▸ 2020")
	require.Contains(t, m.previewView(80, 5)[1], strings.Repeat("界", 18))
	require.NotContains(t, m.previewView(10, 5)[0], "│")
	require.Contains(t, m.previewView(36, 5)[4], "2 frozen")
}

func TestPreview_FindWhileLoading(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	meta := p.meta
	p.meta, p.rows, p.done = nil, nil, false
	require.Nil(t, press(m, "/", "q"))
	require.Equal(t, previewFind, p.mode)
	require.Empty(t, m.finalHandle)
	require.Contains(t, m.content(), "/q")
	m.Update(previewMetaLoadedMsg{recMeta: meta})
	row := record.Record{int64(1), "Tokyo", nil, nil, nil, nil, nil}
	m.Update(previewRowsAppendedMsg{rows: []record.Record{row}})
	press(m, "u", "enter")
	require.Empty(t, p.matches)
	next := record.Record{int64(2), "Québec", nil, nil, nil, nil, nil}
	m.Update(previewRowsAppendedMsg{rows: []record.Record{next}})
	require.Equal(t, 1, p.row)
	require.Equal(t, 1, p.col)
	press(m, "/", "q", "enter", "left")
	m.Update(previewRowsAppendedMsg{rows: []record.Record{next}, done: true})
	require.Len(t, p.matches, 2)
	require.Zero(t, p.col, "a new batch shouldn't move a user's selection")
	press(m, "n")
	require.Equal(t, 1, p.col)
	require.Equal(t, 1, p.row)
	require.Contains(t, m.content(), "1/2")
}

func TestPreview_PasteFind(t *testing.T) {
	m := widePreview(t)
	m.preview.rows[2][2] = "東京q?R\ncity"
	press(m, "/", "東")
	_, cmd := m.Update(tea.PasteMsg{Content: "京q?R\ncity"})
	require.Nil(t, cmd)
	require.Equal(t, "東京q?R\ncity", m.preview.query)
	require.Equal(t, 2, m.preview.row)
	require.Equal(t, 2, m.preview.col)
	require.Len(t, m.preview.matches, 1)
	require.False(t, m.help)
	press(m, "enter")
	m.Update(tea.PasteMsg{Content: "q"})
	require.Equal(t, "東京q?R\ncity", m.preview.query)
}

func TestPreview_InspectWhileLoading(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	p.done = false
	press(m, "/", "q", "enter", "enter")
	require.True(t, p.inspecting)
	before := m.previewView(60, 8)
	row := record.Record{int64(25), "Québec", nil, nil, nil, nil, nil}
	m.Update(previewRowsAppendedMsg{rows: []record.Record{row}, done: true})
	require.Equal(t, before, m.previewView(60, 8))
	press(m, "esc")
	require.Zero(t, p.row)
	press(m, "n")
	require.Equal(t, 24, p.row)
	require.Equal(t, 1, p.col)
}

func TestPreview_ErrorCancelsCopy(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	m.cfg.PreviewRows = len(p.rows)
	p.done = false
	press(m, "c", "r")
	require.Equal(t, previewCopy, p.mode)
	m.Update(previewErrMsg{err: errors.New("query failed")})
	require.Equal(t, previewTable, p.mode)
	require.Contains(t, m.content(), "query failed")
}

func TestPreview_FindDisplayedDate(t *testing.T) {
	m := widePreview(t)
	p := m.preview
	m.cfg.Pr.EnableColor(true)
	m.cfg.Pr.FormatDate = func(v time.Time) string { return v.Format("02/01/2006") }
	p.meta[1] = record.NewFieldMeta(&record.ColumnTypeData{Name: "day", Kind: kind.Date}, "")
	p.rows[3][1] = time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	require.Contains(t, m.content(), "31/12/2026")
	for _, s := range []string{"31/12/2026", "2026-12-31", "2026"} {
		press(m, "/", s, "enter")
		require.Len(t, p.matches, 1, s)
		require.Equal(t, 3, p.row)
		require.Equal(t, 1, p.col)
		press(m, "0", "d", "n")
		require.Equal(t, len(p.rows)-1-3, p.row)
		press(m, "u")
	}
}

func TestPreview_TimestampOffsets(t *testing.T) {
	for _, tc := range []struct {
		offset int
		want   string
	}{
		{9*60 + 21, "1900-01-01T11:50:39.123456789Z"},
		{-30, "1900-01-01T12:00:30.123456789Z"},
		{19800, "1900-01-01T12:00:00.123456789+05:30"},
	} {
		m := widePreview(t)
		p := m.preview
		p.meta[0] = record.NewFieldMeta(&record.ColumnTypeData{Name: "ts", Kind: kind.Datetime}, "")
		ts := time.Date(1900, 1, 1, 12, 0, 0, 123456789, time.FixedZone("", tc.offset))
		p.rows[0][0] = ts
		press(m, "enter")
		require.Contains(t, m.content(), tc.want)
		var copied string
		m.copyFn = func(s string) error { copied = s; return nil }
		for _, k := range []string{"enter", "c", "t"} {
			copied = ""
			press(m, "c", "v", k)
			require.Equal(t, tc.want, copied)
			got, err := time.Parse(time.RFC3339Nano, copied)
			require.NoError(t, err)
			require.True(t, ts.Equal(got))
		}
	}
}

func TestPreview_TimeValues(t *testing.T) {
	for _, tc := range []struct {
		dbType       string
		hour, offset int
		want         string
	}{
		{"TIME", 0, 0, "00:30:00.123"},
		{"TIMETZ", 11, 6 * 3600, "11:30:00.123+06:00"},
		{"TIME WITH TIME ZONE", 11, -4 * 3600, "11:30:00.123-04:00"},
		{"TIMETZ", 11, 0, "11:30:00.123+00:00"},
		{"TIMETZ", 11, -30, "11:30:00.123-00:00:30"},
		{"TIME", 24, 0, "24:00:00"},
		{"TIMETZ", 24, 19800, "24:00:00+05:30"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			m := widePreview(t)
			p := m.preview
			p.meta[0] = record.NewFieldMeta(&record.ColumnTypeData{Name: "t", Kind: kind.Time, DatabaseTypeName: tc.dbType}, "")
			minute, ns := 30, 123000000
			if tc.hour == 24 {
				minute, ns = 0, 0
			}
			p.rows[0][0] = time.Date(1, 1, 1, tc.hour, minute, 0, ns, time.FixedZone("", tc.offset))
			press(m, "enter")
			require.Contains(t, m.content(), tc.want)
			var got string
			m.copyFn = func(s string) error { got = s; return nil }
			for _, k := range []string{"enter", "c", "t"} {
				got = ""
				press(m, "c", "v", k)
				require.Equal(t, tc.want, got)
			}
		})
	}
}
