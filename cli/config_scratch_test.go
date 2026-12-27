package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestConfig_ScratchIgnored verifies that the scratch setting that older
// versions of sq wrote to the config is ignored, even if it names a source,
// that sq ls doesn't show it, and that the next save removes it (gh2353).
func TestConfig_ScratchIgnored(t *testing.T) {
	t.Parallel()

	dir := tu.TempDir(t)
	csvPath := filepath.Join(dir, "a.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("id\n1\n2\n"), 0o600))
	dbPath := filepath.Join(dir, "scratch.db")

	for _, handle := range []string{"@db", "@missing", ""} {
		tr := testrun.New(t.Context(), t, nil).Hush().Add(
			source.Source{Handle: "@csv", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, csvPath)},
			source.Source{Handle: "@db", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(dbPath))},
		)
		cfgPath := tr.Run.ConfigStore.(*yamlstore.Store).Path
		saved, err := os.ReadFile(cfgPath)
		require.NoError(t, err)
		require.NotContains(t, string(saved), "scratch:")

		const collection = "collection:\n"
		require.Contains(t, string(saved), collection)
		old := strings.Replace(string(saved), collection, collection+"  scratch: \""+handle+"\"\n", 1)
		require.NoError(t, os.WriteFile(cfgPath, []byte(old), 0o600))

		// Querying the same document twice failed if it was ingested into a
		// source that belongs to the user (gh1798).
		for range 2 {
			require.NoError(t, tr.Reset().Exec("@csv.data | count", "--csv", "--no-header"))
			require.Equal(t, "2\n", tr.Out.String())
		}
		require.NoFileExists(t, dbPath)

		require.NoError(t, tr.Reset().Exec("ls", "--json"))
		require.NotContains(t, tr.Out.String(), `"scratch"`)

		require.NoError(t, tr.Reset().Exec("src", "@db"))
		saved, err = os.ReadFile(cfgPath)
		require.NoError(t, err)
		require.NotContains(t, string(saved), "scratch:")
	}
}
