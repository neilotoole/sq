package cli_test

import (
	"database/sql"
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
