package cli_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// TestCmdGroup_SetTakesConfigLock verifies that sq group GROUP takes the
// config lock, and reloads config under it, before it saves config.
// Otherwise it could overwrite a change saved by a concurrent sq process. The
// get form only reads config, so it doesn't need the lock, and succeeds
// while another process holds it.
func TestCmdGroup_SetTakesConfigLock(t *testing.T) {
	ctx := newNoWaitConfigLockContext(t)
	tr := testrun.New(ctx, t, nil).Add(
		source.Source{Handle: "@dev/lock", Type: drivertype.Pg, Location: "postgres://localhost/dev"},
		source.Source{Handle: "@prod/lock", Type: drivertype.Pg, Location: "postgres://localhost/prod"},
	)

	release := holdConfigLockShared(t, tr)
	require.NoError(t, testrun.New(ctx, t, tr).Exec("group"))
	err := testrun.New(ctx, t, tr).Exec("group", "prod")
	require.ErrorIs(t, err, lockfile.ErrBusy)
	release()

	// The stale run loads config before @prod/new is added. Setting the
	// active group must not drop @prod/new.
	stale := testrun.New(ctx, t, tr)
	testrun.New(ctx, t, tr).Add(
		source.Source{Handle: "@prod/new", Type: drivertype.Pg, Location: "postgres://localhost/new"},
	)
	require.NoError(t, stale.Exec("group", "prod"))

	coll := testrun.New(ctx, t, tr).Run.Config.Collection
	require.Equal(t, "prod", coll.ActiveGroup())
	require.True(t, coll.IsExistingSource("@prod/new"))

	// The lock is released before output is written, which can be slow:
	// --expand can resolve secrets.
	tr = testrun.New(ctx, t, tr)
	w := newConfigLockWriter(t, tr)
	require.NoError(t, tr.Exec("group", "dev"))
	require.True(t, w.wrote)
	require.False(t, w.heldOnWrite)
}
