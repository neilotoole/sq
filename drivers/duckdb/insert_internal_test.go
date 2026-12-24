package duckdb

import (
	"testing"
	"time"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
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

// TestNewAppendConverter_SqKinds checks that each value type that sq uses for a
// kind is converted for the column type that sq creates for that kind.
// Otherwise the insert still works, but slowly.
func TestNewAppendConverter_SqKinds(t *testing.T) {
	now := time.Now()
	vals := map[kind.Kind]any{
		kind.Null:     "a",
		kind.Unknown:  "a",
		kind.Text:     "a",
		kind.Int:      int64(1),
		kind.Float:    1.5,
		kind.Decimal:  decimal.New(15, -1),
		kind.Bool:     true,
		kind.Bytes:    []byte("a"),
		kind.Datetime: now,
		kind.Date:     now,
		kind.Time:     "12:34:56",
		kind.UUID:     "8d9ea52a-0e0b-4b5b-9d3f-6f8e1f9b7c11",
	}
	for k, v := range vals {
		convert := newAppendConverter(dbTypeNameFromKind(k))
		require.NotNil(t, convert, k)
		_, ok := convert(v)
		require.True(t, ok, k)
	}
}

// TestNewAppendConverter_Ingest checks the same for the values that sq gets by
// detecting the kind of text in a file, such as CSV. They can have a different
// type from the values that sq reads from a database.
func TestNewAppendConverter_Ingest(t *testing.T) {
	drvr := &driveri{}
	testCases := []struct {
		kind kind.Kind
		text string
	}{
		{kind: kind.Text, text: "a"},
		{kind: kind.Int, text: "42"},
		{kind: kind.Float, text: "1.5e-20"},
		{kind: kind.Decimal, text: "-1234.56"},
		{kind: kind.Decimal, text: "+1.5"},
		{kind: kind.Decimal, text: ".5"},
		{kind: kind.Decimal, text: "5."},
		{kind: kind.Bool, text: "true"},
		{kind: kind.Bool, text: "yes"},
		{kind: kind.Datetime, text: "2024-02-29T12:34:56Z"},
		{kind: kind.Date, text: "2024-02-29"},
		{kind: kind.Time, text: "12:34:56"},
		{kind: kind.UUID, text: "8d9ea52a-0e0b-4b5b-9d3f-6f8e1f9b7c11"},
	}
	for _, tc := range testCases {
		t.Run(tc.kind.String()+"/"+tc.text, func(t *testing.T) {
			detector := kind.NewDetectorWithDecimal(drvr.Dialect().IngestDecimal)
			detector.Sample(tc.text)
			gotKind, munge, err := detector.Detect()
			require.NoError(t, err)
			require.Equal(t, tc.kind, gotKind)

			var v any = tc.text
			if munge != nil {
				v, err = munge(tc.text)
				require.NoError(t, err)
			}

			dbType := dbTypeNameFromKind(gotKind)
			meta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{
				Name: "v", DatabaseTypeName: dbType, Kind: gotKind,
			}, "v")}
			rec := record.Record{v}
			require.NoError(t, newInsertMungeFunc("t", meta)(rec))

			_, ok := newAppendConverter(dbType)(rec[0])
			require.True(t, ok, "%T %v", rec[0], rec[0])
		})
	}
}
