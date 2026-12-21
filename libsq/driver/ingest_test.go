package driver_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/driver"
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
			require.Equal(t, tc.want, driver.HeaderDetectKind(tc.in))
		})
	}
}
