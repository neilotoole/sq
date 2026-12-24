package driver

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/testh/tu"
)

// closeCountGrip is a Grip that counts its Close calls. Its other methods
// are not implemented.
type closeCountGrip struct {
	Grip
	closed int
}

func (g *closeCountGrip) Close() error {
	g.closed++
	return nil
}

// TestGrips_readLockOnClose_downgradeFails verifies that if releasing the
// exclusive hold fails to downgrade the cache lock to shared, which can lose
// the lock, readLockOnClose doesn't return the grip, which the lock would no
// longer protect: it closes the grip, releases its shared hold, and returns
// the error.
func TestGrips_readLockOnClose_downgradeFails(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })
	gs := &Grips{files: fs}

	dir := filepath.Join(fs.CacheDir(), "sources", "x")
	unlock, err := fs.CacheLockAcquireDir(ctx, dir, "@x")
	require.NoError(t, err)

	errDowngrade := errors.New("downgrade failed")
	grip := &closeCountGrip{}
	got, err := gs.readLockOnClose(ctx, grip, dir, "@x", func() error {
		unlock()
		return errDowngrade
	})
	require.ErrorIs(t, err, errDowngrade)
	require.Nil(t, got)
	require.Equal(t, 1, grip.closed)
	require.False(t, lockfiletest.Held(t, filepath.Join(dir, "pid.lock")))
}

// TestGrips_readLockOnClose_sharedLockFails verifies that if readLockOnClose
// can't acquire the shared lock, it still releases the caller's exclusive
// hold, and closes the grip.
func TestGrips_readLockOnClose_sharedLockFails(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })
	gs := &Grips{files: fs}

	var unlocks int
	grip := &closeCountGrip{}
	// A relative cache dir is an error for the lock.
	got, err := gs.readLockOnClose(ctx, grip, "relative/dir", "@x", func() error {
		unlocks++
		return nil
	})
	require.Error(t, err)
	require.Nil(t, got)
	require.Equal(t, 1, grip.closed)
	require.Equal(t, 1, unlocks, "the exclusive hold is released")
}
