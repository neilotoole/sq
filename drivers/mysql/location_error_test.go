package mysql_test

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/mysql"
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
		{Location: "mysql://a:pw@h/d?parseTime=hunter2", Want: prefix + ": invalid param {parseTime}"},
		{Location: "mysql://a:pw@h/d?tinyInt1IsBool=hunter2", Want: prefix + ": invalid param {tinyInt1IsBool}"},
		{Location: "mysql://a:pw@h/d?tls=hunter2", Want: prefix + ": invalid param {tls}"},
		{Location: "a:hun/ter2@tcp(h)/d", Want: prefix + ": doesn't start with 'mysql://'"},
		{Location: "mysql://a:hunter2/x@h/d", Want: prefix + ": invalid port at byte 11"},
		{Location: "mysql://a", Want: prefix},
	}

	drvr, err := (&mysql.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(drivertype.MySQL)
	require.NoError(t, err)
	open := func(t *testing.T, ctx context.Context, src *source.Source) error {
		t.Helper()
		_, openErr := drvr.Open(ctx, src, driver.ModeReadOnly)
		pingErr := drvr.Ping(ctx, src, driver.ModeReadOnly)
		require.EqualError(t, pingErr, openErr.Error())
		return openErr
	}
	loccorpus.CheckErrors(t, drivertype.MySQL, testCases, open)
}

// TestScrubber checks that the driver registers the password that its library reads.
func TestScrubber(t *testing.T) {
	scrubber := &secret.Scrubber{}
	drvr, err := (&mysql.Provider{Log: slog.New(slog.DiscardHandler), Scrubber: scrubber}).
		DriverFor(drivertype.MySQL)
	require.NoError(t, err)

	src := &source.Source{Handle: "@h", Location: location.ParseLiteral(drivertype.MySQL,
		"mysql://alice%3Ahunter3:hunter2@127.0.0.1:1/sakila")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	names := "mysql alice 127.0.0.1 sakila"
	// The library ends the user at the ":".
	require.Equal(t, names+": xxxxx", scrubber.Scrub(names+": hunter3:hunter2"))
}
