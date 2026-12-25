//go:build !windows

package theme

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// TestLoader_fifo checks that a named pipe in the user themes dir is
// skipped, rather than read, which would block with no writer. It also
// doesn't take precedence over a .yaml file of the same name.
func TestLoader_fifo(t *testing.T) {
	t.Parallel()
	dir := tu.TempDir(t)
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "demo.yml"), 0o600))
	writeFile(t, dir, "demo.yaml", "title: Demo\n")

	entries, err := NewLoader(dir).List()
	require.NoError(t, err)
	flags := map[string]string{}
	var user []string
	for _, e := range entries {
		if e.Flag != "" {
			flags[e.Name] = e.Flag
		} else if !e.Builtin {
			user = append(user, filepath.Base(e.Path))
		}
	}
	require.Equal(t, "skipped: not a regular file", flags["demo.yml"])
	require.Equal(t, []string{"demo.yaml"}, user)
}
