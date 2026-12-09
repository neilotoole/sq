//go:build unix && !aix

package lockfile_test

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
)

// TestLockfile_Lock_stale covers a lock file on NFS that another host
// removed after this process opened it: the lock call then fails with
// ESTALE. Lock must start over with a fresh open, as it does when it finds
// the file removed.
func TestLockfile_Lock_stale(t *testing.T) {
	lf, fp := newLockfile(t)
	var calls int
	t.Cleanup(lockfile.SetTryLockFn(func(f *os.File) error {
		calls++
		if calls == 1 {
			return syscall.ESTALE
		}
		return oslock.TryLock(f)
	}))

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.Equal(t, 2, calls)
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_staleNotTransient verifies that a stale file handle that
// doesn't go away fails Lock at once with that error, rather than being
// reported as a busy lock after the timeout.
func TestLockfile_Lock_staleNotTransient(t *testing.T) {
	var calls int
	t.Cleanup(lockfile.SetTryLockFn(func(*os.File) error {
		calls++
		return syscall.ESTALE
	}))

	lf, _ := newLockfile(t)
	err := lf.Lock(context.Background(), time.Minute)
	require.Error(t, err)
	require.ErrorIs(t, err, syscall.ESTALE)
	require.NotContains(t, err.Error(), "locked by other process")
	require.Equal(t, lockfile.MaxAcquireRestarts, calls, "one Lock attempt, not retried")
}

// TestLockfile_Lock_staleOnFileStat covers ESTALE from stat of the locked
// file handle, right after locking: as elsewhere, Lock starts over.
func TestLockfile_Lock_staleOnFileStat(t *testing.T) {
	var calls int
	t.Cleanup(lockfile.SetFileStatFn(func(f *os.File) (os.FileInfo, error) {
		calls++
		if calls == 1 {
			return nil, syscall.ESTALE
		}
		return f.Stat()
	}))

	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.Equal(t, 2, calls)
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_staleOnPathStat covers ESTALE from stat of the lock
// path, right after locking: as elsewhere, Lock starts over.
func TestLockfile_Lock_staleOnPathStat(t *testing.T) {
	var calls int
	t.Cleanup(lockfile.SetPathStatFn(func(path string) (os.FileInfo, error) {
		calls++
		if calls == 2 { // The first call is acquire's symlink check.
			return nil, syscall.ESTALE
		}
		return os.Lstat(path)
	}))

	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.Unlock())
}
