//go:build unix

package lockfile_test

import (
	"context"
	"os"
	"syscall"
	"testing"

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
