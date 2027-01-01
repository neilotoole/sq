package jsonw_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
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
		for _, enableColor := range []bool{false, true} {
			name := wr.name + "/mono"
			if enableColor {
				name = wr.name + "/color"
			}

			t.Run(name, func(t *testing.T) {
				pr := output.NewPrinting()
				pr.EnableColor(enableColor)
				pr.FormatDatetime = timez.FormatFunc(`%Y "%m" \ x`)
				pr.FormatDate = timez.FormatFunc(`%Y "%d" \ x`)
				pr.FormatTime = timez.FormatFunc(`%H "%M" \ x`)

				buf := &bytes.Buffer{}
				w := wr.newFn(buf, pr)
				require.NoError(t, w.Open(ctx, recMeta))
				require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, tm, tm, tm}}))
				require.NoError(t, w.Close(ctx))

				if enableColor {
					// The color codes mean that it can't be parsed as JSON.
					require.Contains(t, buf.String(), `"2020 \"11\" \\ x"`)
					require.Contains(t, buf.String(), `"2020 \"12\" \\ x"`)
					require.Contains(t, buf.String(), `"13 \"14\" \\ x"`)
					require.NotContains(t, buf.String(), wantDatetime)
					return
				}

				if wr.isArray {
					var got []string
					require.NoError(t, json.Unmarshal(buf.Bytes(), &got), buf.String())
					require.Equal(t, []string{wantDatetime, wantDate, wantTime, wantDatetime}, got)
					return
				}

				var got map[string]string
				if wr.name == "json" {
					var recs []map[string]string
					require.NoError(t, json.Unmarshal(buf.Bytes(), &recs), buf.String())
					require.Len(t, recs, 1)
					got = recs[0]
				} else {
					require.NoError(t, json.Unmarshal(buf.Bytes(), &got), buf.String())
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
