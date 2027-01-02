package yamlw_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh"
)

// TestRecordWriter_ZeroTime verifies that a zero time.Time renders as its
// value, not as null. A driver that returns TIME as a time.Time on 0001-01-01,
// such as DuckDB, returns midnight as the zero time.Time. A NULL value arrives
// as nil and must still render as null. See #1825.
func TestRecordWriter_ZeroTime(t *testing.T) {
	const want = `- t: 00:00:00
  d: 0001-01-01
  ts: 0001-01-01T00:00:00Z
  "n": null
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
	w := yamlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}

// TestRecordWriter_TimeInTextColumn verifies that a time renders as a datetime in
// a column of a kind that isn't a date or time. A SQLite column can have both text
// and times, and its kind can come from its first value.
func TestRecordWriter_TimeInTextColumn(t *testing.T) {
	ctx := context.Background()
	tm := time.Date(2020, time.November, 9, 13, 14, 15, 0, time.UTC)
	recMeta := testh.NewRecordMeta([]string{"a", "b"}, []kind.Kind{kind.Text, kind.Unknown})

	pr := output.NewPrinting()
	pr.EnableColor(false)
	buf := &bytes.Buffer{}
	w := yamlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"", ""}, {tm, tm}}))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, `- a: ""
  b: ""
- a: 2020-11-09T13:14:15Z
  b: 2020-11-09T13:14:15Z
`, buf.String())
}

// TestRecordWriter_TimeFormat verifies that a formatted date or time is quoted
// if YAML would otherwise read it as something else. A number is quoted only if
// the option to print it as a number is off.
func TestRecordWriter_TimeFormat(t *testing.T) {
	testCases := []struct {
		name     string
		layout   string
		asNumber bool
		want     string
	}{
		{name: "explicit_key", layout: "? %Y", want: `"? 2020"`},
		{name: "explicit_key_number", layout: "? %Y", asNumber: true, want: `"? 2020"`},
		{name: "not_explicit_key", layout: "?%Y", want: `?2020`},
		{name: "year", layout: "%Y", want: `"2020"`},
		{name: "year_number", layout: "%Y", asNumber: true, want: `2020`},
		{name: "leading_zero", layout: "0%M", want: `"014"`},
		// This isn't a valid octal number, so go-yaml doesn't quote it.
		{name: "leading_zero_not_octal", layout: "%d", want: `"09"`},
		{name: "unix", layout: "Unix", want: `"1604927655"`},
		{name: "unix_number", layout: "Unix", asNumber: true, want: `1604927655`},
		// A YAML 1.1 parser reads these as a number in base 60 if they're not quoted.
		// The other parsers, such as yaml.v3, read them as text.
		{name: "hour_minute", layout: "%H:%M", want: `"13:14"`},
		{name: "hour_minute_as_number", layout: "%H:%M", asNumber: true, want: `"13:14"`},
		{name: "not_hour_minute", layout: "5%S:%M", want: `"515:14"`},
		{name: "plus_hour_minute", layout: "+%H:%M", want: `"+13:14"`},
		{name: "minus_hour_minute", layout: "-%H:%M", want: `"-13:14"`},
		{name: "hour_minute_fraction", layout: "%H:%M.%S", want: `"13:14.15"`},
		{name: "hour_minute_point", layout: "%H:%M.", want: `"13:14."`},
		{name: "hour_minute_text", layout: "%H:%Mh", want: `13:14h`},
		{name: "default", layout: timez.DefaultDatetime, want: `2020-11-09T13:14:15Z`},
	}

	ctx := context.Background()
	tm := time.Date(2020, time.November, 9, 13, 14, 15, 0, time.UTC)
	recMeta := testh.NewRecordMeta(
		[]string{"ts", "d", "t"},
		[]kind.Kind{kind.Datetime, kind.Date, kind.Time},
	)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			pr := output.NewPrinting()
			pr.EnableColor(false)
			pr.FormatDatetime = timez.FormatFunc(tc.layout)
			pr.FormatDate = pr.FormatDatetime
			pr.FormatTime = pr.FormatDatetime
			pr.FormatDatetimeAsNumber = tc.asNumber
			pr.FormatDateAsNumber = tc.asNumber
			pr.FormatTimeAsNumber = tc.asNumber

			buf := &bytes.Buffer{}
			w := yamlw.NewRecordWriter(buf, pr)
			require.NoError(t, w.Open(ctx, recMeta))
			require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, tm, tm}}))
			require.NoError(t, w.Close(ctx))
			require.Equal(t, "- ts: "+tc.want+"\n  d: "+tc.want+"\n  t: "+tc.want+"\n", buf.String())

			var got []map[string]any
			require.NoError(t, yamlv3.Unmarshal(buf.Bytes(), &got))
			if text := pr.FormatTime(tm); !tc.asNumber && tc.name != "default" {
				require.Equal(t, map[string]any{"ts": text, "d": text, "t": text}, got[0])
			}
		})
	}
}
