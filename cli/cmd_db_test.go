package cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdDB_Placeholder_Resolved verifies that the db dump/restore/exec
// commands resolve ${scheme:path} placeholders in the source location
// before constructing the db-native tool command. These commands build
// pg_dump/pg_dumpall/pg_restore/psql invocations directly from
// src.Location, bypassing Grips.doOpen (which performs resolution for
// the query path), so they must resolve at the call site. The --print
// flag exposes the constructed command without needing a live server.
//
// See: https://github.com/neilotoole/sq/issues/783.
func TestCmdDB_Placeholder_Resolved(t *testing.T) {
	const (
		handle = "@pg_ph"
		envar  = "SQ_TEST_PG_PW"
		pw     = "hunter2"
	)

	testCases := []struct {
		name string
		args []string
	}{
		{name: "dump_catalog", args: []string{"db", "dump", "catalog", handle, "--print"}},
		{name: "dump_cluster", args: []string{"db", "dump", "cluster", handle, "--print"}},
		{name: "restore_catalog", args: []string{"db", "restore", "catalog", handle, "--print"}},
		{name: "restore_cluster", args: []string{"db", "restore", "cluster", handle, "--print"}},
		{name: "exec", args: []string{"db", "exec", handle, "--command", "SELECT 1", "--print"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envar, pw)
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			tr.Add(source.Source{
				Handle:   handle,
				Location: location.Parse(drivertype.Pg, "postgres://alice:${env:"+envar+"}@db.acme.com:5432/sakila"),
			})

			require.NoError(t, tr.Exec(tc.args...))
			got := tr.OutString()
			require.Contains(t, got, pw,
				"printed cmd should contain the resolved secret")
			require.NotContains(t, got, "${env:",
				"printed cmd should not contain the unresolved placeholder")
		})
	}
}

// TestCmdDB_RegistersLibraryPassword checks that the password that a tool gets
// from PGPASSWORD is added to the run's scrubber.
func TestCmdDB_RegistersLibraryPassword(t *testing.T) {
	const handle = "@pg"
	tu.IsolatePostgres(t)
	t.Setenv("PGPASSWORD", "envSecret9")

	for _, args := range [][]string{
		{"db", "dump", "catalog", handle, "--print"},
		{"db", "dump", "cluster", handle, "--print"},
		{"db", "restore", "catalog", handle, "--print"},
		{"db", "restore", "cluster", handle, "--print"},
		{"db", "exec", handle, "--command", "SELECT 1", "--print"},
	} {
		t.Run(strings.Join(args[1:3], "_"), func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush()
			tr.Add(source.Source{
				Handle:   handle,
				Location: location.Parse(drivertype.Pg, "postgres://alice@127.0.0.1:1/sakila"),
			})
			require.NoError(t, tr.Exec(args...))
			require.Equal(t, "alice xxxxx", tr.Run.SecretRegistry.Scrubber().Scrub("alice envSecret9"))
		})
	}
}

// TestCmdDB_UnsupportedDriver_ErrMsg verifies the error message when a db
// command is invoked against a source type that doesn't support it. The
// error prefix must appear exactly once: the "dump cluster" path used to
// assign the prefixed error to err and then wrap it with the same prefix
// again, yielding "db dump cluster: @x: db dump cluster: @x: ...".
func TestCmdDB_UnsupportedDriver_ErrMsg(t *testing.T) {
	testCases := []struct {
		name      string
		args      []string
		errPrefix string
	}{
		{
			name:      "dump_catalog",
			args:      []string{"db", "dump", "catalog", sakila.CSVActor, "--print"},
			errPrefix: "db dump catalog: " + sakila.CSVActor,
		},
		{
			name:      "dump_cluster",
			args:      []string{"db", "dump", "cluster", sakila.CSVActor, "--print"},
			errPrefix: "db dump cluster: " + sakila.CSVActor,
		},
		{
			name:      "restore_catalog",
			args:      []string{"db", "restore", "catalog", sakila.CSVActor, "--print"},
			errPrefix: "db restore catalog: " + sakila.CSVActor,
		},
		{
			name:      "restore_cluster",
			args:      []string{"db", "restore", "cluster", sakila.CSVActor, "--print"},
			errPrefix: "db restore cluster: " + sakila.CSVActor,
		},
		{
			name:      "exec",
			args:      []string{"db", "exec", sakila.CSVActor, "--command", "SELECT 1", "--print"},
			errPrefix: "db exec: " + sakila.CSVActor,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			tr.Add(*th.Source(sakila.CSVActor))

			err := tr.Exec(tc.args...)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.errPrefix)
			require.Equal(t, 1, strings.Count(err.Error(), tc.errPrefix),
				"error prefix must appear exactly once")
		})
	}
}

// TestCmdDB_PostgresPasswordWithAt verifies that the db commands work if the password has an "@"
// that isn't encoded. They change the location, which encodes it. Without a change, the driver
// rejects the location, because pgx takes the end of the password for the host.
func TestCmdDB_PostgresPasswordWithAt(t *testing.T) {
	const loc = "postgres://alice:p@ss@127.0.0.1:1/sakila"
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.Add(source.Source{Handle: "@pg", Location: location.Parse(drivertype.Pg, loc)})
	require.NoError(t, tr.Exec("db", "dump", "catalog", "@pg", "--print"))
	require.Contains(t, tr.Out.String(), "postgres://alice:p%40ss@127.0.0.1:1/sakila?connect_timeout=")

	tr = testrun.New(testh.New(t).Context, t, tr).Hush()
	require.Error(t, tr.Exec("ping", "@pg"))
	require.Contains(t, tr.Out.String(), "host has an '@' in it")
	require.NotContains(t, tr.Out.String()+tr.ErrOut.String(), "ss@")
}

// TestCmdDB_UnknownDriver verifies that a wrong driver name is the error, not a location that the
// driver can't read.
func TestCmdDB_UnknownDriver(t *testing.T) {
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.Add(source.Source{Handle: "@h", Location: location.Parse("mssql", "sqlserver://alice:hunter2@127.0.0.1:1/d")})
	require.ErrorContains(t, tr.Exec("db", "dump", "catalog", "@h", "--print"), "no registered driver for {mssql}")
}
