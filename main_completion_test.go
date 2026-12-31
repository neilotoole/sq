package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// envarRunMain, when set, makes the test binary run sq's main function
// instead of the tests, so that a test can run sq as a child process.
const envarRunMain = "SQ_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(envarRunMain) != "" {
		if os.Getenv(envarStubHold) != "" {
			execute = executeStub
		}
		main()
		os.Exit(0)
	}

	os.Exit(m.Run())
}

// newSQCmd returns a command that runs this test binary as sq with args,
// with stdin as its input. Its config, cache and temp dirs are in tmpDir.
func newSQCmd(t *testing.T, tmpDir, stdin string, args ...string) *exec.Cmd {
	t.Helper()

	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, args...)
	// Drop SQ_ROOT: the test harness, which is in this binary too, warns on
	// stderr if it's set. Drop the color envars, so stderr is plain text.
	env := slices.DeleteFunc(cmd.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "SQ_ROOT", "FORCE_COLOR", "NO_COLOR":
			return true
		default:
			return false
		}
	})
	cacheDir := filepath.Join(tmpDir, "cache")
	configDir := filepath.Join(tmpDir, "config")
	env = append(env,
		envarRunMain+"=1",
		"HOME="+tmpDir,
		"XDG_CACHE_HOME="+cacheDir,
		"XDG_CONFIG_HOME="+configDir,
		"SQ_CONFIG="+filepath.Join(tmpDir, "sqconfig"),
		"SQ_LOG=false",
		"TMPDIR="+tmpDir,
		// Windows uses these envars for the same directories.
		"USERPROFILE="+tmpDir,
		"LOCALAPPDATA="+cacheDir,
		"APPDATA="+configDir,
		"TMP="+tmpDir,
		"TEMP="+tmpDir,
	)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	return cmd
}

func TestCompletionFlagDiagnostics(t *testing.T) {
	t.Parallel()

	const secret = "synthetic-completion-secret"
	for _, mode := range []string{"__complete", "__completeNoDesc"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			for _, tc := range []struct {
				name string
				args []string
				want string
			}{
				{
					name: "invalid_value",
					args: []string{
						"config", "keyring", "create", "synthetic/key", secret,
						"--monochrome=" + secret, "",
					},
					want: "invalid value for --monochrome",
				},
				{
					name: "unknown_flag",
					args: []string{
						"--monochrome", "add", "postgres://user:" + secret + "@example.invalid/db",
						"--" + secret + "=value", "",
					},
					want: "unknown flag",
				},
				{
					name: "unknown_flag_at_cursor",
					args: []string{"add", "--" + secret + "=value"},
					want: "unknown flag",
				},
				{
					name: "invalid_value_before_flag_prefix",
					args: []string{"add", "--monochrome=" + secret, "--dr"},
					want: "invalid value for --monochrome",
				},
				{
					name: "missing_value",
					args: []string{"add", "postgres://user:" + secret + "@example.invalid/db", "--driver", "-"},
					want: "missing value for --driver",
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()

					tmpDir := tu.TempDir(t)
					debugFile := filepath.Join(tmpDir, "completion.log")
					cmd := newSQCmd(t, tmpDir, "", append([]string{mode}, tc.args...)...)
					cmd.Env = append(cmd.Env, "BASH_COMP_DEBUG_FILE="+debugFile)
					var stderr bytes.Buffer
					cmd.Stderr = &stderr
					out, err := cmd.Output()
					require.NoError(t, err, stderr.String())
					require.Equal(t, ":0\n", string(out))
					debugLog, err := os.ReadFile(debugFile)
					require.NoError(t, err)
					for _, diagnostic := range []string{stderr.String(), string(debugLog)} {
						require.NotContains(t, diagnostic, secret)
						require.NotContains(t, diagnostic, "synthetic/key")
						require.Contains(t, diagnostic, tc.want)
					}
				})
			}
		})
	}
}

func TestCompletionFlagDiagnostics_success(t *testing.T) {
	t.Parallel()

	for mode, candidate := range map[string]string{
		"__complete":       "inspect\tInspect data source schema and stats",
		"__completeNoDesc": "inspect",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			tmpDir := tu.TempDir(t)
			debugFile := filepath.Join(tmpDir, "completion.log")
			complete := func(args ...string) string {
				t.Helper()
				cmd := newSQCmd(t, tmpDir, "", append([]string{mode}, args...)...)
				cmd.Env = append(cmd.Env, "BASH_COMP_DEBUG_FILE="+debugFile, "SQ_COMPLETION_DESCRIPTIONS=true")
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				require.NoError(t, err, stderr.String())
				require.Equal(t, "Completion ended with directive: ShellCompDirectiveNoFileComp\n", stderr.String())
				choices, ok := strings.CutSuffix(string(out), ":4\n")
				require.True(t, ok, "stdout: %q", out)
				return choices
			}

			require.Equal(t, candidate+"\n", complete("--monochrome=true", "insp"))
			driverFlag := "--driver"
			if mode == "__complete" {
				driverFlag += "\tExplicitly specify driver to use"
			}
			bare := complete("add", "--dr")
			require.Contains(t, strings.Split(bare, "\n"), driverFlag)
			require.Equal(t, bare, complete("add", "--monochrome", "--dr"))
			separate := complete("add", "--driver", "po")
			require.Contains(t, strings.Split(separate, "\n"), "postgres")
			require.Equal(t, separate, complete("add", "--driver=po"))
			require.Empty(t, complete("help", "--", "--synthetic-operand=value"))
			require.NoFileExists(t, debugFile)
		})
	}
}

func TestCompletionFlagDiagnostics_normalCLI(t *testing.T) {
	t.Parallel()

	tmpDir := tu.TempDir(t)
	debugFile := filepath.Join(tmpDir, "completion.log")
	cmd := newSQCmd(t, tmpDir, "", "version", "--monochrome=invalid-bool")
	cmd.Env = append(cmd.Env, "BASH_COMP_DEBUG_FILE="+debugFile)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_, err := cmd.Output()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, 1, exitErr.ExitCode())
	require.Contains(t, stderr.String(), `invalid argument "invalid-bool" for "-M, --monochrome" flag`)
	require.NoFileExists(t, debugFile)
}
