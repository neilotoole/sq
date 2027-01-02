//nolint:lll
package xmlw_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/output/xmlw"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
)

func TestRecordWriter_Actor(t *testing.T) {
	const (
		want0 = `<?xml version="1.0"?>
<records />
`
		want3Pretty = `<?xml version="1.0"?>
<records>
  <record>
    <actor_id>1</actor_id>
    <first_name>PENELOPE</first_name>
    <last_name>GUINESS</last_name>
    <last_update>2006-02-15T04:34:33Z</last_update>
  </record>
  <record>
    <actor_id>2</actor_id>
    <first_name>NICK</first_name>
    <last_name>WAHLBERG</last_name>
    <last_update>2006-02-15T04:34:33Z</last_update>
  </record>
  <record>
    <actor_id>3</actor_id>
    <first_name>ED</first_name>
    <last_name>CHASE</last_name>
    <last_update>2006-02-15T04:34:33Z</last_update>
  </record>
</records>
`

		want3NoPretty = `<?xml version="1.0"?>
<records>
<record><actor_id>1</actor_id><first_name>PENELOPE</first_name><last_name>GUINESS</last_name><last_update>2006-02-15T04:34:33Z</last_update></record>
<record><actor_id>2</actor_id><first_name>NICK</first_name><last_name>WAHLBERG</last_name><last_update>2006-02-15T04:34:33Z</last_update></record>
<record><actor_id>3</actor_id><first_name>ED</first_name><last_name>CHASE</last_name><last_update>2006-02-15T04:34:33Z</last_update></record>
</records>
`
	)

	testCases := []struct {
		name    string
		color   bool
		pretty  bool
		numRecs int
		want    string
	}{
		{name: "actor_0_pretty", color: false, pretty: true, numRecs: 0, want: want0},
		{name: "actor_0_no_pretty", color: false, pretty: false, numRecs: 0, want: want0},
		{name: "actor_3_pretty", color: false, pretty: true, numRecs: 3, want: want3Pretty},
		{name: "actor_3_no_pretty", color: false, pretty: false, numRecs: 3, want: want3NoPretty},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			pr := output.NewPrinting()
			pr.EnableColor(tc.color)
			pr.Compact = !tc.pretty

			recMeta, recs := testh.RecordsFromTbl(t, sakila.SL3, sakila.TblActor)
			recs = recs[0:tc.numRecs]

			buf := &bytes.Buffer{}

			w := xmlw.NewRecordWriter(buf, pr)
			require.NoError(t, w.Open(ctx, recMeta))
			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))

			require.Equal(t, tc.want, buf.String())
		})
	}
}

func TestRecordWriter_TblTypes(t *testing.T) {
	ctx := context.Background()
	pr := output.NewPrinting()
	pr.EnableColor(false)

	recMeta, recs := testh.RecordsFromTbl(t, testsrc.MiscDB, testsrc.TblTypes)
	buf := &bytes.Buffer{}

	w := xmlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))

	want, err := os.ReadFile("testdata/tbl_types.xml")
	require.NoError(t, err)
	require.Equal(t, string(want), buf.String())
}

// TestRecordWriter_DoesNotMutatePrintingKey verifies that xmlw.NewRecordWriter
// does not mutate pr.Key, applies the xml.key style to element tags when color
// is enabled (the default theme makes it faint, which the writer used to add
// itself), and emits plain XML when color is disabled.
func TestRecordWriter_DoesNotMutatePrintingKey(t *testing.T) {
	ctx := context.Background()

	pr := output.NewPrinting()
	pr.EnableColor(true)
	origKeySpec := pr.Key.Spec()

	xpr := pr.Scoped(theme.ScopeXML)
	expectedElem := xpr.Key
	expectedKey := pr.Key
	require.NotZero(t, expectedElem.Spec().Attrs&colorz.AttrFaint, "default xml.key is faint")
	require.False(t, expectedElem.Equal(expectedKey))

	recMeta, recs := testh.RecordsFromTbl(t, sakila.SL3, sakila.TblActor)
	recs = recs[:1]

	buf := &bytes.Buffer{}
	w := xmlw.NewRecordWriter(buf, pr)
	require.Equal(t, origKeySpec, pr.Key.Spec(), "NewRecordWriter must not mutate pr.Key")

	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))

	require.Equal(t, origKeySpec, pr.Key.Spec(), "RecordWriter must not mutate pr.Key")

	got := buf.String()
	require.Contains(t, got, expectedElem.Sprint("<records>"))
	require.Contains(t, got, expectedElem.Sprint("</records>"))
	require.Contains(t, got, expectedElem.Sprint("<record>"))
	require.Contains(t, got, expectedElem.Sprint("</record>"))
	require.Contains(t, got, expectedElem.Sprint("<actor_id>"))
	require.Contains(t, got, expectedElem.Sprint("</actor_id>"))
	require.NotContains(t, got, expectedKey.Sprint("<records>"))

	// Monochrome mode must emit plain XML with no ANSI escape sequences.
	prMono := output.NewPrinting()
	prMono.EnableColor(false)
	bufMono := &bytes.Buffer{}
	wMono := xmlw.NewRecordWriter(bufMono, prMono)
	require.NoError(t, wMono.Open(ctx, recMeta))
	require.NoError(t, wMono.WriteRecords(ctx, recs))
	require.NoError(t, wMono.Close(ctx))

	gotMono := bufMono.String()
	require.NotContains(t, gotMono, "\x1b[")
	require.Contains(t, gotMono, "<records>")
	require.Contains(t, gotMono, "<record>")
	require.Contains(t, gotMono, "<actor_id>")
}

func TestRecordWriter_CustomTimeFormat(t *testing.T) {
	ctx := context.Background()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	pr.FormatDatetime = timez.FormatFunc("%Y & %m")
	pr.FormatDate = timez.FormatFunc("%Y & %d")
	pr.FormatTime = timez.FormatFunc("%H & %M")

	meta := testh.NewRecordMeta(
		[]string{"datetime", "date", "time", "text"},
		[]kind.Kind{kind.Datetime, kind.Date, kind.Time, kind.Text},
	)
	tm := time.Date(2020, time.November, 12, 13, 14, 15, 0, time.UTC)
	var buf bytes.Buffer
	w := xmlw.NewRecordWriter(&buf, pr)
	require.NoError(t, w.Open(ctx, meta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, tm, tm, "plain & text"}}))
	require.NoError(t, w.Close(ctx))

	type resultRecord struct {
		Datetime string `xml:"datetime"`
		Date     string `xml:"date"`
		Time     string `xml:"time"`
		Text     string `xml:"text"`
	}
	var got struct {
		Record resultRecord `xml:"record"`
	}
	require.NoError(t, xml.Unmarshal(buf.Bytes(), &got), buf.String())
	require.Equal(t, "2020 & 11", got.Record.Datetime)
	require.Equal(t, "2020 & 12", got.Record.Date)
	require.Equal(t, "13 & 14", got.Record.Time)
	require.Equal(t, "plain & text", got.Record.Text)
}

// TestRecordWriter_ElementNames verifies that a column name that isn't a
// valid XML name, such as one that is empty or starts with a digit, is
// written as a valid element name.
func TestRecordWriter_ElementNames(t *testing.T) {
	ctx := context.Background()
	pr := output.NewPrinting()
	pr.EnableColor(false)

	recMeta := testh.NewRecordMeta(
		[]string{"1", "", "2024", "1st", "a b", "_x", "名前", "area_m²", "µg", "½", "٣", "〇"},
		[]kind.Kind{
			kind.Int, kind.Text, kind.Int, kind.Int, kind.Text, kind.Text, kind.Text,
			kind.Text, kind.Text, kind.Text, kind.Text, kind.Text,
		},
	)
	recs := []record.Record{{int64(1), "a", int64(2), int64(3), "b", "c", "d", "e", "f", "g", "h", "i"}}

	buf := &bytes.Buffer{}
	w := xmlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))

	const want = `<?xml version="1.0"?>
<records>
  <record>
    <_1>1</_1>
    <_>a</_>
    <_2024>2</_2024>
    <_1st>3</_1st>
    <a_b>b</a_b>
    <_x>c</_x>
    <名前>d</名前>
    <area_m_>e</area_m_>
    <_g>f</_g>
    <_>g</_>
    <_٣>h</_٣>
    <〇>i</〇>
  </record>
</records>
`
	require.Equal(t, want, buf.String())

	// The output must be well-formed XML.
	dec := xml.NewDecoder(bytes.NewReader(buf.Bytes()))
	for {
		_, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
	}
}
