// Package lockfiletest provides test helpers for code that uses package
// lockfile.
package lockfiletest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
)

// Hold takes the OS lock on the lock file at path through a file handle of
// its own, outside the lockfile package's per-process bookkeeping. To
// lockfile.Lockfile, the lock then looks held by another process. The lock
// is released by the returned func, or at test cleanup.
func Hold(tb testing.TB, path string) (release func()) {
	tb.Helper()
	require.NoError(tb, os.MkdirAll(filepath.Dir(path), 0o700))
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	require.NoError(tb, err)
	if err = oslock.TryLock(f); err != nil {
		_ = f.Close()
		require.NoError(tb, err, "hold lock: %s", path)
	}

	release = func() {
		// Unlock explicitly: closing the handle also releases the lock, but
		// on Windows possibly after a delay.
		_ = oslock.Unlock(f)
		_ = f.Close()
	}
	tb.Cleanup(release)
	return release
}

// Held reports whether any file handle, in this process or another, holds
// the OS lock on the lock file at path.
func Held(tb testing.TB, path string) bool {
	tb.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	require.NoError(tb, err)
	defer func() { _ = f.Close() }()

	err = oslock.TryLock(f)
	if errors.Is(err, oslock.ErrBusy) {
		return true
	}
	require.NoError(tb, err)
	require.NoError(tb, oslock.Unlock(f))
	return false
}
