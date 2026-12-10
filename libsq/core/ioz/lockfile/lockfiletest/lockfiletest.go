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

// Hold takes the OS lock on the lock file at path exclusive, through a file
// handle of its own, outside the lockfile package's per-process bookkeeping.
// To lockfile.Lockfile, the lock then looks held by another process. The lock
// is released by the returned func, or at test cleanup.
func Hold(tb testing.TB, path string) (release func()) {
	tb.Helper()
	return hold(tb, path, oslock.TryLock)
}

// HoldShared is like Hold, but takes the lock shared.
func HoldShared(tb testing.TB, path string) (release func()) {
	tb.Helper()
	return hold(tb, path, oslock.TryRLock)
}

func hold(tb testing.TB, path string, lockFn func(*os.File) error) (release func()) {
	tb.Helper()
	require.NoError(tb, os.MkdirAll(filepath.Dir(path), 0o700))
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	require.NoError(tb, err)
	if err = lockFn(f); err != nil {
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
// the OS lock on the lock file at path, shared or exclusive.
func Held(tb testing.TB, path string) bool {
	tb.Helper()
	return held(tb, path, oslock.TryLock)
}

// HeldExclusive reports whether any file handle, in this process or another,
// holds the OS lock on the lock file at path exclusive.
func HeldExclusive(tb testing.TB, path string) bool {
	tb.Helper()
	return held(tb, path, oslock.TryRLock)
}

// held reports whether lockFn, which takes the lock in a mode that conflicts
// with the holds being looked for, finds the lock busy.
func held(tb testing.TB, path string, lockFn func(*os.File) error) bool {
	tb.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) || oslock.IsBusyOpen(err) || isRemovingOpen(err) {
		// The lock file is gone, or a releasing holder is removing it.
		return false
	}
	require.NoError(tb, err)
	defer func() { _ = f.Close() }()

	err = lockFn(f)
	if errors.Is(err, oslock.ErrBusy) {
		return true
	}
	require.NoError(tb, err)
	require.NoError(tb, oslock.Unlock(f))
	return false
}
