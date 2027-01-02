package htmlw_test

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/htmlw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestRecordWriter(t *testing.T) {
	testCases := []struct {
		name     string
		numRecs  int
		fixtPath string
	}{
		{name: "actor_0", numRecs: 0, fixtPath: "testdata/actor_0_rows.html"},
		{name: "actor_3", numRecs: 3, fixtPath: "testdata/actor_3_rows.html"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			recMeta, recs := testh.RecordsFromTbl(t, sakila.SL3, sakila.TblActor)
			recs = recs[0:tc.numRecs]

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			w := htmlw.NewRecordWriter(buf, pr)
			require.NoError(t, w.Open(ctx, recMeta))

			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))

			want, err := os.ReadFile(tc.fixtPath)
			require.NoError(t, err)
			require.Equal(t, string(want), buf.String())
		})
	}
}

// TestRecordWriter_EscapeColumnName verifies that column names, which can
// come from untrusted data such as a CSV header row, are HTML-escaped in the
// table header, the same as cell values.
func TestRecordWriter_EscapeColumnName(t *testing.T) {
	const name = `<b id="x">a&b</b>`
	const escaped = `&lt;b id=&#34;x&#34;&gt;a&amp;b&lt;/b&gt;`

	ctx := context.Background()
	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: name, Kind: kind.Text}, ""),
	}

	buf := &bytes.Buffer{}
	w := htmlw.NewRecordWriter(buf, output.NewPrinting())
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{name}}))
	require.NoError(t, w.Close(ctx))

	got := buf.String()
	require.NotContains(t, got, name)
	require.Contains(t, got, `<th scope="col">`+escaped+`</th>`)
	require.Contains(t, got, `<td>`+escaped+`</td>`)
}

// TestRecordWriter_EscapeTimeFormat verifies that a formatted date or time is
// HTML-escaped like other cell text, because a custom format can have any
// characters in it.
func TestRecordWriter_EscapeTimeFormat(t *testing.T) {
	const wantRow = `    <tr>
      <td>2020 &amp; &lt;11&gt; | x</td>
      <td>2020 &amp; &lt;12&gt; | x</td>
      <td>13 &amp; &lt;14&gt; | x</td>
    </tr>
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
	w := htmlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, tm, tm}}))
	require.NoError(t, w.Close(ctx))
	require.Contains(t, buf.String(), wantRow)
}

// TestRecordWriter_NullAfterValue verifies that a NULL cell is rendered
// empty, and not with the value of the cell before it in the same row.
func TestRecordWriter_NullAfterValue(t *testing.T) {
	ctx := context.Background()
	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "a", Kind: kind.Text}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "b", Kind: kind.Text}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "c", Kind: kind.Int}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "d", Kind: kind.Int}, ""),
	}
	recs := []record.Record{{"x", nil, int64(7), nil}}

	buf := &bytes.Buffer{}
	w := htmlw.NewRecordWriter(buf, output.NewPrinting())
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))

	const wantRow = `    <tr>
      <td>x</td>
      <td></td>
      <td>7</td>
      <td></td>
    </tr>
`
	require.Contains(t, buf.String(), wantRow)
}

// TestRecordWriterFunc_Null verifies that a NULL cell is distinguishable from
// an empty-string cell when a NULL text is set, that the default is unchanged,
// and that the NULL text is HTML-escaped like other cell text.
func TestRecordWriterFunc_Null(t *testing.T) {
	testCases := []struct {
		name     string
		nullText string
		want     string
	}{
		{name: "default", nullText: "", want: "      <td></td>\n"},
		{name: "text", nullText: "(null)", want: "      <td>(null)</td>\n"},
		{name: "escaped", nullText: "<null>", want: "      <td>&lt;null&gt;</td>\n"},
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
			w := htmlw.NewRecordWriterFunc(tc.nullText)(buf, output.NewPrinting())
			require.NoError(t, w.Open(ctx, recMeta))
			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))

			const wantEmpty = "    <tr>\n      <td>1</td>\n      <td></td>\n    </tr>\n"
			require.Contains(t, buf.String(), wantEmpty)
			require.Contains(t, buf.String(), "    <tr>\n      <td>2</td>\n"+tc.want+"    </tr>\n")
		})
	}
}
