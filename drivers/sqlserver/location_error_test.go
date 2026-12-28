package sqlserver_test

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlserver"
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
		{Location: "sqlserver://a:pw@h?encrypt=hunter2", Want: prefix + ": invalid param {encrypt}"},
		{Location: "sqlserver://a:pw@h?database=x&Database=hunter2", Want: prefix + ": invalid param {database}"},
		{Location: "server=h;packet size=hunter2", Want: prefix + ": invalid param {packet size}"},
		{Location: "sqlserver://a:hunter2/x", Want: prefix + ": invalid port at byte 15"},
		{
			Location: "sqlserver://a:pw@h?ApplicationIntent=ReadOnly",
			Want:     prefix + ": database must be specified when ApplicationIntent is ReadOnly",
		},
		{
			Location: "sqlserver://a:pw@h?certificate=/nonexistent/hunter2.pem",
			Want:     prefix + ": invalid param {certificate}: ",
		},
		{Location: "odbc:server=h;password={hun}ter2", Want: prefix + ": text after a closing brace at byte 29"},
		// go-mssqldb panics for these two, but for the second, only without the bad param.
		{Location: "server=np:h;protocol=tcp", Want: prefix + ": invalid param {server}"},
		{Location: "server=np:h;protocol=tcp;encrypt=hunter2", Want: prefix},
		{Location: "server=h,hunter2", Want: prefix + ": invalid param {server}"},
	}

	drvr, err := (&sqlserver.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(drivertype.MSSQL)
	require.NoError(t, err)
	open := func(t *testing.T, ctx context.Context, src *source.Source) error {
		t.Helper()
		_, openErr := drvr.Open(ctx, src, driver.ModeReadOnly)
		pingErr := drvr.Ping(ctx, src, driver.ModeReadOnly)
		require.EqualError(t, pingErr, openErr.Error())
		return openErr
	}
	loccorpus.CheckErrors(t, drivertype.MSSQL, testCases, open)
}

// TestScrubber checks that the driver registers the passwords that its library reads.
func TestScrubber(t *testing.T) {
	scrubber := &secret.Scrubber{}
	drvr, err := (&sqlserver.Provider{Log: slog.New(slog.DiscardHandler), Scrubber: scrubber}).
		DriverFor(drivertype.MSSQL)
	require.NoError(t, err)

	src := &source.Source{Handle: "@h", Location: location.ParseLiteral(drivertype.MSSQL,
		"sqlserver://alice:hunter2@127.0.0.1:1?database=sakila&change%20password=hunter3")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	names := "sqlserver alice 127.0.0.1 sakila"
	require.Equal(t, names+": xxxxx, xxxxx", scrubber.Scrub(names+": hunter2, hunter3"))
}
