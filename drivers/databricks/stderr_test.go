package databricks_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestStderr_NoLibraryLines builds the sq binary and runs a failing query
// against Databricks, to check that databricks-sql-go's zerolog output
// doesn't reach stderr. It's read-only: the query fails.
func TestStderr_NoLibraryLines(t *testing.T) {
	tu.SkipShort(t, true)
	_, skip, err := dbxfixture.LoadConfig()
	require.NoError(t, dbxfixture.Redact(err))
	if skip != "" {
		t.Skip(skip)
	}

	dir := tu.TempDir(t)
	bin := filepath.Join(dir, "sq")
	build := exec.Command("go", "build", "-o", bin, "github.com/neilotoole/sq")
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))

	// Write a config file with the source. The location isn't passed on
	// the command line.
	loc, err := json.Marshal(os.Getenv(dbxfixture.EnvVar))
	require.NoError(t, err)
	cfgDir := filepath.Join(dir, "config")
	require.NoError(t, os.Mkdir(cfgDir, 0o700))
	yml := "config.version: v0.54.0\noptions: {}\ncollection:\n  active.source: \"" +
		sakila.DBX + "\"\n  active.group: \"\"\n  scratch: \"\"\n  sources:\n  - handle: \"" +
		sakila.DBX + "\"\n    driver: databricks\n    location: " + string(loc) + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "sq.yml"), []byte(yml), 0o600))

	cmd := exec.Command(bin, "sql", "--src", sakila.DBX, "SELECT * FROM no_such_table")
	cmd.Env = append(os.Environ(), config.EnvarConfig+"="+cfgDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	require.Error(t, err)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.NotZero(t, exitErr.ExitCode())

	require.NotEmpty(t, stderr.String(), "sq's own error should be on stderr")
	require.False(t, strings.Contains(stderr.String(), `"level":`), "stderr contains a log record")
	require.False(t, strings.Contains(stderr.String(), "dapi"), "stderr contains a token")
}
