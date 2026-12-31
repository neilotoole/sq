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

// TestLocationErrors checks the error for a location that the library can't parse. If the library
// did parse one, it would connect to 127.0.0.1:1, which is closed. The locations that it would read
// another way are in TestConnInput_Errors, which doesn't connect.
func TestLocationErrors(t *testing.T) {
	const prefix = "source @h: invalid clickhouse location"
	const base = "clickhouse://alice@127.0.0.1:1/sakila"
	testCases := []loccorpus.ErrorCase{
		{Location: base + "?http_proxy=http://bob:hunter2/proxy", Want: prefix + ": invalid param {http_proxy}"},
		{Location: base + "?dial_timeout=7hunter2", Want: prefix + ": invalid param {dial_timeout}"},
		{Location: "https://a:pw@127.0.0.1:1/d", Want: prefix + ": clickhouse [dsn parse]: https without TLS"},
		{
			Location: "http://a:pw@127.0.0.1:1/d?secure=true",
			Want:     prefix + ": clickhouse [dsn parse]: http with TLS specify",
		},
		{
			Location: base + "?tls_server_name=x",
			Want:     prefix + ": clickhouse [dsn parse]: tls_server_name requires secure=true",
		},
		{
			Location: base + "?tls_server_name=",
			Want:     prefix + ": clickhouse [dsn parse]: tls_server_name must not be empty",
		},
		{Location: base + "?block_buffer_size=0", Want: prefix + ": block_buffer_size must be greater than 0"},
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
		"clickhouse://alice:hunter2@127.0.0.1:1/sakila?http_proxy=http://bob:hunter3@127.0.0.1:1")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	names := "clickhouse alice 127.0.0.1 sakila"
	require.Equal(t, names+": xxxxx, xxxxx", scrubber.Scrub(names+": hunter2, hunter3"))
}

// TestScrubber_Schema checks that the database in the location isn't masked, even if it's the same
// as the password, and the source has a schema override.
func TestScrubber_Schema(t *testing.T) {
	scrubber := &secret.Scrubber{}
	drvr, err := (&clickhouse.Provider{Log: slog.New(slog.DiscardHandler), Scrubber: scrubber}).
		DriverFor(drivertype.ClickHouse)
	require.NoError(t, err)

	src := &source.Source{Handle: "@h", Schema: "other", Location: location.ParseLiteral(drivertype.ClickHouse,
		"clickhouse://alice:sakila@127.0.0.1:1/sakila?http_proxy=http://bob:hunter2@127.0.0.1:1")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	const text = "Database sakila does not exist, or other"
	require.Equal(t, text+": xxxxx", scrubber.Scrub(text+": hunter2"))
}
