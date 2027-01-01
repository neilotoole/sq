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

// TestLocationErrors checks the error for a location that the library can't parse. If the library
// did parse one, it would connect to 127.0.0.1:1, which is closed. The locations that it would read
// another way are in TestDSNFromLocation_Errors, which doesn't connect.
func TestLocationErrors(t *testing.T) {
	const prefix = "source @h: invalid mysql location"
	const base = "mysql://a:pw@127.0.0.1:1/d"
	testCases := []loccorpus.ErrorCase{
		{Location: base + "?parseTime=hunter2", Want: prefix + ": invalid param {parseTime}"},
		{Location: base + "?tinyInt1IsBool=hunter2", Want: prefix + ": invalid param {tinyInt1IsBool}"},
		// The library panics for this one.
		{Location: base + "?strict=hunter2", Want: prefix + ": invalid param {strict}"},
		{Location: base + "?timeout=1s&strict=true", Want: prefix + ": invalid param {strict}"},
		{Location: base + "?tls=hunter2", Want: prefix + ": invalid param {tls}"},
		{
			Location: base + "?charset=gbk&interpolateParams=true",
			Want:     prefix + ": interpolateParams cannot be used with unsafe charsets",
		},
		{
			Location: base + "/hunter2",
			Want:     prefix + ": invalid DSN: did you forget to escape a param value?",
		},
		{Location: "a:hun/ter2@tcp(127.0.0.1:1)/d", Want: prefix + ": doesn't start with 'mysql://'"},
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
