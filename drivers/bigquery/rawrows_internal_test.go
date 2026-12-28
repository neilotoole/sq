package bigquery

import (
	"math"
	"math/big"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"
	"github.com/stretchr/testify/require"
)

func TestRawValue(t *testing.T) {
	date := func(y int, m time.Month, d int) civil.Date { return civil.Date{Year: y, Month: m, Day: d} }
	halfPast := time.Date(2024, 1, 1, 13, 14, 15, 500000000, time.UTC)

	testCases := []struct {
		name string
		f    *bigquery.FieldSchema
		v    any
		want bigquery.Value
	}{
		{"null", fld(bigquery.IntegerFieldType), nil, nil},
		{"int64", fld(bigquery.IntegerFieldType), "-9223372036854775808", int64(math.MinInt64)},
		{"float64", fld(bigquery.FloatFieldType), "1.5E10", 1.5e10},
		{"infinity", fld(bigquery.FloatFieldType), "-Infinity", math.Inf(-1)},
		{"bool", fld(bigquery.BooleanFieldType), "true", true},
		{
			"numeric", fld(bigquery.NumericFieldType), "12345678901234567890.123456789",
			mustRat("12345678901234567890.123456789"),
		},
		{"bignumeric", fld(bigquery.BigNumericFieldType), "1e-38", mustRat("1e-38")},
		{"string", fld(bigquery.StringFieldType), "a", "a"},
		{"bytes", fld(bigquery.BytesFieldType), "AP8=", []byte{0, 255}},
		{"date", fld(bigquery.DateFieldType), "2024-01-01", date(2024, 1, 1)},
		{"time", fld(bigquery.TimeFieldType), "13:14:15.500000", civil.TimeOf(halfPast)},
		{"datetime", fld(bigquery.DateTimeFieldType), "2024-01-01T13:14:15.500000", civil.DateTimeOf(halfPast)},
		{"timestamp_micros", fld(bigquery.TimestampFieldType), "1704114855500000", halfPast},
		{"timestamp_seconds", fld(bigquery.TimestampFieldType), "1704114855.500000", halfPast},
		{"timestamp_exponent", fld(bigquery.TimestampFieldType), "1.7041148555E9", halfPast},
		{
			// A float64 can't hold this.
			"timestamp_max", fld(bigquery.TimestampFieldType), "253402300799.999999",
			time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC),
		},
		{
			"timestamp_before_epoch", fld(bigquery.TimestampFieldType), "-0.000001",
			time.Date(1969, 12, 31, 23, 59, 59, 999999000, time.UTC),
		},
		{"json", fld(bigquery.JSONFieldType), `{"a":1}`, `{"a":1}`},
		{"geography", fld(bigquery.GeographyFieldType), "POINT(1 2)", "POINT(1 2)"},
		{"unknown_type", fld("FOO"), "x", "x"},
		{"interval", fld(bigquery.IntervalFieldType), "-0-1 0 0:0:0", &bigquery.IntervalValue{Months: -1}},
		{
			"range_date", rangeOf(bigquery.DateFieldType), "[2024-01-01, UNBOUNDED)",
			&bigquery.RangeValue{Start: date(2024, 1, 1)},
		},
		{
			"range_datetime", rangeOf(bigquery.DateTimeFieldType), "[UNBOUNDED, 2024-01-01T13:14:15.500000)",
			&bigquery.RangeValue{End: civil.DateTimeOf(halfPast)},
		},
		{
			"range_timestamp", rangeOf(bigquery.TimestampFieldType), "[1704114855.500000, UNBOUNDED)",
			&bigquery.RangeValue{Start: halfPast},
		},
		{"array", arr(bigquery.IntegerFieldType), rawArray("1", nil), []bigquery.Value{int64(1), nil}},
		{"array_empty", arr(bigquery.IntegerFieldType), rawArray(), []bigquery.Value{}},
		{"struct", structXY(), rawStruct("1", nil), []bigquery.Value{int64(1), nil}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rawValue(tc.f, tc.v)
			require.NoError(t, err)
			if want, ok := tc.want.(*big.Rat); ok {
				require.IsType(t, want, got)
				require.Zero(t, want.Cmp(got.(*big.Rat)), "got %s", got) //nolint:forcetypeassert
				return
			}
			require.Equal(t, tc.want, got)

			_, err = toDriverValue(tc.f, got)
			require.NoError(t, err)
		})
	}
}

func TestRawValue_Interval(t *testing.T) {
	testCases := []struct {
		raw  string
		want bigquery.IntervalValue
	}{
		{"0-0 0 0:0:0", bigquery.IntervalValue{}},
		{"1-2 3 4:5:6", bigquery.IntervalValue{Years: 1, Months: 2, Days: 3, Hours: 4, Minutes: 5, Seconds: 6}},
		{"0-0 0 -0:30:0", bigquery.IntervalValue{Minutes: -30}},
		{
			"-1-2 3 -4:5:6.789",
			bigquery.IntervalValue{
				Years: -1, Months: -2, Days: 3, Hours: -4, Minutes: -5, Seconds: -6, SubSecondNanos: -789000000,
			},
		},
		{"-0-1 -3 -0:0:0.500", bigquery.IntervalValue{Months: -1, Days: -3, SubSecondNanos: -500000000}},
		{"0-0 0 0:0:0.000001", bigquery.IntervalValue{SubSecondNanos: 1000}},
		{"0-0 0 87840000:0:0", bigquery.IntervalValue{Hours: 87840000}},
	}
	for _, tc := range testCases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := rawValue(fld(bigquery.IntervalFieldType), tc.raw)
			require.NoError(t, err)
			require.Equal(t, &tc.want, got)
			txt, err := toDriverValue(fld(bigquery.IntervalFieldType), got)
			require.NoError(t, err)
			require.Equal(t, tc.raw, txt)
		})
	}
}

func TestRawValue_Error(t *testing.T) {
	testCases := []struct {
		name string
		f    *bigquery.FieldSchema
		v    any
	}{
		{"not_a_string", fld(bigquery.IntegerFieldType), 1.5},
		{"int64", fld(bigquery.IntegerFieldType), "x"},
		{"numeric", fld(bigquery.NumericFieldType), "x"},
		{"bytes", fld(bigquery.BytesFieldType), "?"},
		{"timestamp", fld(bigquery.TimestampFieldType), "x"},
		{"timestamp_too_fine", fld(bigquery.TimestampFieldType), "1.0000001"},
		{"timestamp_too_big", fld(bigquery.TimestampFieldType), "1e30"},
		{"interval", fld(bigquery.IntervalFieldType), "1 day"},
		{"interval_overflow", fld(bigquery.IntervalFieldType), "0-0 99999999999 0:0:0"},
		{"range_brackets", rangeOf(bigquery.DateFieldType), "2024-01-01, UNBOUNDED"},
		{"range_one_end", rangeOf(bigquery.DateFieldType), "[2024-01-01)"},
		{"range_bad_end", rangeOf(bigquery.DateFieldType), "[2024-01-01, x)"},
		{"range_no_type", fld(bigquery.RangeFieldType), "[2024-01-01, UNBOUNDED)"},
		{"array", arr(bigquery.IntegerFieldType), "1"},
		{"array_cell", arr(bigquery.IntegerFieldType), []any{"1"}},
		{"struct", structXY(), "1"},
		{"struct_length", structXY(), rawStruct("1")},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rawValue(tc.f, tc.v)
			require.Error(t, err)
		})
	}
}

func TestNeedsRawRead(t *testing.T) {
	testCases := []struct {
		name string
		f    *bigquery.FieldSchema
		want bool
	}{
		{"string", fld(bigquery.StringFieldType), false},
		{"struct", structXY(), false},
		{"interval", fld(bigquery.IntervalFieldType), true},
		{"interval_array", arr(bigquery.IntervalFieldType), true},
		{"interval_nested", recordOf(recordOf(fld(bigquery.IntervalFieldType))), true},
		{"range_date", rangeOf(bigquery.DateFieldType), false},
		{"range_timestamp", rangeOf(bigquery.TimestampFieldType), true},
		{"range_in_struct", recordOf(rangeOf(bigquery.DateFieldType)), true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, needsRawRead(bigquery.Schema{fld(bigquery.StringFieldType), tc.f}))
		})
	}
}

func mustRat(s string) *big.Rat {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		panic(s)
	}
	return r
}
