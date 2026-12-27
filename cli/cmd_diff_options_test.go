package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDiffUsesBaseConfigOptions verifies that sq diff applies base config
// options to its sources. See #1687.
func TestDiffUsesBaseConfigOptions(t *testing.T) {
	dir := tu.TempDir(t)
	c1 := filepath.Join(dir, "c1.csv")
	c2 := filepath.Join(dir, "c2.csv")
	require.NoError(t, os.WriteFile(c1, []byte("x\na\nb\n"), 0o600))
	require.NoError(t, os.WriteFile(c2, []byte("y\na\nc\n"), 0o600))

	tr := testrun.New(t.Context(), t, nil).Hush()
	tr.Run.Config.Options = options.Options{"ingest.header": true}
	tr.Add(
		source.Source{Handle: "@c1", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, c1)},
		source.Source{Handle: "@c2", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, c2)},
	)

	err := tr.Reset().Exec("diff", "--data", "@c1.data", "@c2.data")
	require.Equal(t, 1, errz.ExitCode(err), "diff should report differences")
	out := tr.Out.String()
	require.Contains(t, out, "-b")
	require.Contains(t, out, "+c")
	require.NotContains(t, out, "-x")
	require.NotContains(t, out, "+y")
}
