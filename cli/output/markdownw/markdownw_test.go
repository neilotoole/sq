package markdownw_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/markdownw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestRecordWriter(t *testing.T) {
	const (
		want0 = `| actor_id | first_name | last_name | last_update |
| --- | --- | --- | --- |
`
		want3 = `| actor_id | first_name | last_name | last_update |
| --- | --- | --- | --- |
| 1 | PENELOPE | GUINESS | 2006-02-15T04:34:33Z |
| 2 | NICK | WAHLBERG | 2006-02-15T04:34:33Z |
| 3 | ED | CHASE | 2006-02-15T04:34:33Z |
`
	)

	testCases := []struct {
		name    string
		numRecs int
		want    string
	}{
		{name: "actor_0", numRecs: 0, want: want0},
		{name: "actor_3", numRecs: 3, want: want3},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			recMeta, recs := testh.RecordsFromTbl(t, sakila.SL3, sakila.TblActor)
			recs = recs[0:tc.numRecs]

			buf := &bytes.Buffer{}
			w := markdownw.NewRecordWriter(buf, output.NewPrinting())
			require.NoError(t, w.Open(ctx, recMeta))

			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))
			require.Equal(t, tc.want, buf.String())
		})
	}
}

// TestRecordWriter_EscapeColumnName verifies that column names, which can
// come from untrusted data such as a CSV header row, are escaped in the
// table header the same way as cell values.
func TestRecordWriter_EscapeColumnName(t *testing.T) {
	const name = "<b>a|b</b>"
	const want = `| &lt;b&gt;a&vert;b&lt;/b&gt; |
| --- |
| &lt;b&gt;a&vert;b&lt;/b&gt; |
`

	ctx := context.Background()
	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: name, Kind: kind.Text}, ""),
	}

	buf := &bytes.Buffer{}
	w := markdownw.NewRecordWriter(buf, output.NewPrinting())
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{name}}))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}

// TestRecordWriter_EscapeCarriageReturn verifies that a lone carriage return
// in a column name or cell value doesn't split the table row. CommonMark
// treats a lone "\r" as a line ending, the same as "\n" and "\r\n". It's
// written as "&#13;", not "<br/>", so that it differs from "\n" (see #1751).
func TestRecordWriter_EscapeCarriageReturn(t *testing.T) {
	const want = `| a&#13;b<br/>c<br/>d |
| --- |
| v1&#13;v2<br/>v3<br/>v4 |
`

	ctx := context.Background()
	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "a\rb\r\nc\nd", Kind: kind.Text}, ""),
	}

	buf := &bytes.Buffer{}
	w := markdownw.NewRecordWriter(buf, output.NewPrinting())
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"v1\rv2\r\nv3\nv4"}}))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}

// TestRecordWriter_EscapeInlineSyntax verifies that link, image and code span
// syntax in a column name or value is escaped, so the data can't render as a
// link, load an image, or swallow the <br/> written for a line ending. A
// backslash is escaped too, so it can't cancel an escape, or the "<" of a
// <br/>.
func TestRecordWriter_EscapeInlineSyntax(t *testing.T) {
	testCases := []struct {
		name string
		in   string
		want string
	}{
		{name: "image", in: "![p](https://example.invalid/t.png)", want: `!\[p\](https://example.invalid/t.png)`},
		{name: "link", in: "[c](javascript:alert(1))", want: `\[c\](javascript:alert(1))`},
		{name: "ref_link", in: "[a][b]", want: `\[a\]\[b\]`},
		{name: "code_span", in: "`a\nb`", want: "\\`a<br/>b\\`"},
		{name: "backslash_before_newline", in: "a\\\nb", want: `a\\<br/>b`},
		{name: "backslash_before_cr", in: "a\\\rb", want: `a\\&#13;b`},
		{name: "escaped_bracket", in: `\[x]`, want: `\\\[x\]`},
		{name: "backslash_before_pipe", in: `a\|b`, want: `a\\&vert;b`},
		{name: "backslash_before_amp", in: `a\&b`, want: `a\\&amp;b`},
		{name: "entity_text", in: "&vert;<br/>", want: "&amp;vert;&lt;br/&gt;"},
		{name: "snake_case_unchanged", in: "first_name", want: "first_name"},
		{name: "arithmetic_unchanged", in: "a*b", want: "a*b"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			recMeta := record.Meta{
				record.NewFieldMeta(&record.ColumnTypeData{Name: tc.in, Kind: kind.Text}, ""),
			}

			buf := &bytes.Buffer{}
			w := markdownw.NewRecordWriter(buf, output.NewPrinting())
			require.NoError(t, w.Open(ctx, recMeta))
			require.NoError(t, w.WriteRecords(ctx, []record.Record{{tc.in}}))
			require.NoError(t, w.Close(ctx))

			want := "| " + tc.want + " |\n| --- |\n| " + tc.want + " |\n"
			require.Equal(t, want, buf.String())
		})
	}
}

// TestRecordWriter_EscapeTimeFormat verifies that a formatted date or time is
// escaped like other cell text, because a custom format can have any
// characters in it.
func TestRecordWriter_EscapeTimeFormat(t *testing.T) {
	const want = `| a | b | c |
| --- | --- | --- |
| 2020 &amp; &lt;11&gt; &vert; x | 2020 &amp; &lt;12&gt; &vert; x | 13 &amp; &lt;14&gt; &vert; x |
`

	ctx := context.Background()
	recMeta := testh.NewRecordMeta(
		[]string{"a", "b", "c"},
		[]kind.Kind{kind.Datetime, kind.Date, kind.Time},
	)
	tm := time.Date(2020, time.November, 12, 13, 14, 15, 0, time.UTC)

	pr := output.NewPrinting()
	pr.FormatDatetime = timez.FormatFunc("%Y & <%m> | x")
	pr.FormatDate = timez.FormatFunc("%Y & <%d> | x")
	pr.FormatTime = timez.FormatFunc("%H & <%M> | x")

	buf := &bytes.Buffer{}
	w := markdownw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, tm, tm}}))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}

// TestRecordWriter_NullAfterValue verifies that a NULL cell is rendered
// empty, and not with the value of the cell before it in the same row.
func TestRecordWriter_NullAfterValue(t *testing.T) {
	const want = `| a | b | c | d |
| --- | --- | --- | --- |
| x |  | 7 |  |
`

	ctx := context.Background()
	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "a", Kind: kind.Text}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "b", Kind: kind.Text}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "c", Kind: kind.Int}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "d", Kind: kind.Int}, ""),
	}
	recs := []record.Record{{"x", nil, int64(7), nil}}

	buf := &bytes.Buffer{}
	w := markdownw.NewRecordWriter(buf, output.NewPrinting())
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}

// TestRecordWriterFunc_Null verifies that a NULL cell is distinguishable from
// an empty-string cell when a NULL text is set, that the default is unchanged,
// and that the NULL text is escaped like other cell text.
func TestRecordWriterFunc_Null(t *testing.T) {
	testCases := []struct {
		name     string
		nullText string
		want     string
	}{
		{name: "default", nullText: "", want: "| 1 |  |\n| 2 |  |\n"},
		{name: "text", nullText: "(null)", want: "| 1 |  |\n| 2 | (null) |\n"},
		{name: "escaped", nullText: "a|b<null>", want: "| 1 |  |\n| 2 | a&vert;b&lt;null&gt; |\n"},
	}

	ctx := context.Background()
	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "id", Kind: kind.Int}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "name", Kind: kind.Text}, ""),
	}
	recs := []record.Record{{int64(1), ""}, {int64(2), nil}}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			w := markdownw.NewRecordWriterFunc(tc.nullText)(buf, output.NewPrinting())
			require.NoError(t, w.Open(ctx, recMeta))
			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))
			require.Equal(t, "| id | name |\n| --- | --- |\n"+tc.want, buf.String())
		})
	}
}
