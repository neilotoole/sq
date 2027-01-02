package kind_test

import (
	stdj "encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/uuidz"
	"github.com/neilotoole/sq/testh/tu"
)

func TestAll(t *testing.T) {
	kinds := kind.All()
	require.Equal(t, kind.Unknown, kinds[0])
	for i, k := range kinds {
		require.Equal(t, kind.Kind(i), k)
	}
	kinds[0] = kind.Text
	require.Equal(t, kind.Unknown, kind.All()[0])
}

func TestKind(t *testing.T) {
	testCases := map[kind.Kind]string{
		kind.Unknown:  "unknown",
		kind.Null:     "null",
		kind.Text:     "text",
		kind.Int:      "int",
		kind.Float:    "float",
		kind.Decimal:  "decimal",
		kind.Bool:     "bool",
		kind.Datetime: "datetime",
		kind.Date:     "date",
		kind.Time:     "time",
		kind.Bytes:    "bytes",
		kind.UUID:     "uuid",
	}

	for knd, testText := range testCases {
		t.Run(knd.String(), func(t *testing.T) {
			gotBytes, err := knd.MarshalText()
			require.NoError(t, err)
			require.Equal(t, testText, string(gotBytes))

			gotString := knd.String()
			require.Equal(t, testText, gotString)

			gotJSON, err := knd.MarshalJSON()
			require.NoError(t, err)
			require.Equal(t, `"`+testText+`"`, string(gotJSON))

			var dt2 kind.Kind
			require.NoError(t, dt2.UnmarshalText([]byte(testText)))
			require.True(t, knd == dt2)
		})
	}

	var uk kind.Kind
	require.NoError(t, uk.UnmarshalText([]byte("UUID")))
	require.Equal(t, kind.UUID, uk)

	d := kind.Kind(666)
	bytes, err := d.MarshalText()
	require.Error(t, err)
	require.Nil(t, bytes)

	bytes, err = d.MarshalJSON()
	require.Error(t, err)
	require.Nil(t, bytes)

	d = kind.Bytes // pick any valid type
	require.Error(t, d.UnmarshalText([]byte("invalid_text")))
	require.Equal(t, kind.Bytes, d, "d should not be mutated on UnmarshalText err")
}

const (
	fixtTime1           = "00:00:00"
	fixtTime2           = "08:30:05"
	fixtTime3           = "15:30"
	fixtTime4           = "7:15PM"
	fixtTime5           = "7:15 PM"
	fixtTime6           = "7:15pm"
	fixtTime7           = "7:15 pm"
	fixtDate1           = "1970-01-01"
	fixtDate2           = "1989-11-09"
	fixtDate3           = "02 Jan 2006"
	fixtDate4           = "2006/01/02"
	fixtDate5           = "01-02-2006"
	fixtDate6           = "02-Jan-2006"
	fixtDate7           = "Jan 2, 2006"
	fixtDate8           = "Jan 20, 2006"
	fixtDateExcelLong   = "Wednesday, March 1, 2023"
	fixtDatetime1       = "1970-01-01T00:00:00Z" // RFC3339Nano
	fixtDatetime2       = "1989-11-09T00:00:00Z"
	fixtDatetimeAnsic   = "Mon Jan 2 15:04:05 2006"
	fixtDatetimeUnix    = "Mon Jan 2 15:04:05 MST 2006"
	fixtDatetimeRFC3339 = "2002-10-02T10:00:00-05:00"
	// fixtDatetimeMicro is space-separated with fractional seconds. The detector
	// matches it via the existing DateHourMinuteSecond layout
	// ("2006-01-02 15:04:05"): Go's time.Parse accepts a trailing fractional
	// second even when the layout omits one, so no dedicated fractional layout
	// is needed. Adding an optional-fractional layout to datetimeFormats would
	// also break TestDetectKindDatetime's per-layout round-trip.
	fixtDatetimeMicro = "2024-01-15 12:34:56.123456"

	fixtUUIDLower1 = "01234567-89ab-cdef-0123-456789abcdef"
	fixtUUIDLower2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	// fixtUUIDUpper is uppercase, and its hex digits differ from each other,
	// so a munge func that doesn't lowercase every digit is caught.
	fixtUUIDUpper  = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
	fixtUUIDMixed  = "f47Ac10b-58cC-4372-a567-0E02b2c3D479"
	fixtUUIDBraced = "{01234567-89ab-cdef-0123-456789abcdef}"
	fixtUUIDHex32  = "0123456789abcdef0123456789abcdef"
)

// TestDetector_DecimalRange checks the boundaries of DECIMAL(38,9).
func TestDetector_DecimalRange(t *testing.T) {
	const large = "12345678901234567890123456789"
	for _, tc := range []struct {
		values []any
		want   kind.Kind
	}{
		{[]any{"-00" + large + ".12345678900"}, kind.Decimal},
		{[]any{large + "1"}, kind.Text},
		{[]any{large + ".1234567891"}, kind.Text},
		{[]any{large, "1e3"}, kind.Text},
		{[]any{"1e3", large}, kind.Text},
		{[]any{large, 0.123456789}, kind.Decimal},
		{[]any{large, float32(0.1)}, kind.Decimal},
		{[]any{float32(1e30), large}, kind.Text},
		{[]any{large, 0.1234567891}, kind.Text},
		{[]any{0.1234567891, large}, kind.Text},
		{[]any{"0.1234567891"}, kind.Float},
	} {
		d := kind.NewDetectorWithDecimal(kind.DecimalRange{IntegerDigits: 29, FractionalDigits: 9})
		for _, v := range tc.values {
			d.Sample(v)
		}
		got, _, err := d.Detect()
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%v", tc.values)
	}
}

// TestDecimalRange_Holds checks the range of SQLite, which stores a decimal as an
// int64 or a float64, and compares the two exactly.
func TestDecimalRange_Holds(t *testing.T) {
	for s, want := range map[string]bool{
		"0.1":                  true,
		"123456789012.345":     true,
		"1.23456789012345678":  false,
		"9007199254740993":     true,
		"9007199254740993.5":   false,
		"9223372036854775807":  true,
		"9223372036854775808":  false,
		"9223372036854776000":  true,
		"-9223372036854775808": true,
		"-9223372036854776000": false, // As a float64, it equals the int64 above.
	} {
		require.Equal(t, want, kind.DecimalRange{}.Holds(s), s)
	}
}

func TestDetector_BindAsExponent(t *testing.T) {
	r := kind.DecimalRange{IntegerDigits: 126, FractionalDigits: 130, SignificantDigits: 38, BindAsExponent: true}
	for _, tc := range []struct {
		input any
		kind  kind.Kind
		want  string
	}{
		{1.5, kind.Float, "15E-1"},
		{float32(0.1), kind.Float, "1E-1"},
		{"-1.25e-200", kind.Float, "-125E-202"},
		{1.25e200, kind.Float, "125E198"},
		{"12345678901234567890.123456789012345678", kind.Decimal, "12345678901234567890123456789012345678E-18"},
	} {
		d := kind.NewDetectorWithDecimal(r)
		d.Sample(tc.input)
		k, fn, err := d.Detect()
		require.NoError(t, err)
		require.Equal(t, tc.kind, k)
		require.NotNil(t, fn)
		got, err := fn(tc.input)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
		for _, blank := range []any{nil, ""} {
			got, err = fn(blank)
			require.NoError(t, err)
			require.Equal(t, blank, got)
		}
	}
}

func TestDetector(t *testing.T) {
	testCases := []struct {
		in        []any
		want      kind.Kind
		wantMunge bool
		wantErr   bool
	}{
		{in: nil, want: kind.Null},
		{in: []any{}, want: kind.Null},
		{in: []any{""}, want: kind.Text},
		{in: []any{nil}, want: kind.Null},
		{in: []any{nil, ""}, want: kind.Text},
		{in: []any{int(1), int8(8), int16(16), int32(32), int64(64)}, want: kind.Int},
		{in: []any{1, "2", "3"}, want: kind.Int},
		{in: []any{"99999999999999999999999999999999999999999999999999999999"}, want: kind.Text},
		{in: []any{"99999999999999999999999999999999999999999999999999999999xxx"}, want: kind.Text},
		{in: []any{1, "2", stdj.Number("1000")}, want: kind.Decimal},
		{in: []any{1.0, "2.0"}, want: kind.Decimal},
		{in: []any{1, float64(2.0), float32(7.7), int32(3)}, want: kind.Float},
		// Integers outside the exact range of float64 rule out Float.
		{in: []any{int64(1 << 53), 1.5}, want: kind.Float},
		{in: []any{int64(1<<53 + 1), 1.5}, want: kind.Decimal},
		{in: []any{1.5, int64(-1<<53 - 1)}, want: kind.Decimal},
		{in: []any{int64(1<<63 - 1), 1.5}, want: kind.Decimal},
		{in: []any{int64(-1 << 53), 1.5}, want: kind.Float},
		{in: []any{int64(-1 << 63), 1.5}, want: kind.Decimal},
		{in: []any{int64(1 << 62), 1.5}, want: kind.Decimal},
		{in: []any{"1e3", "9007199254740993"}, want: kind.Text},
		{in: []any{nil, nil, nil}, want: kind.Null},
		{in: []any{"1.0", "2.0", "3.0", "4", nil, int64(6)}, want: kind.Decimal},
		{in: []any{decimal.New(100, -2)}, want: kind.Decimal},
		{in: []any{decimal.New(100, -2), int64(3), float64(1.3)}, want: kind.Decimal},
		{in: []any{true, false, nil, "true", "false", "yes", "no", ""}, want: kind.Bool, wantMunge: true},
		{in: []any{"yes", "no", "on", "OFF"}, want: kind.Bool, wantMunge: true},
		{in: []any{"0", "1"}, want: kind.Int},
		{in: []any{"0", "1.0"}, want: kind.Decimal},
		{in: []any{"1.e+0"}, want: kind.Float},
		// The number parsers accept these, but a column of a number kind
		// couldn't be read back.
		{in: []any{"1.5", "Inf"}, want: kind.Text},
		{in: []any{"1.5e3", "-inf"}, want: kind.Text},
		{in: []any{"1", "+Infinity"}, want: kind.Text},
		{in: []any{"1.5", "NaN"}, want: kind.Text},
		{in: []any{"1", "1p2"}, want: kind.Text},
		{in: []any{"1.5", "0x1p2"}, want: kind.Text},
		{in: []any{"1.5e3", "0x1p-2"}, want: kind.Text},
		{in: []any{"1e3", "1_000e2"}, want: kind.Text},
		{in: []any{"1_000"}, want: kind.Text},
		// The plain forms that SQLite stores as numbers.
		{in: []any{"+3", "-4"}, want: kind.Int},
		{in: []any{".5", "5."}, want: kind.Decimal},
		{in: []any{"1E5", "2.5e-3"}, want: kind.Float},
		{in: []any{"1", " 2"}, want: kind.Text},
		{in: []any{"1", "1e"}, want: kind.Text},
		{in: []any{"0.1234567890123456789"}, want: kind.Text},
		{in: []any{"0.1000000000000000000"}, want: kind.Decimal},
		{in: []any{"0.1234567890123456"}, want: kind.Decimal},
		{in: []any{"1.5e3", "0.1234567890123456789"}, want: kind.Text},
		{in: []any{"1.500000000000000000e-3"}, want: kind.Float},
		{in: []any{"9007199254740993.0"}, want: kind.Text},
		{in: []any{"1000000000000000100.0"}, want: kind.Text},
		{in: []any{"1e-400"}, want: kind.Text},
		{in: []any{"0e-400"}, want: kind.Float},
		// SQLite stores a number beyond the range of a float64 as infinity.
		{in: []any{"1", strings.Repeat("9", 309)}, want: kind.Text},
		{in: []any{"1.5", "-" + strings.Repeat("9", 309) + ".5"}, want: kind.Text},
		{in: []any{"1", strings.Repeat("9", 308)}, want: kind.Text},
		{in: []any{"0", "1.e+0"}, want: kind.Float},
		{in: []any{"1.0", "1.e+0"}, want: kind.Float},
		{in: []any{"0", "1.0", "1.e+0"}, want: kind.Float},
		{in: []any{fixtTime1, nil, ""}, want: kind.Time, wantMunge: true},
		{in: []any{fixtTime2}, want: kind.Time, wantMunge: true},
		{in: []any{fixtTime3}, want: kind.Time, wantMunge: true},
		{in: []any{fixtTime4}, want: kind.Time, wantMunge: true},
		{in: []any{fixtTime5}, want: kind.Time, wantMunge: true},
		{in: []any{fixtTime6}, want: kind.Time, wantMunge: true},
		{in: []any{fixtTime7}, want: kind.Time, wantMunge: true},
		{in: []any{fixtDate1, nil, ""}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDate2}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDate3}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDate4}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDate5}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDate6}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDate7}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDate8}, want: kind.Date, wantMunge: true},
		{in: []any{fixtDateExcelLong}, want: kind.Date, wantMunge: true},
		{in: []any{"2025-01-01", "2025-02-03"}, want: kind.Date, wantMunge: true},
		// No one layout parses both values, so a Date munge func would fail
		// on one of them.
		{in: []any{"2025-01-01", "2025/01/02"}, want: kind.Text},
		{in: []any{"2025/01/02", "2025-01-01", "unknown"}, want: kind.Text},
		{in: []any{"10:30", "10:30:00"}, want: kind.Text},
		{in: []any{fixtDatetime1, fixtDatetimeAnsic}, want: kind.Text},
		{in: []any{fixtDatetime1, nil, ""}, want: kind.Datetime, wantMunge: true},
		{in: []any{fixtDatetime2}, want: kind.Datetime, wantMunge: true},
		{in: []any{fixtDatetimeAnsic}, want: kind.Datetime, wantMunge: true},
		{in: []any{fixtDatetimeUnix}, want: kind.Datetime, wantMunge: true},
		{in: []any{time.RubyDate}, want: kind.Datetime, wantMunge: true},
		{in: []any{time.RFC822}, want: kind.Datetime, wantMunge: true},
		{in: []any{time.RFC822Z}, want: kind.Datetime, wantMunge: true},
		{in: []any{time.RFC850}, want: kind.Datetime, wantMunge: true},
		{in: []any{time.RFC1123}, want: kind.Datetime, wantMunge: true},
		{in: []any{time.RFC1123Z}, want: kind.Datetime, wantMunge: true},
		{in: []any{fixtDatetimeRFC3339}, want: kind.Datetime, wantMunge: true},
		{in: []any{fixtDatetimeMicro}, want: kind.Datetime, wantMunge: true},
		{in: []any{fixtUUIDLower1, fixtUUIDLower2}, want: kind.UUID, wantMunge: true},
		{in: []any{fixtUUIDUpper, "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11"}, want: kind.UUID, wantMunge: true},
		{in: []any{fixtUUIDLower1, fixtUUIDUpper, fixtUUIDMixed}, want: kind.UUID, wantMunge: true},
		{in: []any{fixtUUIDLower1, "", nil, fixtUUIDUpper}, want: kind.UUID, wantMunge: true},
		{in: []any{uuidz.Nil}, want: kind.UUID, wantMunge: true},
		{in: []any{uuidz.Nil, uuidz.Nil}, want: kind.UUID, wantMunge: true},
		{in: []any{fixtUUIDLower1, "hello", fixtUUIDUpper}, want: kind.Text},
		{in: []any{fixtUUIDLower1, int64(7)}, want: kind.Text},
		{in: []any{int64(7), fixtUUIDLower1}, want: kind.Text},
		{in: []any{fixtUUIDLower1, true}, want: kind.Text},
		{in: []any{fixtUUIDLower1, 1.5}, want: kind.Text},
		{in: []any{fixtUUIDBraced}, want: kind.Text},
		{in: []any{fixtUUIDLower1, fixtUUIDBraced}, want: kind.Text},
		{in: []any{fixtUUIDHex32}, want: kind.Text},
		{in: []any{"urn:uuid:" + fixtUUIDLower1}, want: kind.Text},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			kd := kind.NewDetector()

			for _, val := range tc.in {
				kd.Sample(val)
			}

			gotKind, gotMungeFn, gotErr := kd.Detect()
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.Equal(t, tc.want.String(), gotKind.String())

			if !tc.wantMunge {
				require.Nil(t, gotMungeFn)
			} else {
				require.NotNil(t, gotMungeFn)
				for _, val := range tc.in {
					_, err := gotMungeFn(val)
					require.NoError(t, err)
				}
			}
		})
	}
}

// TestDetector_TimeZoneAbbreviation checks that a datetime with a time zone
// abbreviation is read with that zone's offset, whatever the time zone of the
// machine, and that one with an unknown abbreviation is text.
func TestDetector_TimeZoneAbbreviation(t *testing.T) {
	// In the Philippines, PST is UTC+8. time.Local is global, so this test
	// can't run in parallel with others.
	orig := time.Local
	t.Cleanup(func() { time.Local = orig })
	time.Local = time.FixedZone("PST", 8*60*60)

	testCases := []struct {
		zone string
		want string // Empty if the value is text.
	}{
		{zone: "EST", want: "2020-01-02T13:14:15-05:00"},
		{zone: "EDT", want: "2020-01-02T13:14:15-04:00"},
		{zone: "CST", want: "2020-01-02T13:14:15-06:00"},
		{zone: "CDT", want: "2020-01-02T13:14:15-05:00"},
		{zone: "MST", want: "2020-01-02T13:14:15-07:00"},
		{zone: "MDT", want: "2020-01-02T13:14:15-06:00"},
		{zone: "PST", want: "2020-01-02T13:14:15-08:00"},
		{zone: "PDT", want: "2020-01-02T13:14:15-07:00"},
		{zone: "GMT", want: "2020-01-02T13:14:15Z"},
		{zone: "UTC", want: "2020-01-02T13:14:15Z"},
		// These state the offset.
		{zone: "GMT+3", want: "2020-01-02T13:14:15+03:00"},
		{zone: "GMT-8", want: "2020-01-02T13:14:15-08:00"},
		{zone: "GMT+0", want: "2020-01-02T13:14:15Z"},
		{zone: "+03", want: "2020-01-02T13:14:15+03:00"},
		{zone: "-03", want: "2020-01-02T13:14:15-03:00"},
		{zone: "IST"},
		{zone: "BST"},
		{zone: "CET"},
		{zone: "CEST"},
		{zone: "AEDT"},
		{zone: "JST"},
		{zone: "WITA"},
		{zone: "ChST"},
		{zone: "XYZ"},
	}

	// The layouts that have an abbreviation.
	layouts := []struct {
		name   string
		format string
		minute bool // The layout has no seconds.
	}{
		{name: "RFC1123", format: "Thu, 02 Jan 2020 13:14:15 %s"},
		{name: "RFC850", format: "Thursday, 02-Jan-20 13:14:15 %s"},
		{name: "RFC822", format: "02 Jan 20 13:14 %s", minute: true},
		{name: "UnixDate", format: "Thu Jan  2 13:14:15 %s 2020"},
	}

	for _, layout := range layouts {
		for _, tc := range testCases {
			t.Run(tu.Name(layout.name, tc.zone), func(t *testing.T) {
				s := fmt.Sprintf(layout.format, tc.zone)
				d := kind.NewDetector()
				d.Sample(s)
				k, mungeFn, err := d.Detect()
				require.NoError(t, err)

				if tc.want == "" {
					require.Equal(t, kind.Text.String(), k.String())
					require.Nil(t, mungeFn)
					return
				}

				require.Equal(t, kind.Datetime.String(), k.String())
				require.NotNil(t, mungeFn)
				got, err := mungeFn(s)
				require.NoError(t, err)
				require.IsType(t, time.Time{}, got)

				want := tc.want
				if layout.minute {
					want = strings.Replace(want, "13:14:15", "13:14:00", 1)
				}
				require.Equal(t, want, got.(time.Time).Format(time.RFC3339))
			})
		}
	}
}

// TestDetector_TimeZoneAbbreviation_Mixed checks columns that have more than
// one abbreviation.
func TestDetector_TimeZoneAbbreviation_Mixed(t *testing.T) {
	const (
		est = "Thu, 02 Jan 2020 13:14:15 EST"
		pdt = "Thu, 02 Jul 2020 13:14:15 PDT"
		ist = "Thu, 02 Jan 2020 13:14:15 IST"
	)

	detect := func(d *kind.Detector, vals ...any) (kind.Kind, kind.MungeFunc) {
		for _, v := range vals {
			d.Sample(v)
		}
		k, mungeFn, err := d.Detect()
		require.NoError(t, err)
		return k, mungeFn
	}

	k, mungeFn := detect(kind.NewDetector(), est, pdt)
	require.Equal(t, kind.Datetime.String(), k.String())
	got, err := mungeFn(pdt)
	require.NoError(t, err)
	require.Equal(t, "2020-07-02T13:14:15-07:00", got.(time.Time).Format(time.RFC3339))

	// A value after the sample can have an unknown abbreviation.
	_, err = mungeFn(ist)
	require.Error(t, err)

	k, _ = detect(kind.NewDetector(), est, ist)
	require.Equal(t, kind.Text.String(), k.String())

	// An offset of less than an hour isn't taken for hours.
	const offset16m = "Thu Jan 02 13:14:15 -0016 1908"
	k, mungeFn = detect(kind.NewDetector(), offset16m)
	require.Equal(t, kind.Datetime.String(), k.String())
	got, err = mungeFn(offset16m)
	require.NoError(t, err)
	require.Equal(t, "1908-01-02T13:14:15-00:16", got.(time.Time).Format(time.RFC3339))

	// A header detector only needs to know that the value is a date.
	k, _ = detect(kind.NewHeaderDetector(), ist, est)
	require.Equal(t, kind.Datetime.String(), k.String())
}

// TestDetector_BoolMunge verifies that the Bool munge func converts each
// spelling that the detector accepts as a bool, such as "yes", to one that
// a database driver accepts, and leaves other values as they are.
func TestDetector_BoolMunge(t *testing.T) {
	d := kind.NewDetector()
	for _, v := range []any{"yes", "no", "true", "F", ""} {
		d.Sample(v)
	}

	k, mungeFn, err := d.Detect()
	require.NoError(t, err)
	require.Equal(t, kind.Bool, k)
	require.NotNil(t, mungeFn)

	testCases := []struct {
		in   any
		want any
	}{
		{in: "yes", want: "true"},
		{in: "No", want: "false"},
		{in: "on", want: "true"},
		{in: "OFF", want: "false"},
		{in: "true", want: "true"},
		{in: "F", want: "F"},
		{in: "1", want: "1"},
		{in: "", want: ""},
		{in: nil, want: nil},
		{in: true, want: true},
	}
	for _, tc := range testCases {
		got, err := mungeFn(tc.in)
		require.NoError(t, err, "%v", tc.in)
		require.Equal(t, tc.want, got, "%v", tc.in)
	}

	_, err = mungeFn("maybe")
	require.Error(t, err)
}

// TestDetector_UUID checks the munge func returned for a column of UUIDs:
// values come out lowercase, empty becomes nil, and a value that isn't a
// UUID is an error.
func TestDetector_UUID(t *testing.T) {
	kd := kind.NewDetector()
	for _, v := range []any{fixtUUIDUpper, "", nil, fixtUUIDMixed, fixtUUIDLower1} {
		kd.Sample(v)
	}

	gotKind, mungeFn, err := kd.Detect()
	require.NoError(t, err)
	require.Equal(t, kind.UUID, gotKind)
	require.NotNil(t, mungeFn)

	got, err := mungeFn(fixtUUIDUpper)
	require.NoError(t, err)
	require.Equal(t, "f47ac10b-58cc-4372-a567-0e02b2c3d479", got)

	got, err = mungeFn(fixtUUIDMixed)
	require.NoError(t, err)
	require.Equal(t, "f47ac10b-58cc-4372-a567-0e02b2c3d479", got)

	got, err = mungeFn(fixtUUIDLower1)
	require.NoError(t, err)
	require.Equal(t, fixtUUIDLower1, got)

	got, err = mungeFn("")
	require.NoError(t, err)
	require.Nil(t, got)

	got, err = mungeFn(nil)
	require.NoError(t, err)
	require.Nil(t, got)

	for _, bad := range []any{"hello", fixtUUIDBraced, fixtUUIDHex32, int64(1)} {
		got, err = mungeFn(bad)
		require.Error(t, err, "%v", bad)
		require.Nil(t, got)
	}
}

// TestDetector_UUIDNoOtherKind pins that a valid UUID fails every other
// kind's parse (int, float, decimal, bool, time, date, datetime): a single
// UUID sample leaves UUID as the sole candidate, so Detect needs no
// tie-break.
func TestDetector_UUIDNoOtherKind(t *testing.T) {
	testCases := []string{
		uuidz.Nil,
		"00000000-0000-0000-0000-000000000001",
		"12345678-1234-1234-1234-123456789012",
		fixtUUIDLower1,
		fixtUUIDUpper,
	}

	for _, s := range testCases {
		t.Run(s, func(t *testing.T) {
			kd := kind.NewDetector()
			kd.Sample(s)
			gotKind, gotMungeFn, err := kd.Detect()
			require.NoError(t, err)
			require.Equal(t, kind.UUID, gotKind)
			require.NotNil(t, gotMungeFn)
		})
	}
}
