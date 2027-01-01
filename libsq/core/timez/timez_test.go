package timez_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh/tu"
)

var (
	mar1UTC, _  = timez.ParseDateUTC("2023-03-01")
	denver      *time.Location
	nov12denver time.Time
)

func init() { //nolint:gochecknoinits
	var err error
	if denver, err = time.LoadLocation("America/Denver"); err != nil {
		panic(err)
	}
	nov12denver = time.Date(2020, 11, 12, 13, 14, 15, 12345678, denver)
}

func TestTimestampUTC(t *testing.T) {
	tm := time.Date(2021, 0o1, 0o1, 7, 7, 7, 0, time.UTC)
	s := timez.TimestampUTC(tm)
	require.Equal(t, "2021-01-01T07:07:07.000Z", s)

	// A non-UTC instant must be converted to UTC before formatting.
	// nov12denver is 2020-11-12 13:14:15 MST (-0700) == 20:14:15 UTC.
	require.Equal(t, "2020-11-12T20:14:15.012Z", timez.TimestampUTC(nov12denver))

	s = timez.TimestampUTC(time.Now().UTC())
	t.Log(s)
}

func TestDateUTC(t *testing.T) {
	// A Denver-evening instant that has already rolled over to the next
	// day in UTC, proving DateUTC converts to UTC before formatting.
	// 2020-11-12 20:00 MST == 2020-11-13 03:00 UTC.
	tm := time.Date(2020, 11, 12, 20, 0, 0, 0, denver)
	require.Equal(t, "2020-11-13", timez.DateUTC(tm))

	require.Equal(t, "2023-03-01", timez.DateUTC(mar1UTC))
}

func TestTimestampToRFC3339(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "not_a_time", want: ""},
		{in: "2022-12-30T09:36:31-0700", want: "2022-12-30T16:36:31Z"},      // RFC3339Variant
		{in: "2021-01-01T07:07:07.000Z", want: "2021-01-01T07:07:07Z"},      // ISO8601 (millis dropped)
		{in: "2021-01-16T18:26:39-07:00", want: "2021-01-17T01:26:39Z"},     // RFC3339
		{in: "2021-01-16T18:26:39.216-07:00", want: "2021-01-17T01:26:39Z"}, // RFC3339 w/ fractional
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			require.Equal(t, tc.want, timez.TimestampToRFC3339(tc.in))
		})
	}
}

func TestTimestampToDate(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "not_a_time", want: ""},
		{in: "2021-01-01T07:07:07.000Z", want: "2021-01-01"},
		// 2021-01-16 18:26:39 -0700 == 2021-01-17 01:26:39 UTC, so the
		// UTC date is the following day.
		{in: "2021-01-16T18:26:39-07:00", want: "2021-01-17"},
		{in: "2022-12-30T09:36:31-0700", want: "2022-12-30"},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			require.Equal(t, tc.want, timez.TimestampToDate(tc.in))
		})
	}
}

// parseTimestampUTCTests seeds both TestParseTimestampUTC and FuzzParseTime.
var parseTimestampUTCTests = []struct {
	in      string
	want    int64
	wantErr bool
}{
	{in: "", wantErr: true},
	{in: "not_a_time", wantErr: true},
	{in: "2021-01-16", wantErr: true},                       // date only, not a timestamp
	{in: "2021-01-16T18:18:49.348-0700", want: 1610846329},  // RFC3339Variant
	{in: "2021-01-16T18:26:39.216-07:00", want: 1610846799}, // RFC3339 w/ fractional
	{in: "2021-01-16T18:26:39-07:00", want: 1610846799},     // RFC3339
	{in: "2021-01-17T01:26:39.216Z", want: 1610846799},      // ISO8601
	{in: "2021-01-17T01:26:39Z", want: 1610846799},          // RFC3339 zulu
}

func TestParseTimestampUTC(t *testing.T) {
	for i, tc := range parseTimestampUTCTests {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			tm, err := timez.ParseTimestampUTC(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, time.UTC, tm.Location())
			require.Equal(t, tc.want, tm.Unix())
		})
	}
}

func TestParseLocalDate(t *testing.T) {
	tm, err := timez.ParseLocalDate("2023-03-01")
	require.NoError(t, err)
	require.Equal(t, time.Local, tm.Location())
	y, m, d := tm.Date()
	require.Equal(t, 2023, y)
	require.Equal(t, time.March, m)
	require.Equal(t, 1, d)
	require.Equal(t, 0, tm.Hour())
	require.Equal(t, 0, tm.Minute())
	require.Equal(t, 0, tm.Second())

	// A 'T' marks it as a timestamp, which is rejected.
	_, err = timez.ParseLocalDate("2023-03-01T00:00:00Z")
	require.Error(t, err)

	// A malformed date is rejected by the underlying parse.
	_, err = timez.ParseLocalDate("not_a_date")
	require.Error(t, err)
}

func TestParseDateUTC(t *testing.T) {
	tm, err := timez.ParseDateUTC("2023-03-01")
	require.NoError(t, err)
	require.Equal(t, time.UTC, tm.Location())
	require.Equal(t, "2023-03-01", tm.Format(time.DateOnly))
	require.Equal(t, 0, tm.Hour())

	// A 'T' marks it as a timestamp, which is rejected.
	_, err = timez.ParseDateUTC("2023-03-01T00:00:00Z")
	require.Error(t, err)

	// A malformed date is rejected by the underlying parse.
	_, err = timez.ParseDateUTC("not_a_date")
	require.Error(t, err)
}

// parseDateOrTimestampUTCTests seeds both TestParseDateOrTimestampUTC
// and FuzzParseTime.
var parseDateOrTimestampUTCTests = []struct {
	in      string
	want    int64
	wantErr bool
}{
	{in: "", wantErr: true},
	{in: "not_a_time", wantErr: true},
	{in: "2021-01-16T18:18:49.348-0700", want: 1610846329},
	{in: "2021-01-16T18:26:39.216-07:00", want: 1610846799},
	{in: "2021-01-16T18:26:39-07:00", want: 1610846799},
	{in: "2021-01-17T01:26:39.216Z", want: 1610846799},
	{in: "2021-01-17", want: 1610841600},
}

func TestParseDateOrTimestampUTC(t *testing.T) {
	for i, tc := range parseDateOrTimestampUTCTests {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			tm, err := timez.ParseDateOrTimestampUTC(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, time.UTC, tm.Location())
			require.Equal(t, tc.want, tm.Unix())
		})
	}
}

func TestMustParse(t *testing.T) {
	tm := timez.MustParse(time.RFC3339, "2021-01-16T18:26:39-07:00")
	require.Equal(t, int64(1610846799), tm.Unix())

	require.Panics(t, func() {
		timez.MustParse(time.RFC3339, "not_a_time")
	})
}

func TestZuluTimestamp(t *testing.T) {
	const (
		input = `2022-12-30T09:36:31-0700`
		want  = `2022-12-30T16:36:31Z`
	)
	got := timez.TimestampToRFC3339(input)
	require.Equal(t, want, got)
}

func TestNamedLayouts(t *testing.T) {
	got := timez.NamedLayouts()
	require.NotEmpty(t, got)

	// The returned slice must be a copy: mutating it must not affect
	// a subsequent call.
	got[0] = "MUTATED"
	got2 := timez.NamedLayouts()
	require.NotEqual(t, "MUTATED", got2[0])
}

func TestTimestampLayouts(t *testing.T) {
	require.NotEmpty(t, timez.TimestampLayouts)

	// Every registered layout must be a real time layout, i.e. formatting
	// a known instant must substitute reference-time tokens. A corrupted
	// layout with no recognizable tokens (e.g. "garbage") formats to
	// itself verbatim, which this catches.
	tm := time.Date(2021, 1, 16, 18, 26, 39, 0, time.UTC)
	for name, layout := range timez.TimestampLayouts {
		require.NotEmpty(t, layout, "layout %q must be non-empty", name)
		got := tm.Format(layout)
		require.NotEqual(t, layout, got,
			"layout %q produced no substitution, likely not a valid layout", name)
	}
}

func TestFormatFunc(t *testing.T) {
	// Fixed instant: 2020-11-12 13:14:15.012345678 MST (-0700).
	tm := nov12denver

	t.Run("unix", func(t *testing.T) {
		require.Equal(t, strconv.FormatInt(tm.Unix(), 10), timez.FormatFunc("Unix")(tm))
		require.Equal(t, strconv.FormatInt(tm.UnixMilli(), 10), timez.FormatFunc("UnixMilli")(tm))
		require.Equal(t, strconv.FormatInt(tm.UnixMicro(), 10), timez.FormatFunc("UnixMicro")(tm))
		require.Equal(t, strconv.FormatInt(tm.UnixNano(), 10), timez.FormatFunc("UnixNano")(tm))
	})

	t.Run("case_insensitive", func(t *testing.T) {
		// Named layouts are matched case-insensitively.
		require.Equal(t, timez.FormatFunc("Unix")(tm), timez.FormatFunc("unix")(tm))
		require.Equal(t, timez.FormatFunc("Unix")(tm), timez.FormatFunc("UNIX")(tm))
		require.Equal(t, timez.FormatFunc("RFC3339")(tm), timez.FormatFunc("rfc3339")(tm))
	})

	t.Run("named_stdlib", func(t *testing.T) {
		// Each non-unix named layout must equal direct stdlib formatting.
		cases := map[string]string{
			"ANSIC":       time.ANSIC,
			"DateOnly":    time.DateOnly,
			"DateTime":    time.DateTime,
			"ISO8601":     timez.ISO8601,
			"RFC1123":     time.RFC1123,
			"RFC1123Z":    time.RFC1123Z,
			"RFC3339":     time.RFC3339,
			"RFC3339Nano": time.RFC3339Nano,
			"RFC822":      time.RFC822,
			"RFC822Z":     time.RFC822Z,
			"RFC850":      time.RFC850,
			"TimeOnly":    time.TimeOnly,
			"UnixDate":    time.UnixDate,
		}
		for name, layout := range cases {
			require.Equal(t, tm.Format(layout), timez.FormatFunc(name)(tm),
				"named layout %q", name)
		}
	})

	t.Run("utc", func(t *testing.T) {
		// The "Z" layouts convert the time to UTC, which is 7 hours ahead of tm.
		require.Equal(t, "2020-11-12T20:14:15.012Z", timez.FormatFunc("ISO8601Z")(tm))
		require.Equal(t, "2020-11-12T20:14:15Z", timez.FormatFunc("RFC3339Z")(tm))
		require.Equal(t, "2020-11-12T20:14:15Z", timez.FormatFunc("rfc3339z")(tm))
	})

	t.Run("strftime", func(t *testing.T) {
		// An unrecognized layout is treated as strftime, not stdlib.
		require.Equal(t, "2020/11/12", timez.FormatFunc("%Y/%m/%d")(tm))
		require.Equal(t, strconv.FormatInt(tm.Unix(), 10), timez.FormatFunc("%s")(tm))
	})

	t.Run("all_named", func(t *testing.T) {
		// Every advertised named layout must produce non-empty output.
		for _, layout := range timez.NamedLayouts() {
			require.NotEmpty(t, timez.FormatFunc(layout)(tm), "layout %q", layout)
		}
	})
}

func TestExcelLongDate(t *testing.T) {
	s := mar1UTC.Format(timez.ExcelLongDate)
	require.Equal(t, "Wednesday, March 1, 2023", s)
}

// FuzzParseTime checks the timez parse functions on arbitrary input:
// none panics, each returns a time in its documented location, a parsed
// value formats back to a string that parses to the same instant, and
// ParseDateOrTimestampUTC agrees with the function it delegates to.
func FuzzParseTime(f *testing.F) {
	for _, tc := range parseTimestampUTCTests {
		f.Add(tc.in)
	}
	for _, tc := range parseDateOrTimestampUTCTests {
		f.Add(tc.in)
	}
	f.Add("2023-03-01")
	f.Add("2018-11-04") // Midnight skipped by DST in America/Sao_Paulo.
	f.Add("0000-01-01T00:00:00Z")
	f.Add("9999-12-31T23:59:59.999+14:00")

	// The layouts accept four-digit years only, so a time whose UTC
	// year falls outside 0 to 9999 (from a zone offset at the edge of
	// the range) has no string form that parses back.
	inRange := func(tm time.Time) bool {
		y := tm.UTC().Year()
		return y >= 0 && y <= 9999
	}

	f.Fuzz(func(t *testing.T, s string) {
		ts, tsErr := timez.ParseTimestampUTC(s)
		if tsErr == nil {
			require.Equal(t, time.UTC, ts.Location())
			if inRange(ts) {
				// TimestampUTC has millisecond precision.
				ts2, err := timez.ParseTimestampUTC(timez.TimestampUTC(ts))
				require.NoError(t, err)
				require.True(t, ts.Truncate(time.Millisecond).Equal(ts2),
					"want %s, got %s", ts, ts2)
			}
		}

		d, dErr := timez.ParseDateUTC(s)
		if dErr == nil {
			require.Equal(t, time.UTC, d.Location())
			d2, err := timez.ParseDateUTC(timez.DateUTC(d))
			require.NoError(t, err)
			require.True(t, d.Equal(d2), "want %s, got %s", d, d2)
		}

		ld, ldErr := timez.ParseLocalDate(s)
		if ldErr == nil {
			require.Equal(t, time.Local, ld.Location())
			// Compare dates, not instants. In a zone where a DST change
			// skips midnight, such as America/Sao_Paulo on 2018-11-04,
			// the "midnight" Go returns is 23:00 the day before, and
			// that date then parses to 00:00 on that day.
			ld2, err := timez.ParseLocalDate(ld.Format(time.DateOnly))
			require.NoError(t, err)
			require.Equal(t, ld.Format(time.DateOnly), ld2.Format(time.DateOnly))
		}

		got, err := timez.ParseDateOrTimestampUTC(s)
		want, wantErr := d, dErr
		if strings.ContainsRune(s, 'T') {
			want, wantErr = ts, tsErr
		}
		if wantErr != nil {
			require.Error(t, err)
			return
		}
		require.NoError(t, err)
		require.Equal(t, time.UTC, got.Location())
		require.True(t, want.Equal(got), "want %s, got %s", want, got)
	})
}

func TestParseTimeOfDay(t *testing.T) {
	plus2 := time.FixedZone("", 2*60*60)

	testCases := []struct {
		in     string
		want   time.Time
		wantOK bool
	}{
		{in: "13:14:15", want: time.Date(1, 1, 1, 13, 14, 15, 0, time.UTC), wantOK: true},
		{in: "00:00:00", want: time.Time{}, wantOK: true},
		{in: "13:14:15.123456", want: time.Date(1, 1, 1, 13, 14, 15, 123456000, time.UTC), wantOK: true},
		{in: "13:14", want: time.Date(1, 1, 1, 13, 14, 0, 0, time.UTC), wantOK: true},
		{in: "13:14:15Z", want: time.Date(1, 1, 1, 13, 14, 15, 0, time.UTC), wantOK: true},
		{in: "13:14Z", want: time.Date(1, 1, 1, 13, 14, 0, 0, time.UTC), wantOK: true},
		{in: "13:14+02", want: time.Date(1, 1, 1, 13, 14, 0, 0, plus2), wantOK: true},
		{in: "13:14+02:00", want: time.Date(1, 1, 1, 13, 14, 0, 0, plus2), wantOK: true},
		{in: "13:14:15+00", want: time.Date(1, 1, 1, 13, 14, 15, 0, time.UTC), wantOK: true},
		{in: "13:14:15+02", want: time.Date(1, 1, 1, 13, 14, 15, 0, plus2), wantOK: true},
		{in: "13:14:15.5+02:00", want: time.Date(1, 1, 1, 13, 14, 15, 500000000, plus2), wantOK: true},
		{in: "13:14:15+02:00:00", want: time.Date(1, 1, 1, 13, 14, 15, 0, plus2), wantOK: true},
		// These are valid in MySQL or Postgres, but aren't a time of day.
		{in: "24:00:00"},
		{in: "100:00:00"},
		{in: "-01:00:00"},
		// The offset is out of range. time.Parse accepts these.
		{in: "13:14:15+24:00"},
		{in: "13:14:15+24:60"},
		{in: "13:14:15+02:60"},
		{in: "13:14:15+02:00:60"},
		{in: ""},
		{in: "2020-11-12T13:14:15Z"},
		{in: "2020-11-12 13:14:15"},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			got, ok := timez.ParseTimeOfDay(tc.in)
			require.Equal(t, tc.wantOK, ok)
			require.Truef(t, tc.want.Equal(got), "want %v, got %v", tc.want, got)
			_, wantOffset := tc.want.Zone()
			_, gotOffset := got.Zone()
			require.Equal(t, wantOffset, gotOffset)
			require.Equal(t, tc.want.Format(time.TimeOnly), got.Format(time.TimeOnly))
		})
	}
}

// TestParseTimeOfDay_Local verifies that the result doesn't depend on the local
// time zone. If the offset is one that the local time zone uses, [time.Parse]
// returns a time in that time zone.
func TestParseTimeOfDay_Local(t *testing.T) {
	// time.Local is global, so this test can't run in parallel with others.
	orig := time.Local
	t.Cleanup(func() { time.Local = orig })
	time.Local = time.FixedZone("LOCAL", 2*60*60)

	got, ok := timez.ParseTimeOfDay("13:14:15+02")
	require.True(t, ok)
	name, offset := got.Zone()
	require.Empty(t, name)
	require.Equal(t, 2*60*60, offset)
}
