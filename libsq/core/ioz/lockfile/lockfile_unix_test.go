//go:build unix && !aix

package lockfile_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/testh/tu"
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
	err := lf.Lock(context.Background(), time.Second)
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
	require.Equal(t, 4, calls, "symlink check, ESTALE, then a restart's two stats")
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_staleOnOpen covers ESTALE from opening the lock file:
// as elsewhere, Lock starts over.
func TestLockfile_Lock_staleOnOpen(t *testing.T) {
	var calls int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		calls++
		if calls == 1 {
			return nil, &os.PathError{Op: "open", Path: path, Err: syscall.ESTALE}
		}
		return lockfile.DefaultOpen(path)
	}))

	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.Equal(t, 2, calls)
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_symlinkBeforeOpen covers a dangling symlink that
// appears at the lock path after Lock checked the path but before it opened
// it. Lock must not follow it: opening with O_CREATE through it would create
// the symlink's target.
func TestLockfile_Lock_symlinkBeforeOpen(t *testing.T) {
	dir := tu.TempDir(t)
	target := filepath.Join(dir, "elsewhere")
	fp := filepath.Join(dir, "config.pid.lock")

	var calls int
	t.Cleanup(lockfile.SetPathStatFn(func(path string) (os.FileInfo, error) {
		calls++
		fi, err := os.Lstat(path)
		if calls == 1 {
			require.NoError(t, os.Symlink(target, fp))
		}
		return fi, err
	}))

	err := lockfile.Lockfile(fp).Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "lock file is a symlink")
	_, err = os.Lstat(target)
	require.ErrorIs(t, err, fs.ErrNotExist, "the symlink's target must not be created")
}

// TestLockfile_Lock_replacedThenNotExist verifies that when the lock file
// keeps being replaced and the last attempt then finds the dir missing,
// Lock reports the lock as busy: other processes are taking and releasing
// it, and a caller with time left should retry.
func TestLockfile_Lock_replacedThenNotExist(t *testing.T) {
	lf, fp := newLockfile(t)
	var calls int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		calls++
		if calls == lockfile.MaxAcquireRestarts {
			return nil, &os.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
		}
		return lockfile.DefaultOpen(path)
	}))
	t.Cleanup(lockfile.SetAfterOpenHook(func() {
		// Another process released the lock, removing the file.
		require.NoError(t, os.Remove(fp))
	}))

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
}

// TestLockfile_Lock_loopNotSymlink verifies that ELOOP from opening a lock
// path that isn't itself a symlink, as from a symlink loop in a parent dir,
// is returned as the OS error rather than reported as a symlinked lock file.
func TestLockfile_Lock_loopNotSymlink(t *testing.T) {
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		return nil, &os.PathError{Op: "open", Path: path, Err: syscall.ELOOP}
	}))

	lf, _ := newLockfile(t)
	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.ErrorIs(t, err, syscall.ELOOP)
	require.NotContains(t, err.Error(), "lock file is a symlink")
}
