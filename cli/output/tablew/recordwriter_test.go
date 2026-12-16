package tablew_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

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
// U+FE0E, is one column. Column b's width is set by its widest cell, three
// emoji presentation sequences. go-runewidth v0.0.32 changed ❤️ from one
// column to two. See #1956.
func TestRecordWriter_WideChars(t *testing.T) {
	const (
		heartEmoji = "❤️"
		heartText  = "❤︎"
	)
	want := "a     b       n\n" +
		heartEmoji + "    x       1\n" +
		"❤     " + heartEmoji + heartEmoji + heartEmoji + "  2\n" +
		heartText + "     日本    3\n" +
		"日本  y       4\n" +
		"👩‍💻    z       5\n" +
		"abcd  w       6\n"

	ctx := context.Background()
	recMeta := testh.NewRecordMeta(
		[]string{"a", "b", "n"},
		[]kind.Kind{kind.Text, kind.Text, kind.Int},
	)
	recs := []record.Record{
		{heartEmoji, "x", int64(1)},
		{"❤", heartEmoji + heartEmoji + heartEmoji, int64(2)},
		{heartText, "日本", int64(3)},
		{"日本", "y", int64(4)},
		{"👩‍💻", "z", int64(5)},
		{"abcd", "w", int64(6)},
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
