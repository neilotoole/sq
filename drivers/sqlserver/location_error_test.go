package sqlserver_test

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlserver"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
	"github.com/neilotoole/sq/testh/tu"
)

// TestLocationErrors checks the error for a location that the library can't parse. If the library
// did parse one, it would connect to 127.0.0.1:1, which is closed. The locations that it would read
// another way are in TestConnInput_Errors, which doesn't connect.
func TestLocationErrors(t *testing.T) {
	const prefix = "source @h: invalid sqlserver location"
	notPEM := filepath.Join(tu.TempDir(t), "hunter2.pem")
	require.NoError(t, os.WriteFile(notPEM, []byte("x"), 0o600))
	const base = "sqlserver://a:pw@127.0.0.1:1"
	testCases := []loccorpus.ErrorCase{
		{Location: base + "?encrypt=hunter2", Want: prefix + ": invalid param {encrypt}"},
		{Location: base + "?database=x&Database=hunter2", Want: prefix + ": invalid param {database}"},
		{Location: "server=127.0.0.1;port=1;packet size=hunter2", Want: prefix + ": invalid param {packet size}"},
		{
			Location: base + "?ApplicationIntent=ReadOnly",
			Want:     prefix + ": database must be specified when ApplicationIntent is ReadOnly",
		},
		{
			Location: base + "?certificate=/hunter2.pem&servercertificate=/hunter2.pem",
			Want:     prefix + ": cannot specify both 'certificate' and 'serverCertificate' parameters",
		},
		{
			Location: base + "?servercertificate=/hunter2.pem&hostnameincertificate=hunter2",
			Want:     prefix + ": cannot specify both 'serverCertificate' and 'hostnameincertificate' parameters",
		},
		{
			Location: base + "?servercertificate=" + url.QueryEscape(notPEM),
			Want:     prefix + ": failed to setup TLS: failed to decode PEM certificate",
		},
		{
			Location: base + "?certificate=/nonexistent/hunter2.pem",
			Want:     prefix + ": invalid param {certificate}: ",
		},
		{
			Location: "odbc:server=127.0.0.1;port=1;password={hun}ter2",
			Want:     prefix + ": text after a closing brace at byte 44",
		},
		// go-mssqldb panics for these two, but for the second, only without the bad param.
		{Location: "server=np:127.0.0.1;port=1;protocol=tcp", Want: prefix + ": invalid param {server}"},
		{Location: "server=np:127.0.0.1;port=1;protocol=tcp;encrypt=hunter2", Want: prefix},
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

// TestScrubber_Catalog checks that the database in the location isn't masked, even if it's the same
// as the password, and the source has a catalog override.
func TestScrubber_Catalog(t *testing.T) {
	scrubber := &secret.Scrubber{}
	drvr, err := (&sqlserver.Provider{Log: slog.New(slog.DiscardHandler), Scrubber: scrubber}).
		DriverFor(drivertype.MSSQL)
	require.NoError(t, err)

	src := &source.Source{Handle: "@h", Catalog: "master", Location: location.ParseLiteral(drivertype.MSSQL,
		"sqlserver://sa:sakila@127.0.0.1:1?database=sakila&change%20password=hunter2")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	const text = `Cannot open database "sakila", or "master"`
	require.Equal(t, text+": xxxxx", scrubber.Scrub(text+": hunter2"))
}

// TestInvalidEPAEnvar checks that the location isn't blamed for a bad value of the envar that
// go-mssqldb reads.
func TestInvalidEPAEnvar(t *testing.T) {
	drvr, err := (&sqlserver.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(drivertype.MSSQL)
	require.NoError(t, err)
	ping := func(loc string) error {
		src := &source.Source{Handle: "@h", Location: location.ParseLiteral(drivertype.MSSQL, loc)}
		return drvr.Ping(t.Context(), src, driver.ModeReadOnly)
	}
	const (
		valid = "sqlserver://a:pw@127.0.0.1:1"
		want  = "invalid value of envar MSSQL_USE_EPA"
	)

	t.Setenv("MSSQL_USE_EPA", "hunter2")
	require.EqualError(t, ping(valid), want)
	// The param overrides the envar, but sq doesn't pass it on to go-mssqldb.
	require.EqualError(t, ping(valid+"?epa%20enabled=true"), want)

	t.Setenv("MSSQL_USE_EPA", "true")
	require.EqualError(t, ping(valid+"?encrypt=hunter2"),
		"source @h: invalid sqlserver location: invalid param {encrypt}")
	require.NotContains(t, ping(valid).Error(), "MSSQL_USE_EPA")
}
