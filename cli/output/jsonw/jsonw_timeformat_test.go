package jsonw_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh"
)

// TestRecordWriter_EscapeTimeFormat verifies that a formatted date or time is
// escaped like other strings, because a custom format can have characters such
// as a quote or a backslash in it.
func TestRecordWriter_EscapeTimeFormat(t *testing.T) {
	const (
		wantDatetime = `2020 "11" \ x`
		wantDate     = `2020 "12" \ x`
		wantTime     = `13 "14" \ x`
	)

	writers := []struct {
		name  string
		newFn output.NewRecordWriterFunc
		// isArray is true if the writer writes a record as an array of values.
		isArray bool
	}{
		{name: "json", newFn: jsonw.NewStdRecordWriter},
		{name: "jsonl", newFn: jsonw.NewObjectRecordWriter},
		{name: "jsona", newFn: jsonw.NewArrayRecordWriter, isArray: true},
	}

	ctx := context.Background()
	tm := time.Date(2020, time.November, 12, 13, 14, 15, 0, time.UTC)
	// A time in a column of unknown kind is written as a datetime.
	recMeta := testh.NewRecordMeta(
		[]string{"datetime", "date", "time", "unknown"},
		[]kind.Kind{kind.Datetime, kind.Date, kind.Time, kind.Unknown},
	)

	for _, wr := range writers {
		for _, opts := range []struct{ enableColor, asNumber bool }{
			{false, false}, {false, true}, {true, false}, {true, true},
		} {
			enableColor, asNumber := opts.enableColor, opts.asNumber
			name := fmt.Sprintf("%s/color=%v/number=%v", wr.name, enableColor, asNumber)

			t.Run(name, func(t *testing.T) {
				pr := output.NewPrinting()
				pr.EnableColor(enableColor)
				pr.FormatDatetime = timez.FormatFunc(`%Y "%m" \ x`)
				pr.FormatDate = timez.FormatFunc(`%Y "%d" \ x`)
				pr.FormatTime = timez.FormatFunc(`%H "%M" \ x`)
				// These are true by default in the CLI, but not in NewPrinting.
				// The text isn't an integer, so it's written as a string.
				pr.FormatDatetimeAsNumber = asNumber
				pr.FormatDateAsNumber = asNumber
				pr.FormatTimeAsNumber = asNumber

				buf := &bytes.Buffer{}
				w := wr.newFn(buf, pr)
				require.NoError(t, w.Open(ctx, recMeta))
				require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, tm, tm, tm}}))
				require.NoError(t, w.Close(ctx))

				// Without the color codes, the output must be valid JSON.
				require.Equal(t, enableColor, reANSI.Match(buf.Bytes()))
				data := reANSI.ReplaceAll(buf.Bytes(), nil)

				if wr.isArray {
					var got []string
					require.NoError(t, json.Unmarshal(data, &got), string(data))
					require.Equal(t, []string{wantDatetime, wantDate, wantTime, wantDatetime}, got)
					return
				}

				var got map[string]string
				if wr.name == "json" {
					var recs []map[string]string
					require.NoError(t, json.Unmarshal(data, &recs), string(data))
					require.Len(t, recs, 1)
					got = recs[0]
				} else {
					require.NoError(t, json.Unmarshal(data, &got), string(data))
				}
				require.Equal(t, map[string]string{
					"datetime": wantDatetime,
					"date":     wantDate,
					"time":     wantTime,
					"unknown":  wantDatetime,
				}, got)
			})
		}
	}
}

// TestRecordWriter_TimeAsNumber verifies that a date or time whose formatted
// text is an integer is written as a JSON number if the option for its kind is
// set, and as a string if it isn't.
func TestRecordWriter_TimeAsNumber(t *testing.T) {
	testCases := []struct {
		name                 string
		datetime, date, time bool
		want                 string
	}{
		{name: "none", want: `["2020", "12", "14", "2020"]`},
		// Each option applies only to its own kind.
		{name: "datetime", datetime: true, want: `[2020, "12", "14", 2020]`},
		{name: "date", date: true, want: `["2020", 12, "14", "2020"]`},
		{name: "time", time: true, want: `["2020", "12", 14, "2020"]`},
		{name: "all", datetime: true, date: true, time: true, want: `[2020, 12, 14, 2020]`},
	}

	ctx := context.Background()
	tm := time.Date(2020, time.November, 12, 13, 14, 15, 0, time.UTC)
	// A time in a column of unknown kind is written as a datetime.
	recMeta := testh.NewRecordMeta(
		[]string{"datetime", "date", "time", "unknown"},
		[]kind.Kind{kind.Datetime, kind.Date, kind.Time, kind.Unknown},
	)

	for _, tc := range testCases {
		for _, enableColor := range []bool{false, true} {
			name := tc.name + "/mono"
			if enableColor {
				name = tc.name + "/color"
			}

			t.Run(name, func(t *testing.T) {
				pr := output.NewPrinting()
				pr.EnableColor(enableColor)
				pr.FormatDatetime = timez.FormatFunc("%Y")
				pr.FormatDate = timez.FormatFunc("%d")
				pr.FormatTime = timez.FormatFunc("%M")
				pr.FormatDatetimeAsNumber = tc.datetime
				pr.FormatDateAsNumber = tc.date
				pr.FormatTimeAsNumber = tc.time

				buf := &bytes.Buffer{}
				w := jsonw.NewArrayRecordWriter(buf, pr)
				require.NoError(t, w.Open(ctx, recMeta))
				require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, tm, tm, tm}}))
				require.NoError(t, w.Close(ctx))

				require.Equal(t, enableColor, reANSI.Match(buf.Bytes()))
				require.Equal(t, tc.want+"\n", reANSI.ReplaceAllString(buf.String(), ""))

				if enableColor && tc.datetime {
					// The number has the color's start and end codes around it.
					clr := pr.Scoped(theme.ScopeJSON).Datetime
					require.Equal(t, 2, strings.Count(buf.String(), clr.Sprint("2020")), "%q", buf.String())
				}
			})
		}
	}
}

// TestRecordWriter_TimeText verifies that a time that the driver returns as
// text is formatted if [output.Printing.FormatTimeText] is set, with and
// without color.
func TestRecordWriter_TimeText(t *testing.T) {
	ctx := context.Background()
	// Only a column of kind.Time is affected.
	recMeta := testh.NewRecordMeta([]string{"time", "text"}, []kind.Kind{kind.Time, kind.Text})
	rec := record.Record{"13:14:15.5", "13:14:15.5"}

	for _, enableColor := range []bool{false, true} {
		for _, formatText := range []bool{false, true} {
			t.Run(fmt.Sprintf("color=%v/formatText=%v", enableColor, formatText), func(t *testing.T) {
				pr := output.NewPrinting()
				pr.EnableColor(enableColor)
				pr.FormatTime = timez.FormatFunc("%Hh%M")
				pr.FormatTimeText = formatText

				buf := &bytes.Buffer{}
				w := jsonw.NewArrayRecordWriter(buf, pr)
				require.NoError(t, w.Open(ctx, recMeta))
				require.NoError(t, w.WriteRecords(ctx, []record.Record{rec}))
				require.NoError(t, w.Close(ctx))

				want := `["13:14:15.5", "13:14:15.5"]` + "\n"
				if formatText {
					want = `["13h14", "13:14:15.5"]` + "\n"
				}
				require.Equal(t, enableColor, reANSI.Match(buf.Bytes()))
				require.Equal(t, want, reANSI.ReplaceAllString(buf.String(), ""))
				require.Equal(t, record.Record{"13:14:15.5", "13:14:15.5"}, rec, "the input is not modified")
			})
		}
	}
}
