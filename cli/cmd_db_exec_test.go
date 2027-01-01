package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdDBExec_ToolArgs(t *testing.T) {
	const (
		pwEnvar   = "SQ_TEST_DB_EXEC_PW"
		pwCanary  = "db_exec_password_canary"
		sqlCanary = "db_exec_sql_canary"
		sql       = "SELECT '" + sqlCanary + "'"
		handle    = "@pg"
	)
	t.Setenv(pwEnvar, pwCanary)
	t.Setenv("PGCONNECT_TIMEOUT", "")
	t.Setenv("PGSERVICE", "")

	for _, mode := range []struct {
		name, printFlag, sqSQLFlag, logMsg  string
		toolQuiet, toolSet, toolDB, toolSQL string
	}{
		{
			name: "execute", sqSQLFlag: "-c", logMsg: "Executing external cmd",
			toolQuiet: "-q", toolSet: "-v", toolDB: "-d", toolSQL: "-c",
		},
		{
			name: "print", printFlag: "--print", sqSQLFlag: "-c", logMsg: "Printing external cmd",
			toolQuiet: "-q", toolSet: "-v", toolDB: "-d", toolSQL: "-c",
		},
		{
			name: "print_long", printFlag: "--print-long", sqSQLFlag: "--command", logMsg: "Printing external cmd",
			toolQuiet: "--quiet", toolSet: "--set", toolDB: "--dbname", toolSQL: "--command",
		},
	} {
		t.Run(mode.name, func(t *testing.T) {
			binDir := tu.TempDir(t, "bin")
			t.Setenv("PATH", binDir)
			args := []string{"db", "exec", handle, mode.sqSQLFlag, sql}
			if mode.printFlag == "" {
				tu.SkipWindows(t, "psql fixture requires a POSIX shell")
				// Print one line per argument to check argument boundaries on stdout.
				const script = "#!/bin/sh\nprintf '%s\\n' \"$@\"\n"
				require.NoError(t, os.WriteFile(filepath.Join(binDir, "psql"), []byte(script), 0o700))
			} else {
				args = append(args, mode.printFlag)
			}

			for _, conn := range []struct {
				name     string
				location string
			}{
				{"url", "postgres://alice:${env:" + pwEnvar + "}@db.example.test:5432/sakila"},
				{"keyword_value", "host=db.example.test port=5432 dbname=sakila user=alice password=${env:" + pwEnvar + "}"},
			} {
				t.Run(conn.name, func(t *testing.T) {
					var log bytes.Buffer
					ctx := lg.NewContext(t.Context(),
						slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
					tr := testrun.New(ctx, t, nil).Hush()
					tr.Add(source.Source{
						Handle:   handle,
						Location: location.Parse(drivertype.Pg, conn.location),
						// Leave the DSN in its original format.
						Options: options.Options{driver.OptConnOpenTimeout.Key(): time.Duration(0)},
					})

					require.NoError(t, tr.Exec(args...))
					dsn := strings.ReplaceAll(conn.location, "${env:"+pwEnvar+"}", pwCanary)
					if mode.printFlag == "" {
						wantArgs := []string{
							mode.toolQuiet, mode.toolSet, "ON_ERROR_STOP=1", mode.toolDB, dsn, mode.toolSQL, sql,
						}
						require.Equal(t, strings.Join(wantArgs, "\n")+"\n", tr.Out.String())
					} else {
						wantCmd := []string{
							"psql", mode.toolQuiet, mode.toolSet, "ON_ERROR_STOP=1",
							mode.toolDB, stringz.ShellEscape(dsn), mode.toolSQL, stringz.ShellEscape(sql),
						}
						require.Equal(t, strings.Join(wantCmd, " ")+"\n", tr.Out.String())
					}

					require.NotContains(t, log.String(), pwCanary)
					require.NotContains(t, log.String(), sqlCanary)
					require.Contains(t, log.String(), `"msg":"`+mode.logMsg+`","cmd":"psql"`)
				})
			}
		})
	}
}

func TestCmdDBExec_FailureLog(t *testing.T) {
	tu.SkipWindows(t, "psql fixture requires a POSIX shell")
	const diagnostic = "psql: error: db_exec_stderr_canary"
	binDir := tu.TempDir(t, "bin")
	t.Setenv("PATH", binDir)
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGCONNECT_TIMEOUT", "")
	const script = "#!/bin/sh\nprintf '%s\\n' '" + diagnostic + "' >&2\nexit 3\n"
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "psql"), []byte(script), 0o700))

	var log bytes.Buffer
	ctx := lg.NewContext(t.Context(),
		slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	tr := testrun.New(ctx, t, nil).Hush()
	tr.Add(source.Source{
		Handle:   "@pg",
		Location: location.Parse(drivertype.Pg, "postgres://alice@db.example.test/sakila"),
	})

	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			log.Reset()
			err := tr.Reset().Exec("db", "exec", "@pg", "--monochrome", "--error.format="+format, "-c", "SELECT 1")
			require.ErrorContains(t, err, diagnostic)
			require.Equal(t, 3, errz.ExitCode(err))
			require.Contains(t, tr.ErrOut.String(), diagnostic)
			if format == "json" {
				// The child writes to stderr before sq prints its JSON error.
				_, payload, ok := strings.Cut(tr.ErrOut.String(), diagnostic+"\n")
				require.True(t, ok)
				var detail e2eErrorDetail
				require.NoError(t, json.Unmarshal([]byte(payload), &detail))
				require.Contains(t, detail.Error, diagnostic)
			}
			require.Contains(t, log.String(), "EXECUTION FAILED")
			require.Contains(t, log.String(), "psql: exit status 3")
			require.NotContains(t, log.String(), "db_exec_stderr_canary")
		})
	}
}

// TestCmdDBExec_StopOnError verifies that a script stops at its first error, and
// that the command fails, unless the script turns that off.
func TestCmdDBExec_StopOnError(t *testing.T) {
	if _, err := exec.LookPath("psql"); err != nil {
		t.Skip("psql isn't installed")
	}
	// The developer's own psqlrc could change ON_ERROR_STOP.
	t.Setenv("PSQLRC", os.DevNull)

	const (
		script = "SELECT 'before';\nSELECT * FROM no_such_table;\nSELECT 'after';\n"
		optOut = "\\set ON_ERROR_STOP off\n"
	)
	for _, tc := range []struct {
		name, script string
		wantErr      bool
	}{
		{name: "stop", script: script, wantErr: true},
		{name: "opt_out", script: optOut + script},
	} {
		for _, stdin := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stdin_%v", tc.name, stdin), func(t *testing.T) {
				th := testh.New(t)
				src := th.Source(sakila.Pg)
				path := filepath.Join(tu.TempDir(t), "script.sql")
				require.NoError(t, os.WriteFile(path, []byte(tc.script), 0o600))

				tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
				args := []string{"db", "exec", src.Handle}
				if stdin {
					f, err := os.Open(path)
					require.NoError(t, err)
					t.Cleanup(func() { _ = f.Close() })
					tr.Run.Stdin = f
				} else {
					args = append(args, "-f", path)
				}

				err := tr.Exec(args...)
				require.Contains(t, tr.Out.String(), "before")
				if !tc.wantErr {
					require.NoError(t, err)
					require.Contains(t, tr.Out.String(), "after")
					return
				}
				require.ErrorContains(t, err, "no_such_table")
				require.Equal(t, 3, errz.ExitCode(err)) // The exit code of psql.
				require.NotContains(t, tr.Out.String(), "after")
			})
		}
	}
}
