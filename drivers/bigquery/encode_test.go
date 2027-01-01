package bigquery

import (
	"math"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
)

func TestDestColNames(t *testing.T) {
	testCases := []struct{ in, want []string }{
		{[]string{"a", "B c", "é"}, []string{"a", "B c", "é"}},
		{[]string{"Price ($)"}, []string{"Price ___"}},
		{[]string{"Price ($)", "Price (€)"}, []string{"Price ___", "Price ____1"}},
		{[]string{"id", "ID"}, []string{"id", "ID_1"}}, // BigQuery ignores case.
		{[]string{"É", "é"}, []string{"É", "é_1"}},     // Not only for ASCII.
		{[]string{"Σ", "ς"}, []string{"Σ", "ς_1"}},
		{[]string{"aǃ28"}, []string{"aǃ28"}},
		{[]string{"ǃǃx"}, []string{"__x"}},                 // Never store the alias marker.
		{[]string{"ǃǃǃǃx"}, []string{"__ǃǃx"}},             // Only at the start is it a marker.
		{[]string{"a.b", "A_b"}, []string{"a_b_1", "A_b"}}, // Legal names win. Case is ignored.
		{[]string{"a.b", "a_b_1", "a_b"}, []string{"a_b_2", "a_b_1", "a_b"}},
		{[]string{"id", "ID", "Id_1"}, []string{"id", "ID_2", "Id_1"}},
		{[]string{"events_*", "example.com:proj"}, []string{"events__", "example_com:proj"}},
		{[]string{"a\xffb"}, []string{"a_b"}},
		{[]string{""}, []string{"_"}},
		{[]string{}, []string{}},
	}

	for _, tc := range testCases {
		t.Run(strings.Join(tc.in, ","), func(t *testing.T) {
			require.Equal(t, tc.want, destColNames(tc.in))
		})
	}
}

// createdSchema returns the schema of a table that sq creates for names, all of
// them text.
func createdSchema(names ...string) bigquery.Schema {
	schema := make(bigquery.Schema, len(names))
	for i, stored := range destColNames(names) {
		schema[i] = &bigquery.FieldSchema{Name: stored, Type: bigquery.StringFieldType}
		if stored != names[i] {
			schema[i].Description = names[i]
		}
	}
	return schema
}

func TestResolveDestCols(t *testing.T) {
	prices := createdSchema("Price ($)", "Price (€)", "Qty")

	undescribed := createdSchema("Price ($)", "Price (€)", "Qty")
	for _, f := range undescribed {
		f.Description = ""
	}
	described := func(name, desc string) *bigquery.FieldSchema {
		return &bigquery.FieldSchema{Name: name, Description: desc, Type: bigquery.StringFieldType}
	}

	testCases := []struct {
		name    string
		schema  bigquery.Schema
		in      []string
		want    []string
		wantErr string
	}{
		{
			name: "same", schema: prices,
			in: []string{"Price ($)", "Price (€)", "Qty"}, want: []string{"Price ___", "Price ____1", "Qty"},
		},
		{
			name: "reordered", schema: prices,
			in: []string{"Price (€)", "Price ($)"}, want: []string{"Price ____1", "Price ___"},
		},
		{name: "subset", schema: prices, in: []string{"Price (€)"}, want: []string{"Price ____1"}},
		{
			name: "other header", schema: prices, in: []string{"Price (£)"},
			wantErr: "bigquery: no column matches {Price (£)}",
		},
		{name: "case", schema: prices, in: []string{"price ___"}, want: []string{"Price ___"}},
		{
			name: "ambiguous", schema: undescribed, in: []string{"Price ($)"},
			wantErr: "bigquery: {Price ($)} matches more than one column: {Price ___}, {Price ____1}",
		},
		{
			name: "plain column", schema: bigquery.Schema{described("Price ___", "")},
			in: []string{"Price ($)"}, want: []string{"Price ___"},
		},
		{
			name: "plain column with a comment", schema: bigquery.Schema{described("price ___", "In dollars")},
			in: []string{"Price ($)"}, want: []string{"price ___"},
		},
		{
			name: "sibling with another header", in: []string{"Price ($)"}, want: []string{"Price ___"},
			schema: bigquery.Schema{described("Price ___", ""), described("Price ____1", "Price (€)")},
		},
		{
			name: "only a suffixed column", schema: bigquery.Schema{described("Price ____1", "")},
			in: []string{"Price ($)"}, wantErr: "bigquery: no column matches {Price ($)}",
		},
		{
			name: "one column twice", schema: prices, in: []string{"Qty", "qty"},
			wantErr: "bigquery: {Qty} and {qty} both match column {Qty}",
		},
		{
			name: "written description", schema: bigquery.Schema{described("y", "x")},
			in: []string{"x"}, wantErr: "bigquery: no column matches {x}",
		},
		{
			name: "none", schema: prices, in: []string{"Qty", "nope"},
			wantErr: "bigquery: no column matches {nope}",
		},
		{
			name: "differ in case", schema: createdSchema("id", "ID"),
			in: []string{"ID", "id"}, want: []string{"ID_1", "id"},
		},
		{
			name: "empty name", schema: createdSchema("", "a"),
			in: []string{"a", ""}, want: []string{"a", "_"},
		},
		{
			name: "marker", schema: createdSchema("ǃǃx"), in: []string{"ǃǃx"}, want: []string{"__x"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cols, err := resolveDestCols(tc.schema, tc.in)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			got := make([]string, len(cols))
			for i, f := range cols {
				got[i] = f.Name
				require.Contains(t, tc.schema, f)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// encodeOne returns the JSON of v, encoded as the only value of a row for f.
func encodeOne(t *testing.T, f *bigquery.FieldSchema, v any) (string, error) {
	t.Helper()
	enc, err := newRowEncoder([]*bigquery.FieldSchema{f})
	require.NoError(t, err)
	line, err := enc.append(nil, []any{v})
	if err != nil {
		require.Empty(t, line)
		return "", err
	}
	s, ok := strings.CutPrefix(string(line), `{"c":`)
	require.True(t, ok, string(line))
	s, ok = strings.CutSuffix(s, "}\n")
	require.True(t, ok, string(line))
	require.NotContains(t, s, "\n")
	return s, nil
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestRowEncoder(t *testing.T) {
	const (
		tInt      = bigquery.IntegerFieldType
		tFloat    = bigquery.FloatFieldType
		tNumeric  = bigquery.NumericFieldType
		tBigNum   = bigquery.BigNumericFieldType
		tBool     = bigquery.BooleanFieldType
		tString   = bigquery.StringFieldType
		tBytes    = bigquery.BytesFieldType
		tDate     = bigquery.DateFieldType
		tTime     = bigquery.TimeFieldType
		tDatetime = bigquery.DateTimeFieldType
		tTimestmp = bigquery.TimestampFieldType
		tJSON     = bigquery.JSONFieldType
		tInterval = bigquery.IntervalFieldType
		tGeo      = bigquery.GeographyFieldType
	)

	sized := func(typ bigquery.FieldType, precision, scale int64) *bigquery.FieldSchema {
		f := fld(typ)
		f.Precision, f.Scale = precision, scale
		return f
	}
	numeric52 := sized(tNumeric, 5, 2)
	numeric52Array := sized(tNumeric, 5, 2)
	numeric52Array.Repeated = true
	named := func(name string, f *bigquery.FieldSchema) *bigquery.FieldSchema {
		f.Name = name
		return f
	}
	record := recordOf(named("x", sized(tNumeric, 5, 2)), named("y", arr(tFloat)), named("j", fld(tJSON)))

	zone := time.FixedZone("", 5*60*60)
	east, west := time.FixedZone("", 9*60*60), time.FixedZone("", -5*60*60)
	midnight := time.Date(2024, 1, 1, 0, 0, 0, 0, zone)
	fine := time.Date(2024, 1, 1, 12, 30, 0, 123456789, time.UTC)
	nines, threes := strings.Repeat("9", 40), strings.Repeat("3", 40)

	testCases := []struct {
		f       *bigquery.FieldSchema
		v       any
		want    string
		wantErr string // Part of the error, after the column and type.
	}{
		{f: fld(tInt), v: int64(math.MaxInt64), want: `"9223372036854775807"`},
		{f: fld(tInt), v: int64(math.MinInt64), want: `"-9223372036854775808"`},
		{f: fld(tInt), v: 5.0, want: `"5"`},
		{f: fld(tInt), v: float64(1 << 60), want: `"1152921504606846976"`}, // Not its shortest text.
		{f: fld(tInt), v: -float64(1 << 63), want: `"-9223372036854775808"`},
		{f: fld(tInt), v: float64(1 << 63), wantErr: "doesn't fit"},
		{f: fld(tInt), v: dec("5.00"), want: `"5"`},
		{f: fld(tInt), v: "42", want: `"42"`},
		{f: fld(tInt), v: 1.5, wantErr: "value {1.5} doesn't fit"},
		{f: fld(tInt), v: dec("9223372036854775808"), wantErr: "value {9223372036854775808} doesn't fit"},
		{f: fld(tInt), v: "abc", wantErr: "invalid number {abc}"},
		{f: fld(tInt), v: math.NaN(), wantErr: "value {NaN} doesn't fit"},
		{f: fld(tInt), v: true, wantErr: "unsupported value type {bool}"},
		{f: fld(tInt), v: fine, wantErr: "unsupported value type {time.Time}"},

		{f: fld(tFloat), v: 1.5, want: `1.5`},
		{f: fld(tFloat), v: math.NaN(), want: `"NaN"`},
		{f: fld(tFloat), v: math.Inf(1), want: `"Infinity"`},
		{f: fld(tFloat), v: math.Inf(-1), want: `"-Infinity"`},
		{f: fld(tFloat), v: math.MaxFloat64, want: `1.7976931348623157e+308`},
		{f: fld(tFloat), v: int64(7), want: `7`},
		{f: fld(tFloat), v: int64(1) << 60, want: `1152921504606847000`}, // The same FLOAT64.
		// Any other number is stored as the nearest FLOAT64.
		{f: fld(tFloat), v: dec("4.2006673312974044"), want: `4.200667331297405`},
		{f: fld(tFloat), v: dec("66.666666666666667"), want: `66.66666666666667`},
		{f: fld(tFloat), v: "66.666666666666667", want: `66.66666666666667`},
		{f: fld(tFloat), v: int64(1)<<53 + 1, want: `9007199254740992`},
		{f: fld(tFloat), v: dec("0.10"), want: `0.1`},
		{f: fld(tFloat), v: "NaN", want: `"NaN"`},
		{f: fld(tFloat), v: "Infinity", want: `"Infinity"`},
		{f: fld(tFloat), v: "-Infinity", want: `"-Infinity"`},
		{f: fld(tNumeric), v: "NaN", wantErr: "invalid number {NaN}"},
		{f: fld(tFloat), v: "1e400", wantErr: "doesn't fit FLOAT64"}, // It would be infinite.
		{f: fld(tFloat), v: dec("-1e400"), wantErr: "doesn't fit FLOAT64"},

		{f: numeric52, v: dec("1.23"), want: `"1.23"`},
		{f: numeric52, v: dec("1.230"), want: `"1.230"`}, // Trailing zeros aren't a loss.
		{f: numeric52, v: dec("-999.99"), want: `"-999.99"`},
		{f: numeric52, v: dec("0"), want: `"0"`},
		{f: numeric52, v: dec("1.234"), wantErr: "value {1.234} doesn't fit"},
		{f: numeric52, v: dec("999.995"), wantErr: "value {999.995} doesn't fit"},
		{f: numeric52, v: dec("1234"), wantErr: "value {1234} doesn't fit"},
		{f: numeric52, v: dec("1e3"), wantErr: "value {1000} doesn't fit"},
		{f: numeric52, v: "1.234", wantErr: "value {1.234} doesn't fit"},
		{f: numeric52, v: 1.234, wantErr: "value {1.234} doesn't fit"},
		{f: numeric52, v: math.Inf(1), wantErr: "value {+Inf} doesn't fit"},
		{f: sized(tNumeric, 2, 2), v: dec("0"), want: `"0"`},
		{f: sized(tNumeric, 2, 2), v: dec("0.05"), want: `"0.05"`},
		{f: sized(tNumeric, 3, 0), v: dec("0.1"), wantErr: "value {0.1} doesn't fit"},
		{f: fld(tNumeric), v: dec("0.1234567891"), wantErr: "value {0.1234567891} doesn't fit"},
		{f: fld(tNumeric), v: dec(nines[:29] + "." + nines[:9]), want: `"` + nines[:29] + "." + nines[:9] + `"`},
		{f: fld(tNumeric), v: dec(nines[:30]), wantErr: "doesn't fit"},
		{f: fld(tNumeric), v: int64(12), want: `"12"`},
		{f: fld(tNumeric), v: 0.1, want: `"0.1"`},

		{f: fld(tBigNum), v: dec(nines[:38] + "." + nines[:38]), want: `"` + nines[:38] + "." + nines[:38] + `"`},
		{f: fld(tBigNum), v: dec("0." + nines[:39]), wantErr: "doesn't fit"},
		{f: fld(tBigNum), v: dec("-5" + threes[:38]), want: `"-5` + threes[:38] + `"`}, // 39 digits.
		{f: fld(tBigNum), v: dec("6" + threes[:38]), wantErr: "doesn't fit"},
		{f: sized(tBigNum, 40, 2), v: dec(nines[:38] + ".99"), want: `"` + nines[:38] + `.99"`},
		{f: sized(tBigNum, 40, 2), v: dec("0.001"), wantErr: "value {0.001} doesn't fit"},

		{f: fld(tBool), v: true, want: `true`},
		{f: fld(tBool), v: "false", want: `false`},
		{f: fld(tBool), v: "maybe", wantErr: "maybe"},
		{f: fld(tBool), v: int64(0), want: `false`}, // As SQLite stores a flag.
		{f: fld(tBool), v: int64(1), want: `true`},
		{f: fld(tBool), v: int64(2), wantErr: "value {2} isn't 0 or 1"},

		{f: fld(tString), v: nil, want: `null`},
		{f: fld(tString), v: "", want: `""`},
		{f: fld(tString), v: "a\"\\\n\x00<é>", want: `"a\"\\\n\u0000<é>"`},
		{f: fld(tString), v: []byte("ab"), want: `"ab"`},
		{f: fld(tString), v: []byte(nil), want: `null`},
		{f: fld(tString), v: dec("1.50"), want: `"1.5"`},
		{f: fld(tString), v: 1234567.5, want: `"1234567.5"`},
		{f: fld(tString), v: midnight, want: `"2024-01-01T00:00:00+05:00"`},
		{f: fld(tString), v: "a\xffb", wantErr: "invalid UTF-8"},
		{f: fld(tString), v: []byte("a\xffb"), wantErr: "invalid UTF-8"},

		{f: fld(tBytes), v: []byte{0xff, 0, 1}, want: `"/wAB"`},
		{f: fld(tBytes), v: []byte{}, want: `""`},
		{f: fld(tBytes), v: []byte(nil), want: `null`},
		{f: fld(tBytes), v: "a\xff", want: `"Yf8="`},
		{f: fld(tBytes), v: int64(1234), wantErr: "unsupported value type {int64}"},

		{f: fld(tDate), v: midnight, want: `"2024-01-01"`},
		{f: fld(tDate), v: "2024-01-01", want: `"2024-01-01"`},
		{f: fld(tDate), v: fine, wantErr: "value {2024-01-01T12:30:00.123456789Z} has a time of day"},
		{f: fld(tDate), v: midnight.AddDate(8000, 0, 0), wantErr: "is out of range"},
		{f: fld(tDate), v: int64(20240101), wantErr: "unsupported value type {int64}"},
		{f: fld(tTime), v: fine, want: `"12:30:00.123456"`},
		{f: fld(tTime), v: time.Date(0, 1, 1, 4, 5, 6, 0, time.UTC), want: `"04:05:06"`},
		{f: fld(tTime), v: "12:30:00.123456789", want: `"12:30:00.123456"`},
		{f: fld(tTime), v: "12:30:00.5", want: `"12:30:00.5"`},
		{f: fld(tTime), v: "12:30:60", wantErr: "value {12:30:60} has a leap second"},
		{f: fld(tDate), v: time.Date(2024, 1, 2, 0, 0, 0, 0, east), want: `"2024-01-02"`}, // Its own date.
		{f: fld(tTime), v: time.Date(2024, 1, 2, 8, 30, 0, 0, east), want: `"08:30:00"`},  // Its own clock.
		// A DATETIME is in UTC, which can be another day.
		{f: fld(tDatetime), v: time.Date(2024, 1, 2, 8, 30, 0, 0, east), want: `"2024-01-01 23:30:00"`},
		{f: fld(tDatetime), v: time.Date(2024, 1, 1, 22, 30, 0, 0, west), want: `"2024-01-02 03:30:00"`},
		{f: fld(tDatetime), v: time.Date(9999, 12, 31, 22, 0, 0, 0, west), wantErr: "is out of range"},
		{f: fld(tDatetime), v: time.Date(1, 1, 1, 8, 0, 0, 0, east), wantErr: "is out of range"},
		{f: fld(tDatetime), v: time.Date(0, 12, 31, 22, 0, 0, 0, west), want: `"0001-01-01 03:00:00"`},
		{f: fld(tDatetime), v: fine, want: `"2024-01-01 12:30:00.123456"`},
		{f: fld(tDatetime), v: time.Time{}.AddDate(-1, 0, 0), wantErr: "is out of range"},
		{f: fld(tTimestmp), v: midnight, want: `"2023-12-31 19:00:00Z"`},
		{f: fld(tTimestmp), v: fine, want: `"2024-01-01 12:30:00.123456Z"`},
		{f: fld(tTimestmp), v: time.Date(1, 1, 1, 0, 0, 0, 0, zone), wantErr: "is out of range"}, // In UTC.
		{f: fld(tTimestmp), v: "2024-01-01 12:30:00+05:00", want: `"2024-01-01 12:30:00+05:00"`},
		{f: fld(tTimestmp), v: "20240101", wantErr: "invalid TIMESTAMP value {20240101}"}, // Not seconds since 1970.
		{f: arr(tTimestmp), v: "[20240101]", wantErr: "invalid TIMESTAMP value {20240101}"},

		{f: fld(tJSON), v: `{"a":1}`, want: `{"a":1}`},
		{f: fld(tJSON), v: "{\n  \"a\": [1,\r\n\t2],\n  \"b\": \"<x>  y\"\n}\n", want: `{"a":[1,2],"b":"<x>  y"}`},
		{f: fld(tJSON), v: `"abc"`, want: `"abc"`},
		{f: fld(tJSON), v: `null`, want: `null`}, // JSON's own null.
		{f: fld(tJSON), v: int64(5), want: `5`},
		{f: fld(tJSON), v: true, want: `true`},
		{f: fld(tJSON), v: `[18446744073709551615, 0.1, 1.0]`, want: `[18446744073709551615,0.1,1.0]`},
		{f: fld(tJSON), v: `not json`, wantErr: "invalid JSON"},
		{f: fld(tJSON), v: `{"a":1} x`, wantErr: "invalid JSON"},
		{f: fld(tJSON), v: "\"a\xff\"", wantErr: "invalid UTF-8"},
		{f: fld(tJSON), v: midnight, wantErr: "invalid JSON"},
		// BigQuery would round these.
		{f: fld(tJSON), v: `{"a":[0.12345678901234567890]}`, wantErr: "value {0.12345678901234567890} doesn't fit"},
		{f: fld(tJSON), v: `66.666666666666667`, wantErr: "value {66.666666666666667} doesn't fit"},
		{f: fld(tJSON), v: `18446744073709551617`, wantErr: "value {18446744073709551617} doesn't fit"},

		{f: arr(tInt), v: "[1,\n 9223372036854775807]", want: `[1,9223372036854775807]`},
		{f: arr(tInt), v: nil, want: `null`},
		{f: arr(tFloat), v: `["NaN", "-Infinity", 1.5]`, want: `["NaN","-Infinity",1.5]`},
		{f: arr(tFloat), v: `[4.2006673312974044, "66.666666666666667"]`, want: `[4.2006673312974044,"66.666666666666667"]`},
		{f: arr(tFloat), v: `[1e400]`, wantErr: "value {1e400} doesn't fit FLOAT64"},
		{f: numeric52Array, v: `[1.23, "4.5", null]`, want: `[1.23,"4.5",null]`},
		{f: numeric52Array, v: `[1.23, 1.234]`, wantErr: "value {1.234} doesn't fit NUMERIC(5,2)"},
		{f: record, v: "{\n\"x\": 1.23,\n\"y\": [1, 2]\n}", want: `{"x":1.23,"y":[1,2]}`},
		{f: record, v: `{"X": 1.234}`, wantErr: "value {1.234} doesn't fit NUMERIC(5,2)"},
		{f: record, v: `{"y": [66.666666666666667]}`, want: `{"y":[66.666666666666667]}`},
		{f: record, v: `{"y": [-1e400]}`, wantErr: "value {-1e400} doesn't fit FLOAT64"},
		{f: record, v: `{"j": {"a": 1e400}}`, wantErr: "value {1e400} doesn't fit JSON"},
		{f: record, v: `{`, wantErr: "invalid JSON"},

		{f: fld(tInterval), v: "1-2 3 4:5:6.789", want: `"P1Y2M3DT4H5M6.789S"`},
		{f: fld(tInterval), v: "-0-1 3 -0:30:0", want: `"P-1M3DT-30M"`}, // Each part keeps its sign.
		{f: fld(tInterval), v: "-1-2 -3 -4:5:6.789", want: `"P-1Y-2M-3DT-4H-5M-6.789S"`},
		{f: fld(tInterval), v: "0-0 0 -0:0:0.500", want: `"PT-0.5S"`},
		{f: fld(tInterval), v: "0-0 0 0:0:0.123456789", want: `"PT0.123456789S"`},
		{f: fld(tInterval), v: "0-0 0 0:0:0", want: `"PT0S"`},
		{f: fld(tInterval), v: "0-0 5 0:0:0", want: `"P5D"`},
		{f: fld(tInterval), v: "1 day", wantErr: "invalid INTERVAL value {1 day}"},

		{f: fld(tGeo), v: "POINT(1 2)", want: `"POINT(1 2)"`},
	}

	for _, tc := range testCases {
		name := typeName(tc.f) + " " + shorten(tc.v)
		t.Run(name, func(t *testing.T) {
			got, err := encodeOne(t, tc.f, tc.v)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, "bigquery: column {c} of type "+typeName(tc.f)+": ")
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// shorten returns the text of v for the name of a test.
func shorten(v any) string {
	s, err := textOf(v)
	if err != nil || len(s) > 40 {
		return "value"
	}
	return s
}

func TestRowEncoder_Row(t *testing.T) {
	names := []string{"id", "Price ___ <b>", "j", "k"}
	cols := []*bigquery.FieldSchema{
		fld(bigquery.IntegerFieldType), fld(bigquery.StringFieldType),
		fld(bigquery.JSONFieldType), fld(bigquery.JSONFieldType),
	}
	for i, name := range names {
		cols[i].Name = name
	}
	enc, err := newRowEncoder(cols)
	require.NoError(t, err)

	// Rows accumulate in one buffer.
	buf, err := enc.append(nil, []any{int64(1), "x", `{"a": 1}`, "2"})
	require.NoError(t, err)
	want := `{"id":"1","Price ___ <b>":"x","j":{"a":1},"k":2}` + "\n"
	require.Equal(t, want, string(buf))

	// BigQuery would store an explicit null in a JSON column as JSON's null, and
	// so a NULL has no key.
	buf, err = enc.append(buf, []any{nil, nil, nil, "2"})
	require.NoError(t, err)
	want += `{"id":null,"Price ___ <b>":null,"k":2}` + "\n"
	require.Equal(t, want, string(buf))

	// A bad row adds nothing.
	buf, err = enc.append(buf, []any{int64(1), "x", "not json", nil})
	require.ErrorContains(t, err, "column {j}")
	require.Equal(t, want, string(buf))
	buf, err = enc.append(buf, []any{int64(1)})
	require.EqualError(t, err, "bigquery: row has 1 values for 4 columns")
	require.Equal(t, want, string(buf))

	enc, err = newRowEncoder(cols[2:3])
	require.NoError(t, err)
	buf, err = enc.append(nil, []any{nil})
	require.NoError(t, err)
	require.Equal(t, "{}\n", string(buf))
}

func TestNewRowEncoder_Unavailable(t *testing.T) {
	rng := fld(bigquery.RangeFieldType)
	rng.RangeElementType = &bigquery.RangeElementType{Type: bigquery.DateFieldType}
	rngArray := *rng
	rngArray.Repeated = true

	for _, f := range []*bigquery.FieldSchema{rng, &rngArray, recordOf(recordOf(rng)), fld("NEW_TYPE")} {
		t.Run(typeName(f), func(t *testing.T) {
			_, err := newRowEncoder([]*bigquery.FieldSchema{fld(bigquery.StringFieldType), f})
			var fe *driver.FeatureUnavailableError
			require.ErrorAs(t, err, &fe)
			require.ErrorContains(t, err, "{c}")
			require.ErrorContains(t, err, typeName(f))
		})
	}
}
