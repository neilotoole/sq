package testh

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
)

// sharedFx holds the per-process fixture copies made for OptSharedFixtures,
// keyed by the original fixture path.
var sharedFx struct {
	paths map[string]string
	dir   string
	mu    sync.Mutex

	// active is set by RunWithSharedFixtures, which removes the copies when
	// the test binary's tests are done.
	active bool
}

// OptSharedFixtures makes the Helper use one read-only copy per test process
// of each SQLite or DuckDB file source it loads (such as the Sakila
// fixtures), instead of a fresh read-write copy per Helper. Copying the
// Sakila fixtures is most of the cost of a short read-only test: about 28 MB
// per Helper that loads both.
//
// The shared copies are read-only twice over: their locations open them
// read-only (SQLite _query_only=true, DuckDB access_mode=READ_ONLY), and the
// files themselves are read-only (mode 0400). So a test that writes fails
// instead of changing the data other tests see, even if it opens the file
// through a location built from the bare path.
//
// The test package must run its tests through RunWithSharedFixtures, which
// removes the copies at the end.
func OptSharedFixtures() Option {
	return func(h *Helper) {
		h.sharedFixtures = true
	}
}

// RunWithSharedFixtures runs m's tests, then removes the fixture copies made
// for OptSharedFixtures, and returns m.Run's exit code. A test package that
// uses OptSharedFixtures calls it from TestMain:
//
//	func TestMain(m *testing.M) {
//		os.Exit(testh.RunWithSharedFixtures(m))
//	}
func RunWithSharedFixtures(m *testing.M) int {
	sharedFx.mu.Lock()
	sharedFx.active = true
	sharedFx.mu.Unlock()

	code := m.Run()

	sharedFx.mu.Lock()
	dir := sharedFx.dir
	paths := make([]string, 0, len(sharedFx.paths))
	for _, p := range sharedFx.paths {
		paths = append(paths, p)
	}
	sharedFx.mu.Unlock()
	if dir != "" {
		// Make the copies writable again: Windows won't delete a read-only
		// file.
		for _, p := range paths {
			_ = os.Chmod(p, 0o600)
		}
		// Best effort: on Windows, an engine that still holds a copy open
		// blocks its removal. The OS temp dir is the backstop.
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintf(os.Stderr, "testh: remove shared fixture copies: %v\n", err)
		}
	}
	return code
}

// sharedFixtureCopy returns the path of this process's shared copy of the
// fixture at srcPath, making the copy on first use. Each test process gets
// its own copies, so DuckDB's file lock is never contended across processes.
func sharedFixtureCopy(tb testing.TB, srcPath string) string {
	tb.Helper()
	sharedFx.mu.Lock()
	defer sharedFx.mu.Unlock()

	require.True(tb, sharedFx.active,
		"testh.OptSharedFixtures needs the package's TestMain to call testh.RunWithSharedFixtures")

	if p, ok := sharedFx.paths[srcPath]; ok {
		return p
	}

	if sharedFx.dir == "" {
		// Under the same root as tu.TempDir, honoring GOTMPDIR as it does.
		root := filepath.Join(cmp.Or(os.Getenv("GOTMPDIR"), os.TempDir()), "sq", "test")
		// gosec G703 flags GOTMPDIR flowing into root. It's the developer's
		// own setting, which tu.TempDir and testing.T.TempDir also honor.
		require.NoError(tb, os.MkdirAll(root, 0o777)) //nolint:gosec // G703, see above.
		dir, err := os.MkdirTemp(root, "shared-fixtures-")
		require.NoError(tb, err)
		sharedFx.dir = dir
		sharedFx.paths = map[string]string{}
	}

	// Prefix the copy's name with a sequence number, in case two fixtures
	// share a base name.
	dst := filepath.Join(sharedFx.dir, fmt.Sprintf("%d_%s", len(sharedFx.paths), filepath.Base(srcPath)))
	require.NoError(tb, ioz.CopyFile(dst, srcPath, true))
	// Read-only at the OS level too, so that a write through a location that
	// lost the read-only parameters fails instead of succeeding.
	require.NoError(tb, os.Chmod(dst, 0o400))
	sharedFx.paths[srcPath] = dst
	return dst
}
