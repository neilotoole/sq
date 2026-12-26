package bigquery

import (
	"bytes"
	"context"
	sqldriver "database/sql/driver"
	"log/slog"
	"math"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// fld returns a field schema of type typ.
func fld(typ bigquery.FieldType) *bigquery.FieldSchema {
	return &bigquery.FieldSchema{Name: "c", Type: typ}
}

// arr returns a repeated field schema of type typ.
func arr(typ bigquery.FieldType) *bigquery.FieldSchema {
	f := fld(typ)
	f.Repeated = true
	return f
}

// recordOf returns a STRUCT field schema.
func recordOf(fields ...*bigquery.FieldSchema) *bigquery.FieldSchema {
	f := fld(bigquery.RecordFieldType)
	f.Schema = fields
	return f
}

// named returns f with its name set to name.
func named(name string, f *bigquery.FieldSchema) *bigquery.FieldSchema {
	f.Name = name
	return f
}

// rangeOf returns a RANGE field schema with element type elem.
func rangeOf(elem bigquery.FieldType) *bigquery.FieldSchema {
	f := fld(bigquery.RangeFieldType)
	f.RangeElementType = &bigquery.RangeElementType{Type: elem}
	return f
}

// sized returns f with type parameters.
func sized(f *bigquery.FieldSchema, maxLen, precision, scale int64) *bigquery.FieldSchema {
	f.MaxLength, f.Precision, f.Scale = maxLen, precision, scale
	return f
}

func structXY() *bigquery.FieldSchema {
	return recordOf(named("x", fld(bigquery.IntegerFieldType)), named("y", fld(bigquery.StringFieldType)))
}

func TestTypeName(t *testing.T) {
	testCases := []struct {
		f    *bigquery.FieldSchema
		want string
	}{
		{fld(bigquery.IntegerFieldType), "INT64"},
		{fld(bigquery.FloatFieldType), "FLOAT64"},
		{fld(bigquery.BooleanFieldType), "BOOL"},
		{fld(bigquery.NumericFieldType), "NUMERIC"},
		{sized(fld(bigquery.NumericFieldType), 0, 5, 2), "NUMERIC(5,2)"},
		{sized(fld(bigquery.NumericFieldType), 0, 5, 0), "NUMERIC(5,0)"},
		{fld(bigquery.BigNumericFieldType), "BIGNUMERIC"},
		{sized(fld(bigquery.BigNumericFieldType), 0, 50, 10), "BIGNUMERIC(50,10)"},
		{fld(bigquery.StringFieldType), "STRING"},
		{sized(fld(bigquery.StringFieldType), 10, 0, 0), "STRING(10)"},
		{fld(bigquery.BytesFieldType), "BYTES"},
		{sized(fld(bigquery.BytesFieldType), 10, 0, 0), "BYTES(10)"},
		{fld(bigquery.DateFieldType), "DATE"},
		{fld(bigquery.TimeFieldType), "TIME"},
		{fld(bigquery.DateTimeFieldType), "DATETIME"},
		{fld(bigquery.TimestampFieldType), "TIMESTAMP"},
		{fld(bigquery.JSONFieldType), "JSON"},
		{fld(bigquery.IntervalFieldType), "INTERVAL"},
		{fld(bigquery.GeographyFieldType), "GEOGRAPHY"},
		{rangeOf(bigquery.DateFieldType), "RANGE<DATE>"},
		{fld(bigquery.RangeFieldType), "RANGE"},
		{arr(bigquery.IntegerFieldType), "ARRAY<INT64>"},
		{structXY(), "STRUCT<x INT64, y STRING>"},
		{
			recordOf(
				named("a", sized(arr(bigquery.NumericFieldType), 0, 5, 2)),
				named("b", structXY()),
			),
			"STRUCT<a ARRAY<NUMERIC(5,2)>, b STRUCT<x INT64, y STRING>>",
		},
		{fld("FOO"), "FOO"},
	}

	for _, tc := range testCases {
		t.Run(tc.want, func(t *testing.T) {
			require.Equal(t, tc.want, typeName(tc.f))
		})
	}
}

func TestKindOf(t *testing.T) {
	testCases := []struct {
		f    *bigquery.FieldSchema
		want kind.Kind
	}{
		{fld(bigquery.IntegerFieldType), kind.Int},
		{fld(bigquery.FloatFieldType), kind.Float},
		{fld(bigquery.BooleanFieldType), kind.Bool},
		{fld(bigquery.NumericFieldType), kind.Decimal},
		{sized(fld(bigquery.NumericFieldType), 0, 5, 2), kind.Decimal},
		{fld(bigquery.BigNumericFieldType), kind.Decimal},
		{fld(bigquery.StringFieldType), kind.Text},
		{sized(fld(bigquery.StringFieldType), 10, 0, 0), kind.Text},
		{fld(bigquery.BytesFieldType), kind.Bytes},
		{sized(fld(bigquery.BytesFieldType), 10, 0, 0), kind.Bytes},
		{fld(bigquery.DateFieldType), kind.Date},
		{fld(bigquery.TimeFieldType), kind.Time},
		{fld(bigquery.DateTimeFieldType), kind.Datetime},
		{fld(bigquery.TimestampFieldType), kind.Datetime},
		{fld(bigquery.JSONFieldType), kind.Text},
		{arr(bigquery.IntegerFieldType), kind.Text},
		{structXY(), kind.Text},
		{fld(bigquery.IntervalFieldType), kind.Text},
		{fld(bigquery.GeographyFieldType), kind.Text},
		{rangeOf(bigquery.DateFieldType), kind.Text},
		{fld("FOO"), kind.Unknown},
	}

	for _, tc := range testCases {
		t.Run(typeName(tc.f), func(t *testing.T) {
			buf := &bytes.Buffer{}
			ctx := lg.NewContext(context.Background(), slog.New(slog.NewTextHandler(buf, nil)))

			require.Equal(t, tc.want, kindOf(ctx, tc.f))
			require.Equal(t, tc.want, kindFromTypeName(typeName(tc.f)))
			if tc.want == kind.Unknown {
				require.Contains(t, buf.String(), "level=WARN")
				require.Contains(t, buf.String(), "db_type=FOO")
				require.Contains(t, buf.String(), "column=c")
			} else {
				require.Empty(t, buf.String())
			}
		})
	}
}

func TestScanType(t *testing.T) {
	testCases := map[kind.Kind]reflect.Type{
		kind.Int:      sqlz.RTypeNullInt64,
		kind.Float:    sqlz.RTypeNullFloat64,
		kind.Decimal:  sqlz.RTypeNullDecimal,
		kind.Bool:     sqlz.RTypeNullBool,
		kind.Text:     sqlz.RTypeNullString,
		kind.Bytes:    sqlz.RTypeBytes,
		kind.Date:     sqlz.RTypeNullTime,
		kind.Time:     sqlz.RTypeNullTime,
		kind.Datetime: sqlz.RTypeNullTime,
		kind.Unknown:  sqlz.RTypeNullString,
		kind.Null:     sqlz.RTypeNullString,
		kind.UUID:     sqlz.RTypeNullString,
	}

	for knd, want := range testCases {
		require.Equal(t, want, scanType(knd), knd.String())
	}
}

func TestToDriverValue(t *testing.T) {
	const (
		maxNumeric = "99999999999999999999999999999.999999999"
		nines38    = "99999999999999999999999999999999999999"
		maxBig     = nines38 + "." + nines38
	)

	rat := func(s string) *big.Rat {
		r, ok := new(big.Rat).SetString(s)
		require.True(t, ok)
		return r
	}
	interval := func(s string) *bigquery.IntervalValue {
		iv, err := bigquery.ParseInterval(s)
		require.NoError(t, err)
		return iv
	}
	vals := func(v ...bigquery.Value) []bigquery.Value { return v }

	date := civil.Date{Year: 2024, Month: time.January, Day: 2}
	clock := civil.Time{Hour: 13, Minute: 14, Second: 15, Nanosecond: 123456000}
	dt := civil.DateTime{Date: date, Time: clock}
	ts := time.Date(2024, time.January, 2, 13, 14, 15, 123456000, time.UTC)

	testCases := []struct {
		name string
		f    *bigquery.FieldSchema
		v    bigquery.Value
		want sqldriver.Value
	}{
		{"null", fld(bigquery.IntegerFieldType), nil, nil},
		{"null_struct", structXY(), nil, nil},
		{"int64", fld(bigquery.IntegerFieldType), int64(math.MaxInt64), int64(math.MaxInt64)},
		{"float64", fld(bigquery.FloatFieldType), 1.5, 1.5},
		{"bool", fld(bigquery.BooleanFieldType), true, true},
		{"string", fld(bigquery.StringFieldType), "a", "a"},
		{"bytes", fld(bigquery.BytesFieldType), []byte{0, 1}, []byte{0, 1}},
		{"numeric_max", fld(bigquery.NumericFieldType), rat(maxNumeric), maxNumeric},
		{"numeric_100", fld(bigquery.NumericFieldType), rat("100"), "100"},
		{"numeric_zero", fld(bigquery.NumericFieldType), rat("0"), "0"},
		{"numeric_negative", fld(bigquery.NumericFieldType), rat("-0.000000001"), "-0.000000001"},
		{"bignumeric_max", fld(bigquery.BigNumericFieldType), rat(maxBig), maxBig},
		{"bignumeric_min", fld(bigquery.BigNumericFieldType), rat("-" + maxBig), "-" + maxBig},
		{"date", fld(bigquery.DateFieldType), date, time.Date(2024, time.January, 2, 0, 0, 0, 0, time.UTC)},
		{"time", fld(bigquery.TimeFieldType), clock, time.Date(1, time.January, 1, 13, 14, 15, 123456000, time.UTC)},
		{"datetime", fld(bigquery.DateTimeFieldType), dt, ts},
		{"timestamp", fld(bigquery.TimestampFieldType), ts, ts},
		{"json", fld(bigquery.JSONFieldType), `{"k":[1]}`, `{"k":[1]}`},
		{"geography", fld(bigquery.GeographyFieldType), "POINT(1 2)", "POINT(1 2)"},
		{"unknown_type", fld("FOO"), "bar", "bar"},

		{"interval", fld(bigquery.IntervalFieldType), interval("1-2 3 4:5:6"), "1-2 3 4:5:6"},
		{"interval_negative", fld(bigquery.IntervalFieldType), interval("-1-2 -3 -4:5:6"), "-1-2 -3 -4:5:6"},
		{
			"interval_negative_fraction", fld(bigquery.IntervalFieldType),
			interval("0-0 0 -1:0:0.5"), "0-0 0 -1:0:0.500",
		},
		// The client parses 0.000065s as 64999ns.
		{
			"interval_microseconds", fld(bigquery.IntervalFieldType),
			interval("0-0 0 0:0:0.000065"), "0-0 0 0:0:0.000065",
		},
		{
			"interval_negative_months", fld(bigquery.IntervalFieldType),
			&bigquery.IntervalValue{Months: -1}, "-0-1 0 0:0:0",
		},
		{
			"interval_negative_minutes", fld(bigquery.IntervalFieldType),
			&bigquery.IntervalValue{Minutes: -30}, "0-0 0 -0:30:0",
		},

		{
			"range_date_open_end", rangeOf(bigquery.DateFieldType),
			&bigquery.RangeValue{Start: civil.Date{Year: 2024, Month: time.January, Day: 1}},
			"[2024-01-01, UNBOUNDED)",
		},
		{
			"range_datetime", rangeOf(bigquery.DateTimeFieldType),
			&bigquery.RangeValue{End: dt}, "[UNBOUNDED, 2024-01-02 13:14:15.123456)",
		},
		{
			"range_timestamp", rangeOf(bigquery.TimestampFieldType),
			&bigquery.RangeValue{Start: ts, End: ts.Add(time.Hour).Truncate(time.Second)},
			"[2024-01-02 13:14:15.123456+00, 2024-01-02 14:14:15+00)",
		},

		{
			"array_range",
			func() *bigquery.FieldSchema {
				f := rangeOf(bigquery.DateFieldType)
				f.Repeated = true
				return f
			}(),
			vals(&bigquery.RangeValue{}),
			`["[UNBOUNDED, UNBOUNDED)"]`,
		},

		// Fractions of a second, as CAST(x AS STRING) writes them.
		{
			"interval_millis", fld(bigquery.IntervalFieldType),
			interval("0-0 0 0:0:0.5"), "0-0 0 0:0:0.500",
		},
		{
			"interval_micros_trailing_zeros", fld(bigquery.IntervalFieldType),
			interval("0-0 0 0:0:0.1234"), "0-0 0 0:0:0.123400",
		},
		{"interval_zero", fld(bigquery.IntervalFieldType), interval("0-0 0 0:0:0"), "0-0 0 0:0:0"},
		{
			"range_datetime_millis", rangeOf(bigquery.DateTimeFieldType),
			&bigquery.RangeValue{
				Start: civil.DateTime{Date: date, Time: civil.Time{Hour: 13, Minute: 14, Second: 15, Nanosecond: 500000000}},
			},
			"[2024-01-02 13:14:15.500, UNBOUNDED)",
		},
		{
			"range_timestamp_millis", rangeOf(bigquery.TimestampFieldType),
			&bigquery.RangeValue{Start: time.Date(2024, time.January, 2, 13, 14, 15, 500000000, time.UTC)},
			"[2024-01-02 13:14:15.500+00, UNBOUNDED)",
		},
		{
			"range_datetime_micros", rangeOf(bigquery.DateTimeFieldType),
			&bigquery.RangeValue{
				Start: civil.DateTime{Date: date, Time: civil.Time{Hour: 13, Minute: 14, Second: 15, Nanosecond: 123400000}},
			},
			"[2024-01-02 13:14:15.123400, UNBOUNDED)",
		},
		{
			"range_timestamp_micros", rangeOf(bigquery.TimestampFieldType),
			&bigquery.RangeValue{Start: time.Date(2024, time.January, 2, 13, 14, 15, 123400000, time.UTC)},
			"[2024-01-02 13:14:15.123400+00, UNBOUNDED)",
		},
		{
			"range_datetime_zero", rangeOf(bigquery.DateTimeFieldType),
			&bigquery.RangeValue{
				Start: civil.DateTime{Date: date, Time: civil.Time{}},
			},
			"[2024-01-02 00:00:00, UNBOUNDED)",
		},
		{
			"range_timestamp_zero", rangeOf(bigquery.TimestampFieldType),
			&bigquery.RangeValue{Start: time.Date(2024, time.January, 2, 0, 0, 0, 0, time.UTC)},
			"[2024-01-02 00:00:00+00, UNBOUNDED)",
		},

		{
			"array_struct_null",
			func() *bigquery.FieldSchema {
				f := structXY()
				f.Repeated = true
				return f
			}(),
			vals(nil, vals(int64(1), "a")),
			`[null, {"x": 1, "y": "a"}]`,
		},
		{"struct_nested_null", recordOf(named("s", structXY())), vals(nil), `{"s": null}`},
		{
			"struct_in_struct",
			recordOf(named("s", structXY())),
			vals(vals(int64(1), "a")),
			`{"s": {"x": 1, "y": "a"}}`,
		},
		{
			// The client returns an empty or NULL array as a typed nil slice.
			"struct_empty_and_null_arrays",
			recordOf(
				named("e", arr(bigquery.IntegerFieldType)),
				named("n", arr(bigquery.StringFieldType)),
			),
			vals([]bigquery.Value{}, []bigquery.Value(nil)),
			`{"e": [], "n": []}`,
		},
		{
			"array_json", arr(bigquery.JSONFieldType), vals(`{"k":[1]}`, `"s"`, `null`),
			`[{"k":[1]}, "s", null]`,
		},

		{"array", arr(bigquery.IntegerFieldType), vals(int64(1), int64(2)), "[1, 2]"},
		// The client returns an empty or NULL array as a nil slice.
		{"array_empty", arr(bigquery.IntegerFieldType), []bigquery.Value(nil), "[]"},
		{"struct", structXY(), vals(int64(1), `a"b`), `{"x": 1, "y": "a\"b"}`},
		{"struct_null_field", structXY(), vals(nil, "<a&b>"), `{"x": null, "y": "<a&b>"}`},
		{
			"array_struct_json",
			func() *bigquery.FieldSchema {
				f := recordOf(named("j", fld(bigquery.JSONFieldType)))
				f.Repeated = true
				return f
			}(),
			vals(vals(`{"k":[1]}`), vals(nil)),
			`[{"j": {"k":[1]}}, {"j": null}]`,
		},
		{
			"struct_scalars",
			recordOf(
				named("n", fld(bigquery.BigNumericFieldType)),
				named("f", arr(bigquery.FloatFieldType)),
				named("b", fld(bigquery.BytesFieldType)),
				named("d", fld(bigquery.DateFieldType)),
				named("t", fld(bigquery.TimeFieldType)),
				named("dt", fld(bigquery.DateTimeFieldType)),
				named("ts", fld(bigquery.TimestampFieldType)),
				named("iv", fld(bigquery.IntervalFieldType)),
			),
			vals(
				rat(maxBig),
				vals(1.5, math.NaN(), math.Inf(1), math.Inf(-1)),
				[]byte("hi"),
				date,
				clock,
				dt,
				ts,
				interval("0-1 0 0:0:0"),
			),
			`{"n": ` + maxBig + `, "f": [1.5, "NaN", "Infinity", "-Infinity"], "b": "aGk=", ` +
				`"d": "2024-01-02", "t": "13:14:15.123456", "dt": "2024-01-02T13:14:15.123456", ` +
				`"ts": "2024-01-02T13:14:15.123456Z", "iv": "0-1 0 0:0:0"}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := toDriverValue(tc.f, tc.v)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestToDriverValue_Errors(t *testing.T) {
	testCases := []struct {
		name string
		f    *bigquery.FieldSchema
		v    bigquery.Value
	}{
		{"unhandled_type", fld(bigquery.IntegerFieldType), struct{}{}},
		{"inexact_decimal", fld(bigquery.NumericFieldType), big.NewRat(1, 3)},
		{"array_not_slice", arr(bigquery.IntegerFieldType), int64(1)},
		{"struct_not_slice", structXY(), int64(1)},
		{"struct_field_count", structXY(), []bigquery.Value{int64(1)}},
		{"nested_unhandled_type", arr(bigquery.IntegerFieldType), []bigquery.Value{struct{}{}}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := toDriverValue(tc.f, tc.v)
			require.Error(t, err)
			require.True(t, strings.HasPrefix(err.Error(), "bigquery: column {c}: "), err.Error())
		})
	}
}
