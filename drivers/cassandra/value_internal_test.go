package cassandra

import (
	"encoding/json"
	"math/big"
	"net"
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	inf "gopkg.in/inf.v0"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/testh/tu"
)

// TestConvertValue checks the conversion of values that aren't already the type
// of their column: the literals of a query, and the values of another database.
func TestConvertValue(t *testing.T) {
	day := time.Date(2020, 2, 29, 0, 0, 0, 0, time.UTC)
	testCases := []struct {
		typ  string
		val  any
		want any // Nil if val isn't a value of typ.
	}{
		{typ: typeInt, val: json.Number("7"), want: int64(7)},
		{typ: typeInt, val: "7", want: int64(7)},
		{typ: typeInt, val: json.Number("7.0"), want: int64(7)},
		{typ: typeInt, val: json.Number("7.5")},
		{typ: typeInt, val: json.Number("2147483648")},
		{typ: typeTinyint, val: int64(-129)},
		{typ: typeBigint, val: json.Number("9223372036854775807"), want: int64(9223372036854775807)},
		{typ: typeVarint, val: decimal.RequireFromString("5e3"), want: big.NewInt(5000)},
		{typ: typeVarint, val: json.Number("0.5")},
		{typ: typeDecimal, val: json.Number("1.50"), want: inf.NewDec(150, 2)},
		{typ: typeText, val: json.Number("90210"), want: "90210"},
		{typ: typeASCII, val: "hé"},
		{typ: typeBoolean, val: int64(1), want: true},
		{typ: typeBoolean, val: int64(2)},
		{typ: typeTimestamp, val: "2020-02-29", want: day},
		{typ: typeTimestamp, val: "2020-02-29T02:00:00+02:00", want: day},
		{typ: typeTimestamp, val: json.Number("1582934400000"), want: day},
		{typ: typeTimestamp, val: "yesterday"},
		{typ: typeDate, val: day.Add(23 * time.Hour), want: day},
		{typ: typeTime, val: "01:02:03.5", want: time.Hour + 2*time.Minute + 3500*time.Millisecond},
		{typ: typeUUID, val: "8F3E9C2A-0000-4000-8000-0000000000AB", want: gocql.UUID{
			0x8f, 0x3e, 0x9c, 0x2a, 0, 0, 0x40, 0, 0x80, 0, 0, 0, 0, 0, 0, 0xab,
		}},
		{typ: typeTimeuuid, val: "8f3e9c2a-0000-4000-8000-0000000000ab"},
		{typ: typeInet, val: "10.0.0.1", want: net.ParseIP("10.0.0.1")},
		{typ: typeInet, val: "10.0.0"},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.typ, tc.val), func(t *testing.T) {
			got, err := convertValue(tc.typ, tc.val)
			if tc.want == nil {
				require.True(t, errz.Has[*valueError](err), "got %v, %v", got, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestTypeName_udt checks that a user-defined type isn't taken for the CQL type
// that has its name.
func TestTypeName_udt(t *testing.T) {
	for name, want := range map[string]string{"addr": "addr", "date": `"date"`, "custom": `"custom"`} {
		got := typeName(gocql.UDTTypeInfo{Name: name})
		require.Equal(t, want, got)
		require.Equal(t, kind.Text, kindFromType(got))
	}
}

func TestQuoteNumbers(t *testing.T) {
	const in = `{"a":[1, -2.50e+10,true,null],"b \"3\"":"4\\","5":{"c":[]}}`
	const want = `{"a":["1", "-2.50e+10",true,null],"b \"3\"":"4\\","5":{"c":[]}}`
	require.Equal(t, want, quoteNumbers(in))
}

func TestFormatDuration(t *testing.T) {
	for want, d := range map[string]gocql.Duration{
		"0s":                     {},
		"1y2mo3d4h5m6s7ms8us9ns": {Months: 14, Days: 3, Nanoseconds: 14706007008009},
		"-1mo2d3ns":              {Months: -1, Days: -2, Nanoseconds: -3},
	} {
		require.Equal(t, want, formatDuration(d))
	}
}
