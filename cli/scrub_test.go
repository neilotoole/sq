package cli_test

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/testh/tu"
)

// execPg runs sq with args, and a config whose only source is @pg, at loc. It returns
// what sq wrote to stdout and stderr, the debug log, and the error.
func execPg(t *testing.T, loc string, args ...string) (output, logs string, err error) {
	t.Helper()
	dir := tu.TempDir(t)
	cfg := fmt.Sprintf(`config.version: v0.54.0
collection:
  sources:
    - handle: "@pg"
      driver: postgres
      location: '%s'
`, loc)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sq.yml"), []byte(cfg), 0o600))
	logFile := filepath.Join(dir, "sq.log")
	args = slices.Concat(args, []string{
		"--config", dir, "--log", "--log.level", "debug", "--log.file", logFile,
	})

	var stdout, stderr bytes.Buffer
	err = cli.Execute(t.Context(), nil, os.Stdin, &stdout, &stderr, args)
	logBytes, readErr := os.ReadFile(logFile)
	require.NoError(t, readErr)
	require.NotEmpty(t, logBytes)
	return stdout.String() + stderr.String(), string(logBytes), err
}

// startPostgresQuoting starts a server that refuses each connection with an error that
// quotes what the client sent for the startup param key. If key is "password", the
// server asks for the password, and quotes that. It returns the server's address.
func startPostgresQuoting(t *testing.T, key string) (addr string) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	refuse := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		be := pgproto3.NewBackend(conn, conn)
		msg, err := be.ReceiveStartupMessage()
		if err != nil {
			return
		}
		startup, ok := msg.(*pgproto3.StartupMessage)
		if !ok {
			return
		}
		value := startup.Parameters[key]
		if key == "password" {
			be.Send(&pgproto3.AuthenticationCleartextPassword{})
			if err = be.Flush(); err != nil {
				return
			}
			if msg, err = be.Receive(); err != nil {
				return
			}
			if pw, ok := msg.(*pgproto3.PasswordMessage); ok {
				value = pw.Password
			}
		}
		be.Send(&pgproto3.ErrorResponse{
			Severity: "FATAL",
			Code:     "22023",
			Message:  fmt.Sprintf(`invalid value for parameter "%s": "%s"`, key, value),
		})
		_ = be.Flush()
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // The test has ended.
			}
			go refuse(conn)
		}
	}()
	return ln.Addr().String()
}

// TestServerErrors_Scrubbed checks that a secret isn't shown or logged if the database
// quotes it in an error.
func TestServerErrors_Scrubbed(t *testing.T) {
	const password, workMem = "hunter2", "sup3rsecret"
	tu.IsolatePostgres(t)

	sqlCmds := [][]string{
		{"sql", "--src", "@pg", "SELECT 1"},
		{"sql", "--src", "@pg", "--error.stack", "SELECT 1"},
		{"sql", "--src", "@pg", "--error.format=json", "-v", "SELECT 1"},
	}
	testCases := []struct {
		quoted string // The setting whose value the server quotes.
		cmds   [][]string
	}{
		{quoted: "work_mem", cmds: append([][]string{
			{"ping", "@pg"},
			{"ping", "@pg", "--json"},
			{"ping", "@pg", "--csv"},
			{"inspect", "@pg"},
			{"@pg.actor"},
		}, sqlCmds...)},
		{quoted: "password", cmds: sqlCmds},
	}
	unquote := strings.NewReplacer(`\"`, `"`, `""`, `"`) // For JSON and CSV.

	for _, tc := range testCases {
		addr := startPostgresQuoting(t, tc.quoted)
		loc := fmt.Sprintf("postgres://alice:%s@%s/d?sslmode=disable&work_mem=%s", password, addr, workMem)

		for _, cmd := range tc.cmds {
			for _, logFormat := range []string{"text", "json"} {
				t.Run(tc.quoted+"/"+strings.Join(cmd, " ")+"/log_"+logFormat, func(t *testing.T) {
					output, logs, err := execPg(t, loc, append(cmd, "--log.format="+logFormat)...)
					require.Error(t, err)

					want := fmt.Sprintf(`invalid value for parameter "%s": "xxxxx"`, tc.quoted)
					require.Contains(t, unquote.Replace(output), want)
					if cmd[0] != "ping" { // The ping command doesn't log its result.
						require.Contains(t, unquote.Replace(logs), want)
					}
					require.Contains(t, output, "alice")

					for _, secret := range []string{password, workMem} {
						require.NotContains(t, output, secret)
						require.NotContains(t, logs, secret)
					}
				})
			}
		}
	}
}

// TestToolErrors_Scrubbed checks that a secret isn't shown or logged if a tool that sq
// runs, such as pg_dump, quotes it on stderr.
func TestToolErrors_Scrubbed(t *testing.T) {
	tu.SkipWindows(t, "The stand-in tools are shell scripts")
	tu.IsolatePostgres(t)

	const script = `#!/bin/sh
echo tool output
printf 'bad "%s" PGPASSWORD=%s\n' "$*" "$PGPASSWORD" >&2
exit 3
`
	binDir := tu.TempDir(t)
	for _, tool := range []string{"pg_dump", "pg_dumpall", "pg_restore", "psql"} {
		require.NoError(t, os.WriteFile(filepath.Join(binDir, tool), []byte(script), 0o700))
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	locs := []struct {
		name, loc, secret, want string
	}{
		{
			name:   "password",
			loc:    "postgres://alice:hunter2pass@127.0.0.1:1/d",
			secret: "hunter2pass",
			want:   "postgres://alice:xxxxx@127.0.0.1:1/d",
		},
		{
			// The text before the "?" could be a host and port.
			name:   "password with question mark",
			loc:    "postgres://alice:2024?Winter@127.0.0.1:1/d?sslmode=disable&application_name=sq",
			secret: "Winter",
			want:   "postgres://alice:xxxxx@127.0.0.1:1/d?sslmode=disable&application_name=sq&connect_timeout=10",
		},
		{
			// Any part of this could be the password.
			name:   "ambiguous",
			loc:    "postgres://127.0.0.1:1/d?$$hunter2#user=",
			secret: "hunter2",
			want:   "postgres://xxxxx&connect_timeout=10",
		},
		{
			// sq replaces the timeout, so the tool quotes only parts of the location.
			name:   "ambiguous and changed",
			loc:    "postgres://127.0.0.1:1/d?connect_timeout=3&$$hunter2#user=",
			secret: "hunter2",
			want:   "postgres://xxxxx:1/xxxxx?xxxxx#user=&connect_timeout=10",
		},
	}
	cmds := [][]string{
		{"db", "dump", "catalog", "@pg"},
		{"db", "dump", "cluster", "@pg"},
		{"db", "restore", "catalog", "@pg"},
		{"db", "restore", "cluster", "@pg"},
		{"db", "exec", "@pg", "--command", "SELECT 1"},
	}

	for _, tc := range locs {
		for _, cmd := range cmds {
			t.Run(tc.name+"/"+strings.Join(cmd, " "), func(t *testing.T) {
				output, logs, err := execPg(t, tc.loc, cmd...)
				require.Error(t, err)
				require.Equal(t, 3, errz.ExitCode(err))
				require.ErrorContains(t, err, strings.Join(cmd[:slices.Index(cmd, "@pg")], " ")+": @pg: ")
				require.Contains(t, output, "tool output")
				require.Contains(t, logs, "Executing external cmd")

				require.NotContains(t, output, tc.secret)
				require.NotContains(t, logs, tc.secret)
				// The tool's stderr is shown as it arrives, and again in sq's error.
				require.Equal(t, 2, strings.Count(output, tc.want), output)
				if tc.name == "password" && cmd[1] == "dump" && cmd[2] == "cluster" {
					// sq gives pg_dumpall the password in an envar too.
					require.Equal(t, 2, strings.Count(output, "PGPASSWORD=xxxxx"), output)
				}
			})
		}
	}
}

// TestCmdAdd_InvalidLocationScrubbed checks that a secret isn't shown or logged if a
// driver rejects the location with an error that quotes part of it.
func TestCmdAdd_InvalidLocationScrubbed(t *testing.T) {
	for _, tc := range []struct{ name, loc, secret, want string }{
		{
			name:   "password in params",
			loc:    "cassandra://alice:hunter2pass@127.0.0.1:1/ks?hunter2pass",
			secret: "hunter2pass",
			want:   "unknown param {xxxxx}",
		},
		{
			// The other param is valid, because the driver checks them in random order.
			name:   "unescaped ampersand",
			loc:    "cassandra://alice@127.0.0.1:1/ks?timeout=1s&ter2pass",
			secret: "ter2pass",
			want:   "unknown param {xxxxx}",
		},
		{
			name:   "param with no value",
			loc:    "cassandra://alice:hunter2pass@127.0.0.1:1/ks?tls",
			secret: "hunter2pass",
			want:   "param {tls}: ",
		},
		{
			name:   "unescaped question mark",
			loc:    "cassandra://alice:2024?terBBB/sakila",
			secret: "terBBB",
			want:   "unknown param {xxxxx}",
		},
		{
			// The driver quotes the location as it's typed, with "$$" for "$".
			name:   "dollar",
			loc:    "cassandra://alice:hunter$$2pass@127.0.0.1:1/ks?hunter$$2pass",
			secret: "2pass",
			want:   "unknown param {xxxxx}",
		},
		{
			// The driver's name isn't masked, even if the password is the same.
			name:   "driver as password",
			loc:    "cassandra://alice:cassandra@127.0.0.1:1/ks?terBBB",
			secret: "terBBB",
			want:   "cassandra: invalid location: unknown param {xxxxx}",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output, logs, err := execPg(t, "postgres://h/d", "add", "--handle", "@c", tc.loc)
			require.Error(t, err)
			for _, text := range []string{output, logs} {
				require.Contains(t, text, tc.want)
				require.NotContains(t, text, tc.secret)
			}
		})
	}
}
