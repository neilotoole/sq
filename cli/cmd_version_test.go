package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ecnepsnai/osquery"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/cli/versioncheck"
	"github.com/neilotoole/sq/libsq/core/ioz"
)

func TestOSQuery(t *testing.T) {
	info, err := osquery.Get()
	require.NoError(t, err)

	t.Logf("%+v", info)
}

func TestCmdVersion(t *testing.T) {
	bi := buildinfo.Get()
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil)

	// --text
	err := tr.Exec("version", "--text")
	require.NoError(t, err)
	text := tr.Out.String()
	require.Contains(t, text, bi.Version)
	require.NotContains(t, text, "JSON Schema")

	tr = testrun.New(ctx, t, nil)
	err = tr.Exec("version", "--text", "--verbose")
	require.NoError(t, err)
	text = tr.Out.String()

	checkStringsFn := func(text string) {
		require.Contains(t, text, bi.Version)
		require.Contains(t, text, runtime.GOOS)
		require.Contains(t, text, runtime.GOARCH)
		require.Contains(t, text, bi.JSONSchema.Catalog)
	}
	checkStringsFn(text)
	require.Regexp(t, `(?s)Version:.*Latest version:.*JSON Schema revision:.*JSON Schema catalog:.*Host:`, text)

	// --json
	tr = testrun.New(ctx, t, nil)
	err = tr.Exec("version", "--json")
	require.NoError(t, err)
	text = tr.Out.String()
	checkStringsFn(text)
	require.Regexp(t, `(?s)"version".*"latest_version".*"jsonschema".*"host"`, text)

	m := map[string]any{}
	err = json.Unmarshal(tr.Out.Bytes(), &m)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"revision": bi.JSONSchema.Revision,
		"catalog":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/schemacatalog.json",
		"global": map[string]any{
			"error":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/error.schema.json",
			"config": "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/config.schema.json",
			"theme":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/theme.schema.json",
		},
	}, m["jsonschema"])
	require.Equal(t, runtime.GOOS, m["host"].(map[string]any)["platform"])

	// In test builds, Timestamp is zero (ldflags not set), so
	// the "timestamp" field should be omitted from JSON output.
	if bi.Timestamp.IsZero() {
		require.NotContains(t, text, "timestamp")
	}

	// --yaml
	tr = testrun.New(ctx, t, nil)
	err = tr.Exec("version", "--yaml")
	require.NoError(t, err)
	text = tr.Out.String()
	checkStringsFn(text)
	require.Regexp(t, `(?ms)^version:.*^latest_version:.*^jsonschema:.*^host:`, text)

	m = map[string]any{}
	err = ioz.UnmarshallYAML(tr.Out.Bytes(), &m)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"revision": bi.JSONSchema.Revision,
		"catalog":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/schemacatalog.json",
		"global": map[string]any{
			"error":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/error.schema.json",
			"config": "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/config.schema.json",
			"theme":  "https://sq.io/jsonschema/" + bi.JSONSchema.Revision + "/theme.schema.json",
		},
	}, m["jsonschema"])
	require.Equal(t, runtime.GOOS, m["host"].(map[string]any)["platform"])

	// In test builds, Timestamp is zero (ldflags not set), so
	// the "timestamp" field should be omitted from YAML output.
	if bi.Timestamp.IsZero() {
		require.NotContains(t, text, "timestamp")
	}
}

// setupVersionUpdateCheck makes the version check behave as in a release
// build installed from a release archive, with no CI envars set, and sets
// whether stdout is a terminal. It changes package-level state and envars,
// so callers can't run in parallel.
func setupVersionUpdateCheck(t *testing.T, version string, terminal bool) {
	t.Helper()

	oldVersion := buildinfo.Version
	buildinfo.Version = version
	t.Cleanup(func() { buildinfo.Version = oldVersion })

	t.Cleanup(cli.SetVersionIsTerminalForTest(func(io.Writer) bool { return terminal }))
	t.Cleanup(cli.SetVersionChannelForTest(versioncheck.ChannelUnknown))

	for _, name := range versioncheck.CIEnvars() {
		t.Setenv(name, "")
	}
}

// turnOnNotices sets version.notify in tr's config, and saves it, so that
// runs created from tr have it too.
func turnOnNotices(t *testing.T, tr *testrun.TestRun) {
	t.Helper()
	tr.Run.Config.Options[cli.OptVersionNotify.Key()] = true
	require.NoError(t, tr.Run.ConfigStore.Save(tr.Context, tr.Run.Config))
}

// fakeFetch returns a fetch func that returns version, and a func that
// reports how many times it was called.
func fakeFetch(version string) (fetch func(context.Context) (string, error), calls func() int) {
	var n atomic.Int32
	fetch = func(context.Context) (string, error) {
		n.Add(1)
		return version, nil
	}
	return fetch, func() int { return int(n.Load()) }
}

func TestCmdVersion_notify_default(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", true)
	ctx := context.Background()

	// The testrun's default fetch fails the test if it's called.
	for _, args := range [][]string{{"version"}, {"--version"}} {
		tr := testrun.New(ctx, t, nil)
		require.NoError(t, tr.Exec(args...))
		require.Equal(t, "sq v0.50.0\n", tr.Out.String())
	}

	for _, version := range []string{"v0.50.0", "v0.50.0-7-gabc1234"} {
		buildinfo.Version = version // setupVersionUpdateCheck restores it.
		tr := testrun.New(ctx, t, nil)
		require.NoError(t, tr.Exec("version", "--text", "--verbose"))
		require.Contains(t, tr.OutString(), "Latest version:        not checked\n")
		require.Contains(t, tr.OutString(), "Version notices:       off\n")
	}
}

// TestCmdVersion_notify_oldOption verifies that a saved update.check, from an
// older sq, has no effect, and that the next save drops it.
func TestCmdVersion_notify_oldOption(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", true)
	ctx := context.Background()

	for _, val := range []bool{true, false} {
		t.Run(strconv.FormatBool(val), func(t *testing.T) {
			tr := testrun.New(ctx, t, nil)
			require.NoError(t, tr.Exec("config", "set", "monochrome", "true"))

			// Edit the file, because saving config would drop the old option.
			cfgPath := filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml")
			data, err := os.ReadFile(cfgPath)
			require.NoError(t, err)
			require.Contains(t, string(data), "options:\n")
			edited := strings.Replace(string(data), "options:\n", fmt.Sprintf("options:\n  update.check: %v\n", val), 1)
			require.NoError(t, os.WriteFile(cfgPath, []byte(edited), 0o600))

			tr = testrun.New(ctx, t, tr)
			require.Contains(t, tr.Run.Config.Options, "update.check")
			require.NoError(t, tr.Exec("version", "--text"))
			require.Equal(t, "sq v0.50.0\n", tr.Out.String())

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "set", "monochrome", "false"))
			data, err = os.ReadFile(cfgPath)
			require.NoError(t, err)
			require.NotContains(t, string(data), "update.check")
		})
	}
}

func TestCmdVersion_updateCheck_terminal(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", true)
	ctx := context.Background()

	tr := testrun.New(ctx, t, nil)
	turnOnNotices(t, tr)
	fetch, calls := fakeFetch("0.60.0")
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, 1, calls())
	require.Contains(t, tr.OutString(), "sq v0.50.0")
	require.Contains(t, tr.OutString(), "Update available: v0.60.0")

	// The second run uses the cache from the first, so it makes no request.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--text"))
	require.Contains(t, tr.OutString(), "Update available: v0.60.0")

	// JSON and YAML never make a request, and don't report the cached result.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--json"))
	require.Contains(t, tr.OutString(), `"latest_version": null`)

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--yaml"))
	require.Contains(t, tr.OutString(), "latest_version: null\n")
}

func TestCmdVersion_updateCheck_piped(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", false)
	ctx := context.Background()

	tr := testrun.New(ctx, t, nil)
	turnOnNotices(t, tr)
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, "sq v0.50.0\n", tr.Out.String())

	tr = testrun.New(ctx, t, nil)
	turnOnNotices(t, tr)
	require.NoError(t, tr.Exec("version", "--json"))
	require.Contains(t, tr.OutString(), `"latest_version": null`)

	tr = testrun.New(ctx, t, nil)
	turnOnNotices(t, tr)
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Version notices:       off (output is not a terminal)")
}

// TestCmdVersion_notify_stderrRedirected verifies that "sq version" checks if
// only stderr is redirected, unlike other commands.
func TestCmdVersion_notify_stderrRedirected(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", false)

	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	tr.Run.UpdateChecker.Fetch, _ = fakeFetch("0.60.0")
	stdout := tr.Run.Stdout
	t.Cleanup(cli.SetVersionIsTerminalForTest(func(w io.Writer) bool { return w == stdout }))
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, "sq v0.50.0    Update available: v0.60.0\n", tr.Out.String())
}

func TestCmdVersion_updateCheck_ci(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", true)
	t.Setenv("CI", "true")

	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, "sq v0.50.0\n", tr.Out.String())

	tr = testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Version notices:       off (CI)")
}

func TestCmdVersion_updateCheck_off(t *testing.T) {
	ctx := context.Background()

	t.Run("dev_build", func(t *testing.T) {
		setupVersionUpdateCheck(t, "v0.58.2-7-gabc1234", true)

		tr := testrun.New(ctx, t, nil)
		turnOnNotices(t, tr)
		require.NoError(t, tr.Exec("version", "--text", "--verbose"))
		require.Contains(t, tr.OutString(), "Version notices:       off (development build)")
		require.Contains(t, tr.OutString(), "Latest version:        not checked\n")
	})
}

func TestCmdVersion_updateCheck_cached(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", false)
	ctx := context.Background()

	// A successful lookup is cached.
	tr := testrun.New(ctx, t, nil)
	turnOnNotices(t, tr)
	tr.Run.UpdateChecker.Fetch, _ = fakeFetch("0.60.0")
	require.NoError(t, tr.Exec("version", "--check"))

	// Without a terminal, verbose output shows the cached release.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Latest version:        v0.60.0 available\n")
	require.Contains(t, tr.OutString(), "Version notices:       off (output is not a terminal)")

	// Other output has only the running version, for scripts that parse it.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--text"))
	require.Equal(t, "sq v0.50.0\n", tr.Out.String())

	// A development build shows the cached release too.
	buildinfo.Version = "v0.60.0-7-gabc1234" // setupVersionUpdateCheck restores it.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Latest version:        v0.60.0\n")
	require.Contains(t, tr.OutString(), "Version notices:       off (development build)")
	buildinfo.Version = "v0.50.0"

	// If notices are turned off, the cached release isn't shown.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "version.notify", "false"))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Latest version:        not checked\n")
	require.Contains(t, tr.OutString(), "Version notices:       off\n")
}

func TestCmdVersion_updateCheck_homebrew(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", true)
	t.Cleanup(cli.SetVersionChannelForTest(versioncheck.ChannelHomebrew))

	tr := testrun.New(context.Background(), t, nil)
	turnOnNotices(t, tr)
	fetch, calls := fakeFetch("0.58.2")
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Equal(t, 1, calls())
	got := tr.OutString()
	require.Contains(t, got, "Latest version:        v0.58.2 available")
	require.Contains(t, got, "Upgrade:               brew upgrade sq")
	require.Contains(t, got, "Version notices:       on")
}

// TestCmdVersion_notify_channels verifies that notices work however sq was
// installed, including where sq used to never check.
func TestCmdVersion_notify_channels(t *testing.T) {
	testCases := []struct {
		channel     versioncheck.Channel
		wantUpgrade string
	}{
		{
			channel:     versioncheck.ChannelImage,
			wantUpgrade: "Upgrade:               docker pull ghcr.io/neilotoole/sq\n",
		},
		{
			channel:     versioncheck.ChannelApt,
			wantUpgrade: "Upgrade:               sudo apt update && sudo apt install --only-upgrade sqio\n",
		},
		{channel: versioncheck.ChannelNix}, // There's no upgrade hint for Nix.
	}

	for _, tc := range testCases {
		t.Run(string(tc.channel), func(t *testing.T) {
			setupVersionUpdateCheck(t, "v0.50.0", true)
			t.Cleanup(cli.SetVersionChannelForTest(tc.channel))

			tr := testrun.New(context.Background(), t, nil)
			turnOnNotices(t, tr)
			tr.Run.UpdateChecker.Fetch, _ = fakeFetch("0.60.0")
			require.NoError(t, tr.Exec("version", "--text", "--verbose"))
			got := tr.OutString()
			require.Contains(t, got, "Latest version:        v0.60.0 available\n")
			require.Contains(t, got, "Version notices:       on\n")
			if tc.wantUpgrade == "" {
				require.NotContains(t, got, "Upgrade:")
			} else {
				require.Contains(t, got, tc.wantUpgrade)
			}
		})
	}
}

func TestCmdVersion_check(t *testing.T) {
	// --check looks up the latest release even when piped, and with notices off.
	setupVersionUpdateCheck(t, "v0.50.0", false)

	tr := testrun.New(context.Background(), t, nil)
	fetch, calls := fakeFetch("0.60.0")
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--check", "--json"))
	require.Equal(t, 1, calls())
	require.Equal(t, "v0.60.0", tr.JQ(".latest_version"))

	tr = testrun.New(context.Background(), t, nil)
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--check", "--yaml"))
	require.Contains(t, tr.OutString(), "latest_version: v0.60.0\n")

	// Notices are still reported as off.
	tr = testrun.New(context.Background(), t, nil)
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--check", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Latest version:        v0.60.0 available")
	require.Contains(t, tr.OutString(), "Version notices:       off\n")
}

func TestCmdVersion_check_upToDate(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.60.0", false)
	ctx := context.Background()
	fetch, _ := fakeFetch("0.60.0")

	tr := testrun.New(ctx, t, nil)
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--check", "--text"))
	require.Equal(t, "sq v0.60.0    Latest version\n", tr.Out.String())

	tr = testrun.New(ctx, t, nil)
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--check", "--json"))
	require.Equal(t, "v0.60.0", tr.JQ(".latest_version"))

	// A development build that's ahead of the latest release isn't the latest.
	buildinfo.Version = "v0.60.0-7-gabc1234" // setupVersionUpdateCheck restores it.
	tr = testrun.New(ctx, t, nil)
	tr.Run.UpdateChecker.Fetch = fetch
	require.NoError(t, tr.Exec("version", "--check", "--text"))
	require.Equal(t, "sq v0.60.0-7-gabc1234    Latest version: v0.60.0\n", tr.Out.String())
}

// TestCmdVersion_notify_failed verifies that a failed lookup isn't reported as
// "not checked", including later that day, when sq doesn't try again.
func TestCmdVersion_notify_failed(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", true)
	ctx := context.Background()

	tr := testrun.New(ctx, t, nil)
	turnOnNotices(t, tr)
	tr.Run.UpdateChecker.Fetch = func(context.Context) (string, error) { return "", errors.New("offline") }
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Latest version:        unknown\n")

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("version", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Latest version:        unknown\n")
}

func TestCmdVersion_check_error(t *testing.T) {
	setupVersionUpdateCheck(t, "v0.50.0", true)
	ctx := context.Background()

	// A successful lookup is cached.
	tr := testrun.New(ctx, t, nil)
	tr.Run.UpdateChecker.Fetch, _ = fakeFetch("0.60.0")
	require.NoError(t, tr.Exec("version", "--check"))

	// If a later lookup fails, the cached result isn't used.
	boom := errors.New("boom")
	tr = testrun.New(ctx, t, tr)
	tr.Run.UpdateChecker.Fetch = func(context.Context) (string, error) { return "", boom }
	require.ErrorIs(t, tr.Exec("version", "--check", "--json"), boom)
	require.Empty(t, tr.Out.String())
}

func TestCmdVersion_checkFalse(t *testing.T) {
	// --check=false is the same as no --check: no request by default.
	setupVersionUpdateCheck(t, "v0.50.0", true)

	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("version", "--check=false", "--text", "--verbose"))
	require.Contains(t, tr.OutString(), "Version notices:       off\n")
	require.Contains(t, tr.OutString(), "Latest version:        not checked\n")
}
