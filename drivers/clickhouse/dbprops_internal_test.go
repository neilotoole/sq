package clickhouse

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConvertSetting(t *testing.T) {
	for _, tc := range []struct {
		typ, value string
		want       any
	}{
		{"Bool", "1", true},
		{"Bool", "0", false},
		{"BoolAuto", "1", "1"},
		{"NonZeroUInt64", "10", int64(10)},
		{"Int64", "-5", int64(-5)},
		{"UInt64", "18446744073709551615", uint64(math.MaxUint64)},
		{"UInt64", "18446744073709551616", "18446744073709551616"},
		{"Seconds", "0.5", 0.5},
		{"Milliseconds", "600000", int64(600000)},
		{"Double", "2", float64(2)},
		{"Float", "nan", "nan"},
		{"Double", "-inf", "-inf"},
		{"MaxThreads", "auto(10)", "auto(10)"},
		{"UInt64Auto", "8", "8"},
		{"URI", "https://user:synthetic@example.invalid/registry", "xxxxx"},
		{"String", "https://example.invalid/registry?token=synthetic", "xxxxx"},
		{"URI", "https://example.invalid/registry", "https://example.invalid/registry"},
		{"URI", "", ""},
	} {
		t.Run(tc.typ+"/"+tc.value, func(t *testing.T) {
			require.Equal(t, tc.want, convertSetting(tc.typ, tc.value))
		})
	}
}
