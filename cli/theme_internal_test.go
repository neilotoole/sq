package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDiscoveryBackground checks the background used for JSON Schema and
// JSON help output, which never queries the terminal: a theme with colors
// for one background uses that background, and otherwise COLORFGBG decides,
// defaulting to dark.
func TestDiscoveryBackground(t *testing.T) {
	t.Parallel()

	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lightonly.yml"),
		[]byte("light:\n  styles:\n    header: { fg: blue }\n"), 0o600))
	load := func(name string) *theme.Theme {
		th, err := theme.NewLoader(dir).Load(name)
		require.NoError(t, err)
		return th
	}
	pinnedLight := load("lightonly")

	for _, tc := range []struct {
		name      string
		th        *theme.Theme
		colorfgbg string
		want      theme.Background
	}{
		{"pinned dark ignores COLORFGBG", load("nord"), "0;15", theme.Dark},
		{"pinned light ignores COLORFGBG", pinnedLight, "15;0", theme.Light},
		{"COLORFGBG light", load("github"), "0;15", theme.Light},
		{"COLORFGBG dark", load("github"), "15;0", theme.Dark},
		{"no COLORFGBG", load("github"), "", theme.Dark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			getenv := func(key string) string {
				if key == "COLORFGBG" {
					return tc.colorfgbg
				}
				return ""
			}
			require.Equal(t, tc.want, discoveryBackground(tc.th, getenv))
		})
	}
}
