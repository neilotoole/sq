package tablew_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

func renderRecords(t *testing.T, pr *output.Printing, meta record.Meta, recs []record.Record) string {
	t.Helper()
	var buf bytes.Buffer
	w := tablew.NewRecordWriter(&buf, pr)
	ctx := t.Context()
	require.NoError(t, w.Open(ctx, meta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	return buf.String()
}

func TestRecordWriter_TrailingSpaces(t *testing.T) {
	meta := testh.NewRecordMeta(
		[]string{"a", "b", "c"},
		[]kind.Kind{kind.Text, kind.Text, kind.Text},
	)
	recs := []record.Record{
		{"wide", "text", "end"},
		{"x", "y", ""},
		{"z", "", "  "},
		{"", "", ""},
		{"a", "", "b"},
		{"p\nq", "r", "s"},
		{"t", "u\nv", "w"},
	}
	const want = "a     b     c\n" +
		"wide  text  end\n" +
		"x     y\n" +
		"z\n" +
		"\n" +
		"a           b\n" +
		"p     r     s\n" +
		"q\n" +
		"t     u     w\n" +
		"      v\n"

	for _, tc := range []struct {
		name  string
		color bool
	}{
		{"plain", false},
		{"color", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := output.NewPrinting()
			pr.EnableColor(tc.color)
			got := renderRecords(t, pr, meta, recs)
			if tc.color {
				require.Contains(t, got, "\x1b[")
				got = string(colorz.Strip([]byte(got)))
			}
			require.Equal(t, want, got)
		})
	}
}

// Check the raw output because stripping ANSI codes would hide a lost reset
// or a color change that affects the next line.
func TestRecordWriter_TrailingANSI(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	pr.ShowHeader = false
	meta := testh.NewRecordMeta([]string{"a", "b"}, []kind.Kind{kind.Text, kind.Text})
	const (
		red   = "\x1b[31m"
		reset = "\x1b[0m"
	)
	recs := []record.Record{
		{"a", red + "warning\n" + reset},
		{"bb", "start\n" + reset + "  " + red + "\nend"},
		{"c", "value\n"},
		{"d", "  "},
	}
	want := pr.String.Sprint("a") + "   " + pr.String.Sprint(red+"warning\n"+reset) + "\n" +
		pr.String.Sprint("bb") + "  " + pr.String.Sprint("start\n"+reset+red+"\n    end") + "\n" +
		pr.String.Sprint("c") + "   " + pr.String.Sprint("value\n") + "\n" +
		// The all-space cell keeps its (now empty) styled span; the
		// trailing spaces are trimmed.
		pr.String.Sprint("d") + strings.ReplaceAll(pr.String.Sprint("  "), " ", "") + "\n"

	require.Equal(t, want, renderRecords(t, pr, meta, recs))
}

func TestRecordWriter_StyledSpaces(t *testing.T) {
	const (
		swatch  = "\x1b[41m    \x1b[0m"
		inverse = "\x1b[7m  \x1b[27m"
		rgb     = "\x1b[48;2;0;7;49m   \x1b[49m"
		colon   = "\x1b[48:2::255:0:0m   \x1b[0m"
	)
	meta := testh.NewRecordMeta([]string{"a", "b"}, []kind.Kind{kind.Text, kind.Text})
	recs := []record.Record{
		{"label  ", ""},
		{"swatch", swatch},
		{"inverse", inverse + "  "},
		{"rgb", rgb},
		{"text", "\x1b[31mred  \x1b[0m"},
		{"block", "\x1b[41mA\n    \x1b[49m  "},
		{"index", "\x1b[38;5;41mtext  \x1b[0m"},
		{"colon", colon},
		{"crlf", "\x1b[41mA\r\nB\x1b[49m"},
	}
	for _, tc := range []struct {
		name  string
		color bool
	}{
		{"plain", false},
		{"color", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := output.NewPrinting()
			pr.EnableColor(tc.color)
			pr.ShowHeader = false
			s := pr.String.Sprint
			want := s("label") + s("") + "\n" +
				s("swatch") + "   " + s(swatch) + "\n" +
				s("inverse") + "  " + s(inverse) + "\n" +
				s("rgb") + "      " + s(rgb) + "\n" +
				s("text") + "     " + s("\x1b[31mred\x1b[0m") + "\n" +
				s("block") + "    " + s("\x1b[41mA\n"+"         "+"    \x1b[49m") + "\n" +
				s("index") + "    " + s("\x1b[38;5;41mtext\x1b[0m") + "\n" +
				s("colon") + "    " + s(colon) + "\n" +
				s("crlf") + "     " + s("\x1b[41mA\n         B\x1b[49m") + "\n"

			require.Equal(t, want, renderRecords(t, pr, meta, recs))
		})
	}
}

func TestRecordWriter_ANSILineEnd(t *testing.T) {
	for _, tc := range []struct {
		name, value string
	}{
		{"carriage_return_before_erase", "X\r\x1b[K"},
		{"spaces_before_erase", "X  \x1b[0K"},
		{"zero_padded_rgb_mode", "\x1b[48;02;255;0;0m  \x1b[0m"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := output.NewPrinting()
			pr.EnableColor(false)
			pr.ShowHeader = false
			meta := testh.NewRecordMeta([]string{"a"}, []kind.Kind{kind.Text})
			got := renderRecords(t, pr, meta, []record.Record{{tc.value}})
			require.Equal(t, tc.value+"\n", got)
		})
	}
}

func TestRecordWriter_BackgroundFromHeader(t *testing.T) {
	const header = "\x1b[41ma"
	meta := testh.NewRecordMeta([]string{header}, []kind.Kind{kind.Text})
	recs := []record.Record{{"B  \x1b[49m"}}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	require.Equal(t, header+"\nB  \x1b[49m\n", renderRecords(t, pr, meta, recs))

	// With color enabled the header formatter resets the background.
	pr.EnableColor(true)
	want := pr.Header.Sprint(header) + "\n" + pr.String.Sprint("B\x1b[49m") + "\n"
	require.Equal(t, want, renderRecords(t, pr, meta, recs))
}

func TestRecordWriter_BackgroundAcrossColumns(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	pr.ShowHeader = false
	meta := testh.NewRecordMeta([]string{"a", "b"}, []kind.Kind{kind.Text, kind.Text})
	recs := []record.Record{{"\x1b[41mA\nB  \x1b[49m", "C  \x1b[0m"}}
	// The background from A still applies to C, whose reset takes effect before B.
	const want = "\x1b[41mA     C  \x1b[0m\nB\x1b[49m\n"
	require.Equal(t, want, renderRecords(t, pr, meta, recs))
}

// TestRecordWriter_ZeroTime verifies that a zero time.Time renders as its
// value, not as NULL. A driver that returns TIME as a time.Time on 0001-01-01,
// such as DuckDB, returns midnight as the zero time.Time. A NULL value arrives
// as nil and must still render as NULL. See #1825.
func TestRecordWriter_ZeroTime(t *testing.T) {
	const want = `t         d           ts                    n
00:00:00  0001-01-01  0001-01-01T00:00:00Z  NULL
`

	ctx := context.Background()
	recMeta := testh.NewRecordMeta(
		[]string{"t", "d", "ts", "n"},
		[]kind.Kind{kind.Time, kind.Date, kind.Datetime, kind.Time},
	)
	recs := []record.Record{{time.Time{}, time.Time{}, time.Time{}, nil}}

	pr := output.NewPrinting()
	pr.EnableColor(false)
	buf := &bytes.Buffer{}
	w := tablew.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}

// TestRecordWriter_WideChars verifies that columns line up when cells hold
// characters wider than one column: an emoji presentation sequence (❤️, the
// heart with U+FE0F), CJK characters, and a joined emoji (👩‍💻), each two
// columns per character. The heart alone, or with the text variation selector
// U+FE0E, is one column. The widest cell of columns a and b has a width that
// differs from its rune count, so that a column sized by runes fails too: 日本
// in column a, two runes and four columns, and 日❤️ in column b, three runes
// and four columns. Were ❤️ one column, as before go-runewidth v0.0.32, 日❤️
// would be three columns, as wide as abc. See #1956.
func TestRecordWriter_WideChars(t *testing.T) {
	const (
		heartEmoji = "❤️"
		heartText  = "❤︎"
	)
	want := "a     b     n\n" +
		heartEmoji + "    x     1\n" +
		"❤     日" + heartEmoji + "  2\n" +
		heartText + "     abc   3\n" +
		"日本  y     4\n" +
		"👩‍💻    z     5\n" +
		"a     w     6\n"

	ctx := context.Background()
	recMeta := testh.NewRecordMeta(
		[]string{"a", "b", "n"},
		[]kind.Kind{kind.Text, kind.Text, kind.Int},
	)
	recs := []record.Record{
		{heartEmoji, "x", int64(1)},
		{"❤", "日" + heartEmoji, int64(2)},
		{heartText, "abc", int64(3)},
		{"日本", "y", int64(4)},
		{"👩‍💻", "z", int64(5)},
		{"a", "w", int64(6)},
	}

	pr := output.NewPrinting()
	pr.EnableColor(false)
	buf := &bytes.Buffer{}
	w := tablew.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}
