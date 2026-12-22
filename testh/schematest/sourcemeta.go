// Package schematest checks command output with an independent JSON Schema validator.
package schematest

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Check validates one document against the given schema in full mode.
type Check func(t *testing.T, schema string, data []byte, valid bool)

// Sourcemeta checks the pinned CLI once per suite. Ordinary Go tests need no Bun.
func Sourcemeta(t *testing.T, root string) Check {
	t.Helper()
	if os.Getenv("SQ_TEST_JSONSCHEMA_FULL") != "1" {
		return func(*testing.T, string, []byte, bool) {}
	}

	const cli = "./node_modules/@sourcemeta/jsonschema/npm/cli.js"
	require.FileExists(t, filepath.Join(root, cli), "run make deps")
	manifest, err := os.ReadFile(filepath.Join(root, "package.json"))
	require.NoError(t, err)
	var pkg struct {
		DevDependencies map[string]string `json:"devDependencies"`
	}
	require.NoError(t, json.Unmarshal(manifest, &pkg))
	cmd := exec.CommandContext(t.Context(), "bun", "run", "--bun", cli, "version")
	cmd.Dir = root
	version, err := cmd.Output()
	require.NoError(t, err)
	require.Equal(t, pkg.DevDependencies["@sourcemeta/jsonschema"], strings.TrimSpace(string(version)), "run make deps")

	return func(t *testing.T, schema string, data []byte, valid bool) {
		t.Helper()
		path, err := filepath.Abs(schema)
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), "bun", "run", "--bun", cli, "validate", path, "-")
		cmd.Dir = root
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.CombinedOutput()
		if valid {
			require.NoError(t, err, "Sourcemeta %s: %s", schema, out)
			return
		}
		// Syntax errors, missing files and compilation errors are not rejections.
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit, "Sourcemeta accepted invalid input for %s", schema)
		require.Equal(t, 2, exit.ExitCode(), "%s: %s", schema, out)
		require.Contains(t, string(out), "Schema validation failure")
	}
}
