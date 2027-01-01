package headerdetect

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
)

// TestHeaderDetectKind verifies the kinds that header row detection counts
// as the same kind. See #1760.
func TestHeaderDetectKind(t *testing.T) {
	testCases := []struct {
		in   kind.Kind
		want kind.Kind
	}{
		{kind.UUID, kind.Text},
		{kind.Text, kind.Text},
		{kind.Int, kind.Float},
		{kind.Decimal, kind.Float},
		{kind.Float, kind.Float},
		{kind.Bool, kind.Bool},
		{kind.Datetime, kind.Datetime},
		{kind.Date, kind.Date},
		{kind.Time, kind.Time},
		{kind.Bytes, kind.Bytes},
		{kind.Null, kind.Null},
		{kind.Unknown, kind.Unknown},
	}

	for _, tc := range testCases {
		t.Run(tc.in.String(), func(t *testing.T) {
			require.Equal(t, tc.want, HeaderDetectKind(tc.in))
		})
	}
}

// TestDetectHeaderKinds_Long verifies that a long value has the same kind as
// a short one like it.
func TestDetectHeaderKinds_Long(t *testing.T) {
	zeros := strings.Repeat("0", 120)
	testCases := []struct {
		name string
		in   string
		want kind.Kind
	}{
		{"words", strings.Repeat("word ", 50), kind.Text},
		{"map outline", "POLYGON ((" + strings.Repeat("-77.03 38.89, ", 20) + "))", kind.Text},
		{"list of numbers", strings.Repeat("1, 2, ", 30), kind.Text},
		{"float", "1." + zeros, kind.Float},
		{"exponent", "1." + zeros + "e5", kind.Float},
		{"formatted number", "$1,234." + zeros, kind.Float},
		{"time with a long fraction", "2024-01-02T10:00:00." + zeros + "Z", kind.Datetime},
		{"time with many spaces", "2024-01-02" + strings.Repeat(" ", 120) + "10:00:00", kind.Datetime},
		{"number and spaces", "5" + strings.Repeat(" ", 120), kind.Float},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Greater(t, len(tc.in), 100)
			got, err := DetectHeaderKinds([][]string{{tc.in}})
			require.NoError(t, err)
			require.Equal(t, []kind.Kind{tc.want}, got)
		})
	}
}
