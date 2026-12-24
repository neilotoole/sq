package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/timez"
)

// TestGetDiffPrinting verifies that the diff renders datetime and time values
// with fractional seconds, unless format.datetime or format.time is set.
func TestGetDiffPrinting(t *testing.T) {
	frac := time.Date(2024, 1, 1, 12, 0, 0, 100_000_000, time.FixedZone("", 3600))
	whole := time.Date(2005, 5, 25, 11, 30, 37, 0, time.UTC)

	pr := output.NewPrinting()
	pr.FormatDatetime = timez.FormatFunc(OptDatetimeFormat.Default())
	pr.FormatTime = timez.FormatFunc(OptTimeFormat.Default())

	got := getDiffPrinting(pr, options.Options{})
	require.Equal(t, "2024-01-01T12:00:00.1+01:00", got.FormatDatetime(frac))
	require.Equal(t, "2005-05-25T11:30:37Z", got.FormatDatetime(whole))
	require.Equal(t, "12:00:00.1", got.FormatTime(frac))
	require.Equal(t, "11:30:37", got.FormatTime(whole))

	// The input is not modified.
	require.Equal(t, "2024-01-01T12:00:00+01:00", pr.FormatDatetime(frac))
	require.Equal(t, "12:00:00", pr.FormatTime(frac))

	// A format the user has set is honored, even if it's the default.
	o := options.Options{
		OptDatetimeFormat.Key(): OptDatetimeFormat.Default(),
		OptTimeFormat.Key():     OptTimeFormat.Default(),
	}
	got = getDiffPrinting(pr, o)
	require.Equal(t, "2024-01-01T12:00:00+01:00", got.FormatDatetime(frac))
	require.Equal(t, "12:00:00", got.FormatTime(frac))
}
