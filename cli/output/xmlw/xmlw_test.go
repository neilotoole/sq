//nolint:lll
package xmlw_test

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/fatih/color"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/xmlw"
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
// does not mutate pr.Key (even when pr.Key has spare capacity), applies
// pr.Key + color.Faint to element tags when color is enabled, and emits plain
// XML when color is disabled.
func TestRecordWriter_DoesNotMutatePrintingKey(t *testing.T) {
	ctx := context.Background()

	pr := output.NewPrinting()
	pr.EnableColor(true)
	// Ensure pr.Key has spare slice capacity (cap > len).
	pr.Key.Add(color.Underline)

	expectedKey := color.New(color.FgBlue, color.Bold, color.Underline)
	expectedKey.EnableColor()
	expectedElem := color.New(color.FgBlue, color.Bold, color.Underline, color.Faint)
	expectedElem.EnableColor()

	recMeta, recs := testh.RecordsFromTbl(t, sakila.SL3, sakila.TblActor)
	recs = recs[:1]

	buf := &bytes.Buffer{}
	w := xmlw.NewRecordWriter(buf, pr)
	require.True(t, expectedKey.Equals(pr.Key), "NewRecordWriter must not mutate pr.Key")
	require.Equal(t, expectedKey.Sprint("actor_id"), pr.Key.Sprint("actor_id"))

	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))

	require.True(t, expectedKey.Equals(pr.Key), "RecordWriter must not mutate pr.Key")
	require.Equal(t, expectedKey.Sprint("actor_id"), pr.Key.Sprint("actor_id"))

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
