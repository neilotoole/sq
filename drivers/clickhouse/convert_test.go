package clickhouse_test

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/clickhouse"
)

// TestConvertArrayToString tests that the supported slice types returned by
// ClickHouse Array columns are converted to comma-separated strings, and that
// other values, including slices of unsupported element types, are reported
// as not converted.
func TestConvertArrayToString(t *testing.T) {
	maxInt128 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 127), big.NewInt(1))

	testCases := []struct {
		name  string
		input any
		want  string
		// wantOK is false if the input should not be converted.
		wantOK bool
	}{
		// String slices.
		{"[]string", []string{"a", "b", "c"}, "a,b,c", true},
		{"[]string/single", []string{"hello"}, "hello", true},
		{"[]string/empty", []string{}, "", true},

		// Signed integer slices.
		{"[]int", []int{1, 2, 3}, "1,2,3", true},
		{"[]int8", []int8{-1, 0, 127}, "-1,0,127", true},
		{"[]int16", []int16{-32768, 0, 32767}, "-32768,0,32767", true},
		{"[]int32", []int32{-100, 0, 100}, "-100,0,100", true},
		{
			"[]int64",
			[]int64{-9223372036854775808, 0, 9223372036854775807},
			"-9223372036854775808,0,9223372036854775807", true,
		},

		// Unsigned integer slices.
		{"[]uint", []uint{0, 1, 42}, "0,1,42", true},
		{"[]uint8", []uint8{0, 128, 255}, "0,128,255", true},
		{"[]uint16", []uint16{0, 1000, 65535}, "0,1000,65535", true},
		{"[]uint32", []uint32{0, 100000, 4294967295}, "0,100000,4294967295", true},
		{"[]uint64", []uint64{0, 1, 18446744073709551615}, "0,1,18446744073709551615", true},

		// Float slices.
		{"[]float32", []float32{1.5, 2.25, 3.0}, "1.5,2.25,3", true},
		{"[]float64", []float64{1.5, 2.25, 3.0}, "1.5,2.25,3", true},

		// Bool slices.
		{"[]bool", []bool{true, false, true}, "true,false,true", true},

		// Int128, Int256, UInt128 and UInt256 slices.
		{"[]*big.Int", []*big.Int{big.NewInt(-1), big.NewInt(0), maxInt128}, "-1,0," + maxInt128.String(), true},
		{"[]*big.Int/nil", []*big.Int{big.NewInt(1), nil}, "", false},

		// Non-slice values are not converted.
		{"string", "hello", "", false},
		{"int", 42, "", false},
		{"nil", nil, "", false},
		{"float64", 3.14, "", false},
		{"bool", true, "", false},

		// Slices of unsupported element types are not converted (gh1684).
		{"[]*string", []*string{nil}, "", false},
		{"[][]uint8", [][]uint8{{1, 2}}, "", false},
		{"[]any", []any{"a", 1}, "", false},
		{"[]map[string]uint8", []map[string]uint8{{"a": 1}}, "", false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := clickhouse.ConvertArrayToString(tc.input)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.want, got)
		})
	}
}
