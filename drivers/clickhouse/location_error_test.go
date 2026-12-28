package clickhouse_test

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/clickhouse"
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
		{
			Location: "clickhouse://alice@127.0.0.1:1/sakila?http_proxy=http://bob:hunter2/proxy",
			Want:     prefix + ": invalid param {http_proxy}",
		},
		{Location: "clickhouse://a@h:1/d?dial_timeout=7hunter2", Want: prefix + ": invalid param {dial_timeout}"},
		{Location: "clickhouse://a:hunter2/x@h:1/d", Want: prefix + ": invalid port at byte 16"},
		{Location: "https://a:pw@h:1/d", Want: prefix + ": clickhouse [dsn parse]: https without TLS"},
		{
			Location: "http://a:pw@h:1/d?secure=true",
			Want:     prefix + ": clickhouse [dsn parse]: http with TLS specify",
		},
		{
			Location: "clickhouse://a:pw@h:1/d?tls_server_name=x",
			Want:     prefix + ": clickhouse [dsn parse]: tls_server_name requires secure=true",
		},
	}

	drvr, err := (&clickhouse.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(drivertype.ClickHouse)
	require.NoError(t, err)
	open := func(t *testing.T, ctx context.Context, src *source.Source) error {
		t.Helper()
		_, openErr := drvr.Open(ctx, src, driver.ModeReadOnly)
		pingErr := drvr.Ping(ctx, src, driver.ModeReadOnly)
		require.EqualError(t, pingErr, openErr.Error())
		return openErr
	}
	loccorpus.CheckErrors(t, drivertype.ClickHouse, testCases, open)
}

// TestScrubber checks that the driver registers the passwords that its library reads.
func TestScrubber(t *testing.T) {
	scrubber := &secret.Scrubber{}
	drvr, err := (&clickhouse.Provider{Log: slog.New(slog.DiscardHandler), Scrubber: scrubber}).
		DriverFor(drivertype.ClickHouse)
	require.NoError(t, err)

	src := &source.Source{Handle: "@h", Location: location.ParseLiteral(drivertype.ClickHouse,
		"clickhouse://alice:hunter2@127.0.0.1:1/sakila?http_proxy=http://bob:hunter3@proxy:1")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	names := "clickhouse alice 127.0.0.1 sakila"
	require.Equal(t, names+": xxxxx, xxxxx", scrubber.Scrub(names+": hunter2, hunter3"))
}
