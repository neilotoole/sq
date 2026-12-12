//go:build (unix && !aix) || windows

package oslock_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
	"github.com/neilotoole/sq/testh/tu"
)

func openFile(t *testing.T, fp string) *os.File {
	t.Helper()
	f, err := os.OpenFile(fp, os.O_RDWR|os.O_CREATE, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// TestTryLock_twoHandles verifies that the OS lock belongs to the file
// handle: a second handle on the same file, even in the same process, can't
// take the lock until the first handle releases it.
func TestTryLock_twoHandles(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	f1, f2 := openFile(t, fp), openFile(t, fp)

	require.NoError(t, oslock.TryLock(f1))
	require.ErrorIs(t, oslock.TryLock(f2), oslock.ErrBusy)

	require.NoError(t, oslock.Unlock(f1))
	require.NoError(t, oslock.TryLock(f2))
	require.ErrorIs(t, oslock.TryLock(f1), oslock.ErrBusy)
	require.NoError(t, oslock.Unlock(f2))
}

// TestTryLock_closeReleases verifies that closing the handle releases the
// lock, which is what makes the lock go away when its process exits.
func TestTryLock_closeReleases(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	f1, err := os.OpenFile(fp, os.O_RDWR|os.O_CREATE, 0o600)
	require.NoError(t, err)
	f2 := openFile(t, fp)

	require.NoError(t, oslock.TryLock(f1))
	require.ErrorIs(t, oslock.TryLock(f2), oslock.ErrBusy)

	require.NoError(t, f1.Close())
	// Windows may release a closed handle's lock after a delay.
	require.Eventually(t, func() bool { return oslock.TryLock(f2) == nil },
		5*time.Second, 10*time.Millisecond)
	require.NoError(t, oslock.Unlock(f2))
}

// TestTryLock_contentReadable verifies that holding the lock doesn't block
// other handles from reading the file's content. On Windows, a locked byte
// range can't be read through another handle, so the lock must not cover
// the content.
func TestTryLock_contentReadable(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	require.NoError(t, os.WriteFile(fp, []byte("1234\n"), 0o600))
	f := openFile(t, fp)
	require.NoError(t, oslock.TryLock(f))

	b, err := os.ReadFile(fp)
	require.NoError(t, err)
	require.Equal(t, "1234\n", string(b))
	require.NoError(t, oslock.Unlock(f))
}

// TestTryRLock verifies that shared locks on two handles coexist, and that
// a shared lock and an exclusive lock exclude each other.
func TestTryRLock(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	f1, f2, f3 := openFile(t, fp), openFile(t, fp), openFile(t, fp)

	require.NoError(t, oslock.TryRLock(f1))
	require.NoError(t, oslock.TryRLock(f2))
	require.ErrorIs(t, oslock.TryLock(f3), oslock.ErrBusy)

	require.NoError(t, oslock.Unlock(f1))
	require.ErrorIs(t, oslock.TryLock(f3), oslock.ErrBusy)
	require.NoError(t, oslock.Unlock(f2))

	require.NoError(t, oslock.TryLock(f3))
	require.ErrorIs(t, oslock.TryRLock(f1), oslock.ErrBusy)
	require.NoError(t, oslock.Unlock(f3))
}

// TestDowngrade verifies that Downgrade turns an exclusive lock into a
// shared one: another handle can then take a shared lock but not an
// exclusive one, and a single Unlock releases the lock entirely.
func TestDowngrade(t *testing.T) {
	fp := filepath.Join(tu.TempDir(t), "x.lock")
	f1, f2, f3 := openFile(t, fp), openFile(t, fp), openFile(t, fp)

	require.NoError(t, oslock.TryLock(f1))
	require.ErrorIs(t, oslock.TryRLock(f2), oslock.ErrBusy)

	require.NoError(t, oslock.Downgrade(f1))
	require.NoError(t, oslock.TryRLock(f2))
	require.ErrorIs(t, oslock.TryLock(f3), oslock.ErrBusy)
	require.NoError(t, oslock.Unlock(f2))
	require.ErrorIs(t, oslock.TryLock(f3), oslock.ErrBusy)

	require.NoError(t, oslock.Unlock(f1))
	require.NoError(t, oslock.TryLock(f3))
	require.NoError(t, oslock.Unlock(f3))
}
