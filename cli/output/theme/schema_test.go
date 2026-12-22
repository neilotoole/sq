package theme_test

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/testh/proj"
)

var updateSchema = flag.Bool("update", false, "regenerate themes/theme.schema.json")

// TestSchema_upToDate checks that the committed theme JSON Schema matches
// the element registry. To regenerate after changing the registry, run
// with -update.
func TestSchema_upToDate(t *testing.T) {
	got, err := theme.Schema()
	require.NoError(t, err)

	path := filepath.Join(proj.Dir(), "themes", theme.SchemaFile)
	if *updateSchema {
		require.NoError(t, os.WriteFile(path, got, 0o600))
	}

	want, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(want), string(got), "run go test -update to regenerate %s", path)
}
