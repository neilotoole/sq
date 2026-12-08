package tu

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestInFreshProcess verifies that InFreshProcess runs the test body in a
// subprocess, and returns false in the parent only after the subprocess has
// run it.
func TestInFreshProcess(t *testing.T) {
	const envMarker = "SQ_TEST_FRESH_PROCESS_MARKER"

	// The parent picks the marker path; the subprocess inherits it.
	marker := os.Getenv(envMarker)
	if marker == "" {
		marker = filepath.Join(t.TempDir(), "marker")
		t.Setenv(envMarker, marker)
	}

	if !InFreshProcess(t) {
		require.FileExists(t, marker, "subprocess didn't run the test body")
		return
	}

	require.Equal(t, t.Name(), os.Getenv(EnvFreshProcess))
	require.NoError(t, os.WriteFile(marker, nil, 0o600))
}
