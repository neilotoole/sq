package cli_test

import (
	"log/slog"
	"os"
	"path/filepath"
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
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestLocationSecrets checks that "sq ls -v", "sq inspect", "sq ping" and "sq sql"
// don't show a source's password in their output or in the debug log, for every
// SQL driver that has one. Each source is at a port that nothing listens on, or is
// a file that doesn't exist, so all of them but ls fail. That covers the drivers'
// errors, but not the output or log of a command that connects.
func TestLocationSecrets(t *testing.T) { //nolint:tparallel // MockInit changes global state.
	const password = "hunter2pass"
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

		for _, cmd := range [][]string{{"ls", "-v"}, {"inspect"}, {"ping"}, {"sql", "SELECT 1"}} {
			for _, asJSON := range []bool{false, true} {
				t.Run(tu.Name(md.Type, cmd[0], "json", asJSON), func(t *testing.T) {
					t.Parallel()

					logFile, err := os.Create(filepath.Join(tu.TempDir(t), "sq.log"))
					require.NoError(t, err)
					t.Cleanup(func() { _ = logFile.Close() })

					args, opts := cmd, options.Options{driver.OptConnOpenTimeout.Key(): 500 * time.Millisecond}
					if md.Type == drivertype.Databricks {
						// Its ping ignores conn.open-timeout, and retries until this one.
						opts[cli.OptPingCmdTimeout.Key()] = 500 * time.Millisecond
					}
					logHandler := devlog.NewHandler(logFile, slog.LevelDebug)
					if asJSON {
						args = append([]string{"--json"}, args...)
						opts[cli.OptErrorFormat.Key()] = format.JSON
						logHandler = slog.NewJSONHandler(logFile, &slog.HandlerOptions{Level: slog.LevelDebug})
					}

					tr := testrun.New(lg.NewContext(t.Context(), slog.New(logHandler)), t, nil).Hush()
					tr.Run.Config.Options = opts
					tr.Add(source.Source{Handle: "@src", Location: location.Parse(md.Type, tc.loc)})
					err = tr.Exec(args...)
					output := tr.Out.String() + tr.ErrOut.String()
					logs, readErr := os.ReadFile(logFile.Name())
					require.NoError(t, readErr)

					require.NotContains(t, output, password)
					require.NotContains(t, string(logs), password)

					// Check that the command ran, and got far enough to show the password.
					// The error can be shorter in the output than in the log.
					require.NotEmpty(t, logs)
					if cmd[0] == "ls" {
						require.NoError(t, err)
						require.Contains(t, output, "xxxxx")
						return
					}
					require.Error(t, err)
					require.Regexp(t, tc.wantErr, output+string(logs))
					if cmd[0] != "ping" { // The ping command doesn't log its source.
						require.Contains(t, string(logs), "xxxxx")
					}
				})
			}
		}
	}

	require.Empty(t, testCases, "no such SQL driver in the registry")
}
