package oracle_test

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/oracle"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

func TestLocationErrors(t *testing.T) {
	const prefix = "invalid source location for @h"
	testCases := []loccorpus.ErrorCase{
		{Location: "oracle://a:12?hunter2@127.0.0.1:1/d", Want: prefix},
		{Location: "oracle://a:pw@h:1/d?foo=hunter2", Want: prefix + ": invalid param {foo}"},
		{
			Location: "oracle://a:pw@h:1/d?SERVER%20LOCATION=hunter2",
			Want:     prefix + ": invalid param {SERVER%20LOCATION}",
		},
		{Location: "oracle://a:pw@h:1/d?wallet=/nonexistent/hunter2", Want: prefix + ": invalid param {wallet}: "},
		{Location: "oracle://a:pw@h/d", Want: prefix + ": host has no port at byte 15"},
		{Location: "oracle://a:pw@:1/d", Want: prefix + ": empty connection servers"},
	}

	drvr, err := (&oracle.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(drivertype.Oracle)
	require.NoError(t, err)
	open := func(t *testing.T, ctx context.Context, src *source.Source) error {
		t.Helper()
		_, openErr := drvr.Open(ctx, src, driver.ModeReadOnly)
		pingErr := drvr.Ping(ctx, src, driver.ModeReadOnly)
		require.EqualError(t, pingErr, openErr.Error())
		return openErr
	}
	loccorpus.CheckErrors(t, drivertype.Oracle, testCases, open)
}

// TestScrubber checks that the driver registers the passwords that its library reads.
func TestScrubber(t *testing.T) {
	scrubber := &secret.Scrubber{}
	drvr, err := (&oracle.Provider{Log: slog.New(slog.DiscardHandler), Scrubber: scrubber}).
		DriverFor(drivertype.Oracle)
	require.NoError(t, err)

	src := &source.Source{Handle: "@h", Location: location.ParseLiteral(drivertype.Oracle,
		"oracle://alice:hunter2@127.0.0.1:1/sakila?OS%20PASSWORD=hunter3")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	names := "oracle alice 127.0.0.1 sakila"
	require.Equal(t, names+": xxxxx, xxxxx", scrubber.Scrub(names+": hunter2, hunter3"))
}
