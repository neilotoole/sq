package tablew_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

func renderVertical(t *testing.T, pr *output.Printing, meta record.Meta, recs []record.Record) string {
	t.Helper()
	var buf bytes.Buffer
	w := tablew.NewVerticalRecordWriter(&buf, pr)
	ctx := t.Context()
	require.NoError(t, w.Open(ctx, meta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	return buf.String()
}

func TestVerticalRecordWriter(t *testing.T) {
	text2 := []kind.Kind{kind.Text, kind.Text}

	testCases := []struct {
		name  string
		cols  []string
		kinds []kind.Kind
		recs  []record.Record
		want  string
	}{
		{
			name:  "records",
			cols:  []string{"actor_id", "name"},
			kinds: []kind.Kind{kind.Int, kind.Text},
			recs:  []record.Record{{int64(1), "PENELOPE"}, {int64(2), "NICK"}},
			want: "actor_id  1\n" +
				"name      PENELOPE\n" +
				"\n" +
				"actor_id  2\n" +
				"name      NICK\n",
		},
		{
			name:  "single_column",
			cols:  []string{"a"},
			kinds: []kind.Kind{kind.Text},
			recs:  []record.Record{{"x"}, {"y"}},
			want:  "a  x\n\na  y\n",
		},
		{
			name:  "no_rows",
			cols:  []string{"a", "b"},
			kinds: text2,
			want:  "",
		},
		{
			name:  "null_and_empty",
			cols:  []string{"a", "bb"},
			kinds: text2,
			recs:  []record.Record{{nil, ""}, {"", nil}},
			want:  "a   NULL\nbb\n\na\nbb  NULL\n",
		},
		{
			name:  "kinds",
			cols:  []string{"b", "ts", "d", "t", "ok"},
			kinds: []kind.Kind{kind.Bytes, kind.Datetime, kind.Date, kind.Time, kind.Bool},
			recs: []record.Record{{
				[]byte{1, 2},
				time.Date(2006, 2, 15, 4, 57, 20, 0, time.UTC),
				time.Date(2006, 2, 15, 0, 0, 0, 0, time.UTC),
				time.Date(1, 1, 1, 4, 57, 20, 0, time.UTC),
				true,
			}},
			want: "b   [2 bytes]\n" +
				"ts  2006-02-15T04:57:20Z\n" +
				"d   2006-02-15\n" +
				"t   04:57:20\n" +
				"ok  true\n",
		},
		{
			name:  "multiline",
			cols:  []string{"id", "note"},
			kinds: text2,
			recs: []record.Record{
				{"1", "one\ntwo"},
				{"2", "one\r\ntwo\r\n"},
				// The blank line has no trailing spaces.
				{"3", "one\n\ntwo\n\n"},
				{"4", "\n"},
			},
			want: "id    1\nnote  one\n      two\n\n" +
				"id    2\nnote  one\n      two\n\n" +
				"id    3\nnote  one\n\n      two\n\n" +
				"id    4\nnote\n",
		},
		{
			name:  "leading_spaces",
			cols:  []string{"a", "b"},
			kinds: text2,
			recs:  []record.Record{{"  x", "{\n  y\n}"}},
			want:  "a    x\nb  {\n     y\n   }\n",
		},
		{
			// Each of these characters is two columns wide.
			name:  "wide_chars",
			cols:  []string{"名前", "abcde"},
			kinds: text2,
			recs:  []record.Record{{"太郎", "x"}},
			want:  "名前   太郎\nabcde  x\n",
		},
		{
			// SQLite names an unaliased expression by its text.
			name:  "line_break_in_name",
			cols:  []string{"1 +\n\t2", "b"},
			kinds: text2,
			recs:  []record.Record{{"3", "x"}},
			want:  "1 +  2  3\nb       x\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			meta := testh.NewRecordMeta(tc.cols, tc.kinds)
			for _, colorOn := range []bool{false, true} {
				pr := output.NewPrinting()
				pr.EnableColor(colorOn)

				got := renderVertical(t, pr, meta, tc.recs)
				if colorOn {
					got = string(colorz.Strip([]byte(got)))
				}
				require.Equal(t, tc.want, got)
			}
		})
	}
}

// TestVerticalRecordWriter_Color checks that only the names and values are
// styled, so that a background color doesn't cover the padding.
func TestVerticalRecordWriter_Color(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	meta := testh.NewRecordMeta([]string{"id", "note"}, []kind.Kind{kind.Int, kind.Text})

	got := renderVertical(t, pr, meta, []record.Record{{int64(1), "one\ntwo"}, {nil, ""}})
	require.Contains(t, got, "\x1b[")

	pr = pr.Scoped(theme.ScopeTable)
	id, note := pr.Header.Sprint("id"), pr.Header.Sprint("note")
	want := id + "    " + pr.NumberInt.Sprint("1") + "\n" +
		note + "  " + pr.String.Sprint("one") + "\n" +
		"      " + pr.String.Sprint("two") + "\n" +
		"\n" +
		id + "    " + pr.Null.Sprint("NULL") + "\n" +
		note + "\n"
	require.Equal(t, want, got)
}

// TestVerticalRecordWriter_Flush checks that records are written by each
// flush, and that batches are separated.
func TestVerticalRecordWriter_Flush(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	ctx := t.Context()
	var buf bytes.Buffer

	w := tablew.NewVerticalRecordWriter(&buf, pr)
	require.NoError(t, w.Open(ctx, testh.NewRecordMeta([]string{"a"}, []kind.Kind{kind.Text})))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"x"}}))
	require.NoError(t, w.Flush(ctx))
	require.Equal(t, "a  x\n", buf.String())
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"y"}}))
	require.NoError(t, w.Flush(ctx))
	require.Equal(t, "a  x\n\na  y\n", buf.String())
	require.NoError(t, w.Close(ctx))
	require.Equal(t, "a  x\n\na  y\n", buf.String())
}

// TestVerticalRecordWriter_NoColumns checks that rows with no columns print
// nothing. Postgres has them for "SELECT FROM actor".
func TestVerticalRecordWriter_NoColumns(t *testing.T) {
	got := renderVertical(t, output.NewPrinting(), record.Meta{}, []record.Record{{}, {}, {}})
	require.Empty(t, got)
}

// TestVerticalRecordWriter_FlushThreshold checks that a large batch is written
// in parts, and not held until the end.
func TestVerticalRecordWriter_FlushThreshold(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	pr.FlushThreshold = 10 // The second record goes past it.
	ctx := t.Context()
	var buf bytes.Buffer

	w := tablew.NewVerticalRecordWriter(&buf, pr)
	require.NoError(t, w.Open(ctx, testh.NewRecordMeta([]string{"a"}, []kind.Kind{kind.Text})))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"1"}, {"2"}, {"3"}}))
	require.Equal(t, "a  1\n\na  2\n", buf.String())
	require.NoError(t, w.Close(ctx))
	require.Equal(t, "a  1\n\na  2\n\na  3\n", buf.String())
}

// TestVerticalRecordWriter_Canceled checks that no more records are written
// after the context is canceled.
func TestVerticalRecordWriter_Canceled(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	ctx, cancel := context.WithCancel(t.Context())
	var buf bytes.Buffer

	w := tablew.NewVerticalRecordWriter(&buf, pr)
	require.NoError(t, w.Open(ctx, testh.NewRecordMeta([]string{"a"}, []kind.Kind{kind.Text})))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"1"}}))
	cancel()
	require.ErrorIs(t, w.WriteRecords(ctx, []record.Record{{"2"}}), context.Canceled)
	require.NoError(t, w.Close(ctx))
	require.Equal(t, "a  1\n", buf.String())
}

type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

func TestVerticalRecordWriter_WriteError(t *testing.T) {
	wantErr := errors.New("disk full")
	ctx := t.Context()
	w := tablew.NewVerticalRecordWriter(failWriter{err: wantErr}, output.NewPrinting())
	require.NoError(t, w.Open(ctx, testh.NewRecordMeta([]string{"a"}, []kind.Kind{kind.Text})))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"x"}}))
	require.ErrorIs(t, w.Close(ctx), wantErr)
}
