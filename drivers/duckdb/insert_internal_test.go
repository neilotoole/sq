package duckdb

import (
	"testing"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestParseDecimalType(t *testing.T) {
	testCases := []struct {
		in    string
		width uint8
		scale uint8
		ok    bool
	}{
		{in: "DECIMAL(38,9)", width: 38, scale: 9, ok: true},
		{in: "DECIMAL(5,0)", width: 5, scale: 0, ok: true},
		{in: "DECIMAL(5,2)[]"},
		{in: "STRUCT(a DECIMAL(5,2))"},
		{in: "DECIMAL"},
		{in: "HUGEINT"},
		{in: "UBIGINT"},
		{in: "DOUBLE"},
		{in: ""},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := parseDecimalType(tc.in)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, decimalType{width: tc.width, scale: tc.scale}, got)
		})
	}
}

// TestDecimalType_Convert checks that a decimal is converted only if the
// column holds it exactly. DuckDB must round or reject any other value.
func TestDecimalType_Convert(t *testing.T) {
	testCases := []struct {
		in   string
		typ  decimalType
		want string // Unscaled value, or empty if not converted.
	}{
		{in: "1.25", typ: decimalType{38, 9}, want: "1250000000"},
		{in: "-1.25", typ: decimalType{5, 2}, want: "-125"},
		{in: "0", typ: decimalType{5, 2}, want: "0"},
		{in: "0.00000", typ: decimalType{5, 2}, want: "0"},
		{in: "1.2500", typ: decimalType{5, 2}, want: "125"},
		{in: "12e1", typ: decimalType{5, 2}, want: "12000"},
		{in: "999.99", typ: decimalType{5, 2}, want: "99999"},
		{in: "0.99", typ: decimalType{2, 2}, want: "99"},
		{
			in: "99999999999999999999999999999999999999", typ: decimalType{38, 0},
			want: "99999999999999999999999999999999999999",
		},
		// Too many fractional digits: DuckDB rounds it.
		{in: "1.255", typ: decimalType{5, 2}},
		// Too many integer digits: DuckDB rejects it.
		{in: "1000", typ: decimalType{5, 2}},
		{in: "1", typ: decimalType{2, 2}},
		{in: "1e10000", typ: decimalType{38, 9}},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := tc.typ.convert(decimal.RequireFromString(tc.in))
			if tc.want == "" {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			require.Equal(t, tc.typ.width, got.Width)
			require.Equal(t, tc.typ.scale, got.Scale)
			require.Equal(t, tc.want, got.Value.String())
			require.IsType(t, duckdbdriver.Decimal{}, got)
		})
	}
}
