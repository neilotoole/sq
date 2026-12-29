package cli

import (
	"context"
	"io"
	stdlog "log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/testh/tu"
)

// TestInitRun_LogScrubbed verifies that initRun's log handler, for each format, uses the scrubber
// that the run's sources are registered with, and that preRun keeps it.
func TestInitRun_LogScrubbed(t *testing.T) {
	const password = "hunter2pass"

	testCases := []struct {
		args, wantSchemes []string
	}{
		{[]string{"version"}, []string{"env", "file", "keyring", "op", "pass"}},
		// These commands don't resolve secrets.
		{[]string{"help"}, []string{}},
		{[]string{"skill"}, []string{}},
	}

	for _, logFormat := range []string{"text", "json"} {
		for _, tc := range testCases {
			t.Run(logFormat+"/"+tc.args[0], func(t *testing.T) {
				defaultLog, stdWriter, stdFlags := slog.Default(), stdlog.Writer(), stdlog.Flags()
				t.Cleanup(func() {
					slog.SetDefault(defaultLog)
					// The stdlib log was redirected too, and setting the old default doesn't undo that.
					stdlog.SetOutput(stdWriter)
					stdlog.SetFlags(stdFlags)
				})
				t.Setenv(config.EnvarConfig, tu.TempDir(t))
				logFile := filepath.Join(tu.TempDir(t), "sq.log")

				ru := &run.Run{Stdin: os.Stdin, Stdout: io.Discard, Stderr: io.Discard}
				log, err := initRun(t.Context(), ru,
					append(tc.args, "--log", "--log.level=debug", "--log.file="+logFile, "--log.format="+logFormat), nil)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, ru.LogCloser()) })
				reg := ru.SecretRegistry
				require.NotNil(t, reg)

				// Without this, preRun uses the default temp and cache dirs, and leaves a dir in each.
				ru.Files, err = files.New(t.Context(), ru.OptionsRegistry,
					func(context.Context) (func(), error) { return func() {}, nil },
					tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, ru.Files.Close()) })

				rootCmd, _ := newCommandTree(ru)
				cmd, _, err := rootCmd.Find(tc.args)
				require.NoError(t, err)
				require.Equal(t, tc.args[0], cmd.Name())
				cmd.SetContext(run.NewContext(lg.NewContext(t.Context(), log), ru))
				ru.Cmd = cmd
				require.NoError(t, preRun(cmd, ru, false))
				t.Cleanup(func() { require.NoError(t, ru.Close()) })
				require.Same(t, reg, ru.SecretRegistry)
				require.Equal(t, tc.wantSchemes, reg.Schemes())

				ru.SecretRegistry.Scrubber().Add(password)
				log.Error("from the run's log "+password, lga.Err, errz.New("bad "+password),
					lga.Resp, &http.Response{Header: http.Header{"X-Echo": {password}}})
				slog.Error("from the default log " + password)

				b, err := os.ReadFile(logFile)
				require.NoError(t, err)
				require.Contains(t, string(b), "Logging: enabled", "the boot log is written too")
				require.Contains(t, string(b), "from the run's log xxxxx")
				require.Contains(t, string(b), "from the default log xxxxx")
				require.Contains(t, string(b), "bad xxxxx")
				require.Contains(t, string(b), "X-Echo")
				require.NotContains(t, string(b), password)
			})
		}
	}
}

// TestInitRun_StderrLogScrubbed verifies that the log is scrubbed when it goes to stderr, because
// the log file can't be opened.
func TestInitRun_StderrLogScrubbed(t *testing.T) {
	const password = "hunter2pass"
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	notDir := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(notDir, nil, 0o600))

	stderr, err := os.Create(filepath.Join(dir, "stderr"))
	require.NoError(t, err)
	origStderr := os.Stderr
	os.Stderr = stderr
	t.Cleanup(func() {
		os.Stderr = origStderr
		require.NoError(t, stderr.Close())
	})

	ru := &run.Run{Stdin: os.Stdin, Stdout: io.Discard, Stderr: io.Discard}
	args := []string{"version", "--log", "--log.file=" + filepath.Join(notDir, "sq.log")}
	log, err := initRun(t.Context(), ru, args, nil)
	require.ErrorContains(t, err, "logging: failed to create parent dir")
	require.NotNil(t, ru.SecretRegistry)

	ru.SecretRegistry.Scrubber().Add(password)
	log.Error("bad " + password)

	b, err := os.ReadFile(stderr.Name())
	require.NoError(t, err)
	require.Contains(t, string(b), "Logging: enabled", "the boot log is written too")
	require.Contains(t, string(b), "bad xxxxx")
	require.NotContains(t, string(b), password)
}
