//go:build !windows

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/testh/tu"
)

// sqTempDirs returns the per-process temp dirs that sq left in tmpDir.
func sqTempDirs(t *testing.T, tmpDir string) []string {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(tmpDir, filepath.Base(files.DefaultTempDir()), "*", "files_*"))
	require.NoError(t, err)
	return matches
}

func TestDiffFailedSecretReadExitCode(t *testing.T) {
	t.Parallel()

	tmpDir := tu.TempDir(t)
	const stub = "#!/bin/sh\necho 'mock sign-in failure' >&2\nexit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "op"), []byte(stub), 0o700))

	cmd := newSQCmd(t, tmpDir, "", "add", "--skip-verify", "--driver=sqlite3",
		"--handle=@src", "op://Private/test/dsn")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	cmd = newSQCmd(t, tmpDir, "", "diff", "--schema", "@src", "@src")
	cmd.Env = append(cmd.Env, "PATH="+tmpDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err = cmd.CombinedOutput()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Contains(t, string(out), "mock sign-in failure")
	require.Equal(t, 2, exitErr.ExitCode())
}

// TestBrokenPipe verifies that when the reader of sq's stdout goes away, as in
// "sq ... | head", sq removes its temp dir, prints nothing, and is killed by
// SIGPIPE, the same exit that the shell saw before sq handled SIGPIPE.
func TestBrokenPipe(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		// setup, if non-nil, is run (by sq, with stdout open) before args.
		// "{tmp}" in it is replaced by the test's temp dir.
		setup []string
		args  []string
	}{
		{name: "query", args: []string{"--ingest.driver=csv", "--csv", ".data"}},
		// Help is written by cobra, not by sq's output writers.
		{name: "help", args: []string{"--help"}},
		{name: "completion", args: []string{"completion", "bash"}},
		// The second row never arrives: the query is blocked counting an
		// endless series when the write of the first row fails. sq must
		// cancel the query rather than wait for that row.
		{name: "query_blocked", args: []string{
			"--ingest.driver=csv", "--csv", "sql",
			`SELECT 1 AS x UNION ALL SELECT count(*) FROM
(WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT n FROM c)`,
		}},
		// Ping writes its result, then fails because the source is missing:
		// the closed stdout must take precedence over that error.
		{
			name:  "ping_fails",
			setup: []string{"add", "--driver=sqlite3", "--handle=@missing", "{tmp}/no-such-dir/x.db"},
			args:  []string{"ping", "@missing"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := tu.TempDir(t)
			stdin := "a,b\n1,2\n"
			if tc.setup != nil {
				args := make([]string, len(tc.setup))
				for i, arg := range tc.setup {
					args[i] = strings.ReplaceAll(arg, "{tmp}", tmpDir)
				}
				setup := newSQCmd(t, tmpDir, "", args...)
				out, err := setup.CombinedOutput()
				require.NoError(t, err, string(out))
				stdin = ""
			}

			cmd := newSQCmd(t, tmpDir, stdin, tc.args...)
			r, w, err := os.Pipe()
			require.NoError(t, err)
			cmd.Stdout = w
			stderr := &bytes.Buffer{}
			cmd.Stderr = stderr

			// Close the read end before sq starts, so the pipe has no reader
			// at all, and sq's first write to stdout fails.
			require.NoError(t, r.Close())
			require.NoError(t, cmd.Start())
			require.NoError(t, w.Close())

			// If sq hangs, kill it: the test then fails on the signal.
			timer := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
			defer timer.Stop()

			err = cmd.Wait()
			exitErr, ok := errors.AsType[*exec.ExitError](err)
			require.True(t, ok, "want *exec.ExitError, got: %v, stderr: %s", err, stderr.String())
			ws, ok := exitErr.Sys().(syscall.WaitStatus)
			require.True(t, ok)
			require.True(t, ws.Signaled(), "want killed by signal, got: %v, stderr: %s", err, stderr.String())
			require.Equal(t, syscall.SIGPIPE, ws.Signal())
			require.Empty(t, stderr.String())
			require.Empty(t, sqTempDirs(t, tmpDir))
		})
	}
}

// TestSIGTERM verifies that sq handles SIGTERM like an interrupt: it cancels
// the command, removes its temp dir, and exits 1.
func TestSIGTERM(t *testing.T) {
	t.Parallel()

	tmpDir := tu.TempDir(t)
	// The query runs until canceled.
	const query = `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c)
SELECT count(*) FROM c, data`
	cmd := newSQCmd(t, tmpDir, "a,b\n1,2\n", "--ingest.driver=csv", "sql", query)
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	require.NoError(t, cmd.Start())

	// sq creates its temp dir after it starts listening for signals. The
	// limit is generous: a race-enabled binary on a loaded machine can take
	// tens of seconds to start.
	require.Eventually(t, func() bool {
		return len(sqTempDirs(t, tmpDir)) > 0
	}, 2*time.Minute, 10*time.Millisecond, "sq did not create its temp dir")
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))

	// sq gives up on a graceful shutdown after 2s, so log how long it took,
	// as evidence if this test ever fails with "hard shutdown (timeout)".
	start := time.Now()
	err := cmd.Wait()
	t.Logf("sq exited %s after SIGTERM", time.Since(start))
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok, "want *exec.ExitError, got: %v", err)
	require.Equal(t, 1, exitErr.ExitCode(), "stderr: %s", stderr.String())
	require.Equal(t, "sq: canceled\n", stderr.String())
	require.Empty(t, sqTempDirs(t, tmpDir))
}

// TestInterruptIdleStdin verifies that an interrupt ends sq promptly while it
// waits for more input from a pipe whose writer is still running (gh2310).
// The same goes for a piped password (gh2321).
func TestInterruptIdleStdin(t *testing.T) {
	t.Parallel()

	// Each input is shorter than the ingest sample, so that sq is still
	// reading the sample when it's interrupted.
	testCases := []struct {
		name  string
		input string
		args  []string
	}{
		{"json", `[{"a":1},{"a":2}`, []string{"--ingest.driver=json", ".data"}},
		{"jsonl", "{\"a\":1}\n{\"a\":2}\n", []string{"--ingest.driver=jsonl", ".data"}},
		{"jsona", "[1]\n[2]\n", []string{"--ingest.driver=jsona", ".data"}},
		{"csv", "a,b\n1,2\n", []string{"--ingest.driver=csv", ".data"}},
		{"xlsx", "PK\x03\x04", []string{"--ingest.driver=xlsx", ".data"}},
		{"detect_type", "a,b\n1,2\n", []string{".data"}},
		// Enough input that only the CSV detector is still reading.
		{"detect_type_csv", "a,b\n" + strings.Repeat("1,"+strings.Repeat("x", 2000)+"\n", 70), []string{".data"}},
		{"add_password", "secret", []string{"add", "postgres://alice@localhost/db", "--skip-verify", "-p"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := tu.TempDir(t)
			cmd := newSQCmd(t, tmpDir, "", tc.args...)
			cmd.Stdin = nil // Use StdinPipe instead.
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			defer stdin.Close()
			stderr := &bytes.Buffer{}
			cmd.Stderr = stderr
			require.NoError(t, cmd.Start())
			_, err = stdin.Write([]byte(tc.input))
			require.NoError(t, err)

			require.Eventually(t, func() bool {
				return len(sqTempDirs(t, tmpDir)) > 0
			}, 2*time.Minute, 10*time.Millisecond, "sq did not create its temp dir")
			// Give sq time to read the input and wait for more.
			time.Sleep(500 * time.Millisecond)
			require.NoError(t, cmd.Process.Signal(os.Interrupt))

			start := time.Now()
			err = cmd.Wait()
			t.Logf("sq exited %s after the interrupt", time.Since(start))
			exitErr, ok := errors.AsType[*exec.ExitError](err)
			require.True(t, ok, "want *exec.ExitError, got: %v", err)
			require.Equal(t, 1, exitErr.ExitCode(), "stderr: %s", stderr.String())
			require.Equal(t, "sq: canceled\n", stderr.String())
			require.Empty(t, sqTempDirs(t, tmpDir))
		})
	}
}
