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
	"github.com/neilotoole/sq/testh/tu"
)

// sharedFx holds the per-process fixture copies made for OptReadOnly, keyed
// by the original fixture path.
var sharedFx struct {
	paths map[string]string
	dir   string
	mu    sync.Mutex

	// active is set by RunMain, which removes the copies when the test
	// binary's tests are done.
	active bool
}

// OptReadOnly declares that no test using the Helper writes to the sources it
// loads. Writing to the scratch database, the ingest cache, temp dirs and so
// on is fine: those are the harness's own working space, not the data under
// test.
//
// The Helper uses the promise to avoid copying fixtures for every Helper.
// Without the option, each Helper gets a fresh read-write copy of each
// SQLite or DuckDB file source it loads with Source, and copying the Sakila
// fixtures (about 28 MB) can be most of the cost of a short query test. With
// it, the Helper uses one copy per test process. How the promise is used may
// change, for example to open the original fixtures read-only with no copy at
// all; tests that use the option needn't change.
//
// The promise is enforced where breaking it would affect other tests, which
// today means the shared SQLite and DuckDB copies:
//
//   - The files are read-only (mode 0400). This is the main guard: a write
//     fails even through a location built from the bare file path. Root
//     ignores the file mode on Linux and macOS.
//   - The locations also ask for read-only access: DuckDB
//     access_mode=READ_ONLY, and SQLite _query_only=true, a connection
//     setting that SQL can turn off. These still stop root through the
//     Helper's own locations.
//
// Not enforced:
//
//   - Sources added with Helper.Add. Add stores the location it's given,
//     with or without the option, so a SQLite or DuckDB source added with
//     the path of a fixture in the repo points at the version-controlled
//     file itself.
//   - External sources, such as Postgres.
//
// The test package must run its tests through RunMain.
func OptReadOnly() Option {
	return func(h *Helper) {
		h.readOnly = true
	}
}

// RunMain runs m's tests, cleans up after them, and returns m.Run's exit
// code. It removes the fixture copies made for OptReadOnly. A test package
// whose tests use OptReadOnly calls it from TestMain:
//
//	func TestMain(m *testing.M) {
//		os.Exit(testh.RunMain(m))
//	}
//
// A package with an existing TestMain calls RunMain in place of m.Run.
func RunMain(m *testing.M) int {
	sharedFx.mu.Lock()
	sharedFx.active = true
	sharedFx.mu.Unlock()

	code := m.Run()

	sharedFx.mu.Lock()
	dir := sharedFx.dir
	sharedFx.mu.Unlock()
	if dir != "" {
		// Best effort. On Windows, removal retries briefly while engines
		// release their handles; a handle still open after that blocks it.
		// Go's os.Remove clears the read-only attribute itself. The OS temp
		// dir is the backstop.
		if err := tu.RemoveAll(dir); err != nil {
			fmt.Fprintf(os.Stderr, "testh: remove shared fixture copies: %v\n", err)
		}

		// Forget the removed copies, so that a TestMain that runs the tests
		// again gets fresh ones.
		sharedFx.mu.Lock()
		sharedFx.dir = ""
		sharedFx.paths = nil
		sharedFx.mu.Unlock()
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
		"testh.OptReadOnly needs the package's TestMain to call testh.RunMain")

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
