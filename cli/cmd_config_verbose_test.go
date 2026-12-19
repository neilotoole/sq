package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	yaml "gopkg.in/yaml.v3"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh/tu"
)

// TestConfigVerboseIsSet verifies that verbose output reports is_set only for
// an option that is explicitly present in the config, and not for an option
// that sq supplies from its default.
// See https://github.com/neilotoole/sq/issues/2061.
func TestConfigVerboseIsSet(t *testing.T) {
	t.Setenv(config.EnvarConfigDir, tu.TempDir(t))
	t.Setenv(config.EnvarLogEnabled, "false")

	ctx := context.Background()
	key := driver.OptConnMaxOpen.Key()

	exec := func(args ...string) string {
		buf := &bytes.Buffer{}
		require.NoError(t, cli.Execute(ctx, os.Stdin, buf, os.Stderr, args))
		return buf.String()
	}

	verboseJSON := func(args ...string) map[string]any {
		out := exec(append(args, "--json", "-v")...)
		m := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(out), &m), "output: %s", out)
		return m
	}

	verboseYAML := func(args ...string) map[string]any {
		out := exec(append(args, "--yaml", "-v")...)
		m := map[string]any{}
		require.NoError(t, yaml.Unmarshal([]byte(out), &m), "output: %s", out)
		return m
	}

	// An option that was never set is not "set", although sq reports the
	// default value for it.
	got := verboseJSON("config", "get", key)
	require.Equal(t, false, got["is_set"], "get on unset option: %v", got)
	require.EqualValues(t, 0, got["value"], "get on unset option: %v", got)

	got = verboseYAML("config", "get", key)
	require.Equal(t, false, got["is_set"], "get on unset option (yaml): %v", got)

	// An option that was explicitly set is "set".
	got = verboseJSON("config", "set", key, "6")
	require.Equal(t, true, got["is_set"], "set: %v", got)
	require.EqualValues(t, 6, got["value"], "set: %v", got)

	got = verboseJSON("config", "get", key)
	require.Equal(t, true, got["is_set"], "get on set option: %v", got)

	// After the option is deleted it is no longer set, even though the
	// effective value falls back to the default.
	got = verboseJSON("config", "set", "-D", key)
	require.Equal(t, false, got["is_set"], "unset: %v", got)
	require.EqualValues(t, 0, got["value"], "unset: %v", got)

	got = verboseJSON("config", "get", key)
	require.Equal(t, false, got["is_set"], "get after unset: %v", got)

	got = verboseYAML("config", "get", key)
	require.Equal(t, false, got["is_set"], "get after unset (yaml): %v", got)
}
