package tablew_test

import (
	"bytes"
	"context"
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
			var buf bytes.Buffer
			w := tablew.NewRecordWriter(&buf, pr)
			ctx := t.Context()
			require.NoError(t, w.Open(ctx, meta))
			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))
			got := buf.Bytes()
			if tc.color {
				require.Contains(t, buf.String(), "\x1b[")
				got = colorz.Strip(got)
			}
			require.Equal(t, want, string(got))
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
		pr.String.Sprint("d") + pr.String.Sprint("") + "\n"

	var buf bytes.Buffer
	w := tablew.NewRecordWriter(&buf, pr)
	ctx := t.Context()
	require.NoError(t, w.Open(ctx, meta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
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
