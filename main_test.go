//go:build !windows

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// envarRunMain, when set, makes the test binary run sq's main function
// instead of the tests, so that a test can run sq as a child process.
const envarRunMain = "SQ_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(envarRunMain) != "" {
		main()
		os.Exit(0)
	}

	os.Exit(m.Run())
}

// newSQCmd returns a command that runs this test binary as sq with args,
// with stdin as its input. Its config, cache and temp dirs are in tmpDir.
func newSQCmd(t *testing.T, tmpDir, stdin string, args ...string) *exec.Cmd {
	t.Helper()

	cmd := exec.Command(os.Args[0], args...)
	// Drop SQ_ROOT: the test harness, which is in this binary too, warns on
	// stderr if it's set. Drop the color envars, so stderr is plain text.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		for _, name := range []string{"SQ_ROOT", "FORCE_COLOR", "NO_COLOR"} {
			if strings.HasPrefix(kv, name+"=") {
				return true
			}
		}
		return false
	})
	env = append(env,
		envarRunMain+"=1",
		"HOME="+tmpDir,
		"XDG_CACHE_HOME="+filepath.Join(tmpDir, "cache"),
		"XDG_CONFIG_HOME="+filepath.Join(tmpDir, "config"),
		"SQ_CONFIG="+filepath.Join(tmpDir, "sqconfig"),
		"TMPDIR="+tmpDir,
	)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	return cmd
}

// sqTempDirs returns the per-process temp dirs that sq left in tmpDir.
func sqTempDirs(t *testing.T, tmpDir string) []string {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(tmpDir, "sq", "*", "files_*"))
	require.NoError(t, err)
	return matches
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
