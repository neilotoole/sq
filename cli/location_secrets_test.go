package cli_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/devlog"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// secretsPassword is the password in the locations of the TestLocationSecrets
// tests.
const secretsPassword = "hunter2pass"

// secretsCmds are the commands that open a source or show its location.
var secretsCmds = [][]string{{"ls", "-v"}, {"inspect"}, {"ping"}, {"sql", "SELECT 1"}}

// execSecretsCmd runs sq with args on a source at loc. It returns the output, the
// debug log and the command's error, and fails the test if the output or the log
// has secretsPassword in it. If asJSON is true, all of them are JSON.
func execSecretsCmd(t *testing.T, loc location.Loc, opts options.Options, asJSON bool, args ...string) (
	output, logs string, err error,
) {
	t.Helper()
	logFile, err := os.Create(filepath.Join(tu.TempDir(t), "sq.log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = logFile.Close() })

	logHandler := devlog.NewHandler(logFile, slog.LevelDebug)
	if asJSON {
		args = slices.Concat(args, []string{"--json"})
		opts = options.Merge(opts, options.Options{cli.OptErrorFormat.Key(): format.JSON})
		logHandler = slog.NewJSONHandler(logFile, &slog.HandlerOptions{Level: slog.LevelDebug})
	}

	tr := testrun.New(lg.NewContext(t.Context(), slog.New(logHandler)), t, nil).Hush()
	tr.Run.Config.Options = options.Merge(tr.Run.Config.Options, opts)
	tr.Add(source.Source{Handle: "@src", Location: loc})
	err = tr.Exec(args...)
	output = tr.Out.String() + tr.ErrOut.String()
	logBytes, readErr := os.ReadFile(logFile.Name())
	require.NoError(t, readErr)

	require.NotContains(t, output, secretsPassword)
	require.NotContains(t, string(logBytes), secretsPassword)
	require.NotEmpty(t, logBytes)
	return output, string(logBytes), err
}

// TestLocationSecrets checks that "sq ls -v", "sq inspect", "sq ping" and "sq sql"
// don't show a source's password in their output or in the debug log, for every
// SQL driver that has one. Each source is at a port that nothing listens on, or is
// a file that doesn't exist, so all of them but ls fail. That covers the drivers'
// errors. TestLocationSecrets_Connected covers commands that connect.
func TestLocationSecrets(t *testing.T) { //nolint:tparallel // MockInit changes global state.
	const password = secretsPassword
	// Port 1 is reserved, and nothing listens on it.
	const addr = "127.0.0.1:1"
	const netErr = `refused|i/o timeout|deadline exceeded|timeout exceeded`

	// No location has a placeholder, so nothing should read the keyring. If
	// something does, it mustn't be the real one.
	gokeyring.MockInit()

	missingDir := filepath.ToSlash(filepath.Join(tu.TempDir(t), "missing"))
	testCases := map[drivertype.Type]struct { //nolint:exhaustive // Checked below.
		loc     string
		wantErr string // Matches the error of inspect, ping and sql.
	}{
		drivertype.SQLite: {
			sqlite3.Prefix + missingDir + "/x.db?password=" + password,
			`file does not exist|unable to open database file`,
		},
		drivertype.DuckDB: {
			duckdb.Prefix + missingDir + "/x.duckdb?password=" + password,
			`IO Error: Cannot open`,
		},
		drivertype.Rqlite:     {"rqlite://alice:" + password + "@" + addr, netErr},
		drivertype.Pg:         {"postgres://alice:" + password + "@" + addr + "/sakila", netErr},
		drivertype.MSSQL:      {"sqlserver://alice:" + password + "@" + addr + "?database=sakila", netErr},
		drivertype.MySQL:      {"mysql://alice:" + password + "@" + addr + "/sakila", netErr},
		drivertype.ClickHouse: {"clickhouse://alice:" + password + "@" + addr + "/sakila", netErr},
		drivertype.Oracle:     {"oracle://alice:" + password + "@" + addr + "/sakila", netErr},
		drivertype.Cassandra:  {"cassandra://alice:" + password + "@" + addr + "/sakila", netErr},
		drivertype.Databricks: {"databricks://token:" + password + "@" + addr + "/sql/1.0/warehouses/abc", netErr},
	}

	for _, md := range testrun.New(t.Context(), t, nil).Run.DriverRegistry.DriversMetadata() {
		// A BigQuery location has no password.
		if !md.IsSQL || md.Type == drivertype.BigQuery {
			continue
		}
		tc, ok := testCases[md.Type]
		require.True(t, ok, "add a location with a password for driver %s", md.Type)
		delete(testCases, md.Type)

		for _, cmd := range secretsCmds {
			for _, asJSON := range []bool{false, true} {
				t.Run(tu.Name(md.Type, cmd[0], "json", asJSON), func(t *testing.T) {
					t.Parallel()

					opts := options.Options{driver.OptConnOpenTimeout.Key(): 500 * time.Millisecond}
					if md.Type == drivertype.Databricks {
						// Its ping ignores conn.open-timeout, and retries until this one.
						opts[cli.OptPingCmdTimeout.Key()] = 500 * time.Millisecond
					}
					output, logs, err := execSecretsCmd(t, location.Parse(md.Type, tc.loc), opts, asJSON, cmd...)

					// Check that the command ran, and got far enough to show the password.
					// The error can be shorter in the output than in the log.
					if cmd[0] == "ls" {
						require.NoError(t, err)
						require.Contains(t, output, "xxxxx")
						return
					}
					require.Error(t, err)
					require.Regexp(t, tc.wantErr, output+logs)
					if cmd[0] != "ping" { // The ping command doesn't log its source.
						require.Contains(t, logs, "xxxxx")
					}
				})
			}
		}
	}

	require.Empty(t, testCases, "no such SQL driver in the registry")
}

// TestLocationSecrets_Invalid is like TestLocationSecrets, but for locations that the driver's
// library rejects, or that are typed wrong. If the library accepts one, it connects to the port
// that nothing listens on. When adding a location, check that the library doesn't read another
// host or port from it, such as "alice" and 12 from "mysql://alice:12?x@127.0.0.1:1".
func TestLocationSecrets_Invalid(t *testing.T) { //nolint:tparallel // MockInit changes global state.
	const (
		password = secretsPassword
		invalid  = `source @src: invalid \w+ location`
		netErr   = `refused|i/o timeout|deadline exceeded|timeout exceeded`
	)
	gokeyring.MockInit()

	for i, tc := range []struct {
		typ     drivertype.Type
		loc     string
		want    string // What "sq ls -v" shows.
		wantErr string // Matches the error of inspect, ping and sql.
	}{
		// In a bad param.
		{
			drivertype.MSSQL, "sqlserver://alice@127.0.0.1:1?encrypt=password%3D" + password,
			"sqlserver://alice@127.0.0.1:1?encrypt=xxxxx", invalid + `: invalid param \{encrypt\}`,
		},
		{
			drivertype.MySQL, "mysql://alice@127.0.0.1:1/sakila?parseTime=password%3D" + password,
			"mysql://alice@127.0.0.1:1/sakila?parseTime=xxxxx", invalid + `: invalid param \{parseTime\}`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@127.0.0.1:1/sakila?http_proxy=http://bob:" + password + "/proxy",
			"clickhouse://alice@127.0.0.1:1/sakila?http_proxy=xxxxx", invalid + `: invalid param \{http_proxy\}`,
		},
		{
			drivertype.Oracle, "oracle://alice@127.0.0.1:1/sakila?foo=" + password,
			"oracle://alice@127.0.0.1:1/sakila?foo=xxxxx", invalid + `: invalid param \{foo\}`,
		},

		// In place of the port.
		{
			drivertype.MSSQL, "sqlserver://alice@127.0.0.1:" + password,
			"sqlserver://xxxxx", invalid + `: invalid port at byte 29`,
		},
		{
			drivertype.MySQL, "mysql://alice@127.0.0.1:" + password + "/sakila",
			"mysql://xxxxx", invalid + `: invalid port at byte 25`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@127.0.0.1:" + password + "/sakila",
			"clickhouse://xxxxx", invalid + `: invalid port at byte 30`,
		},
		{
			drivertype.Oracle, "oracle://alice@127.0.0.1:" + password + "/sakila",
			"oracle://xxxxx", invalid + `: invalid port at byte 26`,
		},

		// The "?" isn't encoded, so the library reads the start of the login as the host and port.
		// That's why the user is 127.0.0.1, and the password starts with "1?".
		{
			drivertype.MSSQL, "sqlserver://127.0.0.1:1?" + password + "@127.0.0.1:1",
			"sqlserver://xxxxx", netErr,
		},
		{
			drivertype.MySQL, "mysql://127.0.0.1:1?" + password + "@127.0.0.1:1/sakila",
			"mysql://xxxxx", netErr,
		},
		{
			drivertype.ClickHouse, "clickhouse://127.0.0.1:1?" + password + "@127.0.0.1:1/sakila",
			"clickhouse://xxxxx", netErr,
		},
		{
			drivertype.Oracle, "oracle://127.0.0.1:1?" + password + "@127.0.0.1:1/sakila",
			"oracle://xxxxx", invalid,
		},

		// The other drivers.
		{
			drivertype.Pg, "postgres://alice@127.0.0.1:" + password + "/sakila",
			"postgres://xxxxx", invalid + `: invalid port at byte 28`,
		},
		{
			// The handle isn't masked, though it's the same as a word in the location.
			drivertype.Pg, "postgres://alice@127.0.0.1:" + password + "/src",
			"postgres://xxxxx", invalid + `: invalid port at byte 28`,
		},
		{
			drivertype.Rqlite, "rqlite://alice@127.0.0.1:" + password,
			"rqlite://xxxxx", invalid + `: invalid port at byte 26`,
		},
		{
			drivertype.Cassandra, "cassandra://alice@127.0.0.1:" + password + "/sakila",
			"cassandra://xxxxx", invalid + `: invalid port at byte 29`,
		},
		{
			drivertype.Databricks, "databricks://token:" + password + "@127.0.0.1/sql",
			"databricks://xxxxx", invalid + `: host has no port at byte`,
		},
		{
			drivertype.BigQuery, "bigquery://alice:" + password + "/sakila",
			"bigquery://xxxxx", invalid + `: invalid project at byte 12`,
		},
		{
			drivertype.SQLite, "postgres://alice:" + password + "@127.0.0.1:1/sakila",
			"postgres://xxxxx", invalid + `: doesn't start with 'sqlite3://'`,
		},
		{
			drivertype.DuckDB, "postgres://alice:" + password + "@127.0.0.1:1/sakila",
			"postgres://xxxxx", invalid + `: doesn't start with 'duckdb://'`,
		},
		{
			drivertype.CSV, "sftp://alice:" + password + "@127.0.0.1:1/x.csv",
			"xxxxx", invalid + `: unsupported scheme`,
		},

		// SQL Server's keyword strings.
		{
			drivertype.MSSQL, `server=127.0.0.1;port=1;user id=alice;encrypt=x;password="a;` + password + `"`,
			"server=127.0.0.1;port=1;user id=alice;encrypt=x;password=xxxxx", invalid + `: invalid param \{encrypt\}`,
		},
		{
			drivertype.MSSQL, `server=127.0.0.1;port=1;user id=alice;password="a;` + password,
			"server=127.0.0.1;port=1;user id=alice;password=xxxxx", netErr,
		},
		{
			drivertype.MSSQL, "server=127.0.0.1;port=1;user id=alice;password={a;" + password + "}",
			"server=127.0.0.1;port=1;user id=alice;password=xxxxx;xxxxx", netErr,
		},
		{
			drivertype.MSSQL, "odbc:server=127.0.0.1;port=1;uid=alice;encrypt=x;pwd={a}};" + password + "}",
			"odbc:server=127.0.0.1;port=1;uid=alice;encrypt=x;pwd=xxxxx", invalid + `: invalid param \{encrypt\}`,
		},
		{
			drivertype.MSSQL, "odbc:server=127.0.0.1;port=1;uid=alice;pwd={a;" + password,
			"xxxxx", invalid + `: brace isn't closed at byte 44`,
		},
		{
			drivertype.MSSQL, "odbc:server=127.0.0.1;port=1;uid=alice;pwd={x1}" + password,
			"xxxxx", invalid + `: text after a closing brace at byte 48`,
		},
		{
			drivertype.MSSQL, `odbc:server=127.0.0.1;port=1;uid=alice;pwd="a;` + password + `"`,
			"odbc:server=127.0.0.1;port=1;uid=alice;pwd=xxxxx;xxxxx", netErr,
		},
	} {
		for _, cmd := range secretsCmds {
			for _, asJSON := range []bool{false, true} {
				t.Run(tu.Name(i, tc.typ, cmd[0], "json", asJSON), func(t *testing.T) {
					t.Parallel()

					opts := options.Options{driver.OptConnOpenTimeout.Key(): 500 * time.Millisecond}
					output, logs, err := execSecretsCmd(t, location.Parse(tc.typ, tc.loc), opts, asJSON, cmd...)
					if cmd[0] == "ls" {
						require.NoError(t, err)
						want := tc.want
						if asJSON {
							data, err := json.Marshal(want)
							require.NoError(t, err)
							want = string(data)
						}
						require.Contains(t, output, want)
						return
					}
					require.Error(t, err)
					require.NotContains(t, fmt.Sprintf("%+v", err), password)
					require.Regexp(t, tc.wantErr, output+logs)
				})
			}
		}
	}
}

// TestLocationSecrets_Connected is like TestLocationSecrets, but its databases
// exist, so the commands succeed. That covers what's shown and logged after sq
// connects, for the drivers that don't need a server.
func TestLocationSecrets_Connected(t *testing.T) { //nolint:tparallel // MockInit changes global state.
	gokeyring.MockInit()

	testCases := []struct {
		typ    drivertype.Type
		prefix string
		secret string // The name of a param that holds a secret.
		params string
	}{
		{typ: drivertype.SQLite, prefix: sqlite3.Prefix, secret: "_auth_pass"},
		{
			typ: drivertype.DuckDB, prefix: duckdb.Prefix, secret: "http_proxy_password",
			// The test must not download an extension.
			params: "&autoinstall_known_extensions=false",
		},
	}

	for _, tc := range testCases {
		for _, cmd := range secretsCmds {
			for _, asJSON := range []bool{false, true} {
				t.Run(tu.Name(tc.typ, cmd[0], "json", asJSON), func(t *testing.T) {
					t.Parallel()

					path := filepath.Join(tu.TempDir(t), "x.db")
					db, err := sql.Open(tc.typ.String(), path)
					require.NoError(t, err)
					_, err = db.ExecContext(t.Context(), "CREATE TABLE tbl (id INTEGER)")
					require.NoError(t, err)
					require.NoError(t, db.Close())

					loc := tc.prefix + filepath.ToSlash(path) + "?" + tc.secret + "=" + secretsPassword + tc.params
					output, logs, err := execSecretsCmd(t, location.Parse(tc.typ, loc), nil, asJSON, cmd...)
					require.NoError(t, err)

					masked := tc.secret + "=xxxxx"
					if cmd[0] == "ls" || cmd[0] == "inspect" {
						require.Contains(t, output, masked)
					}
					if cmd[0] == "inspect" || cmd[0] == "sql" {
						require.Contains(t, logs, masked)
					}
				})
			}
		}
	}
}

// TestLocationSecrets_KeyringMigrate checks that "sq config keyring migrate" doesn't
// show or log the password that it moves to the keyring.
func TestLocationSecrets_KeyringMigrate(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		t.Run(tu.Name("json", asJSON), func(t *testing.T) {
			gokeyring.MockInit()

			loc := location.Parse(drivertype.Pg, "postgres://alice:"+secretsPassword+"@db/sakila")
			output, logs, err := execSecretsCmd(t, loc, nil, asJSON, "config", "keyring", "migrate", "--all", "--yes")
			require.NoError(t, err)
			require.Contains(t, output, "migrated")
			require.Contains(t, output, "${keyring:")
			require.Contains(t, logs, "config keyring migrate") // The log has the command that ran.
		})
	}
}

// TestConnParams_NotMasked checks that if any part of a location could be the password, sq
// still doesn't mask the name of a param that its driver suggests.
func TestConnParams_NotMasked(t *testing.T) {
	drvrs := testrun.New(t.Context(), t, nil).Run.DriverRegistry
	for _, md := range drvrs.DriversMetadata() {
		if !md.IsSQL {
			continue
		}
		drvr, err := drvrs.SQLDriverFor(md.Type)
		require.NoError(t, err)
		params := drvr.ConnParams()
		require.NotEmpty(t, params)

		for name := range params {
			loc := location.ParseLiteral(md.Type, "db://h:1/d?"+name+"=me@corp")
			require.True(t, loc.Ambiguous())
			s := &secret.Scrubber{}
			loc.RegisterSecrets(s, nil)
			require.Equal(t, name+" xxxxx", s.Scrub(name+" corp"),
				"add %q, a param of %s, to paramNames in libsq/source/location/secrets.go", name, md.Type)
		}
	}
}
