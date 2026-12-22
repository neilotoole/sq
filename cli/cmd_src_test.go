package cli_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestCmdSrcEmpty(t *testing.T) {
	for _, tc := range []struct{ format, want string }{{"--text", ""}, {"--json", "null"}, {"--yaml", "null"}} {
		tr := testrun.New(t.Context(), t, nil).Hush()
		require.NoError(t, tr.Exec("src", tc.format, "-M"))
		require.Equal(t, tc.want, strings.TrimSpace(tr.Out.String()))
	}
}

func TestCmdSrc(t *testing.T) {
	ctx := context.Background()
	th := testh.New(t)

	tr := testrun.New(ctx, t, nil).Add()
	err := tr.Exec("src")
	require.NoError(t, err)

	tr.Reset().Add(*th.Source(sakila.CSVActor))
	err = tr.Exec("src")
	require.NoError(t, err)

	err = tr.Reset().Exec(".data | .[0:5]")
	require.NoError(t, err)
	t.Log(tr.Out.String())
}

// TestCmdSrc_SetTakesConfigLock verifies that sq src @HANDLE takes the config
// lock, and reloads config under it, before it saves config. Otherwise it
// could overwrite a change saved by a concurrent sq process. The get form
// only reads config, so it doesn't need the lock, and succeeds while
// another process holds it.
func TestCmdSrc_SetTakesConfigLock(t *testing.T) {
	ctx := newNoWaitConfigLockContext(t)
	tr := testrun.New(ctx, t, nil).Add(
		source.Source{Handle: "@lock_a", Type: drivertype.Pg, Location: "postgres://localhost/a"},
		source.Source{Handle: "@lock_b", Type: drivertype.Pg, Location: "postgres://localhost/b"},
	)

	release := holdConfigLockShared(t, tr)
	require.NoError(t, testrun.New(ctx, t, tr).Exec("src"))
	err := testrun.New(ctx, t, tr).Exec("src", "@lock_b")
	require.ErrorIs(t, err, lockfile.ErrBusy)
	release()

	// The stale run loads config before @lock_c is added. Setting the active
	// source must not drop @lock_c.
	stale := testrun.New(ctx, t, tr)
	testrun.New(ctx, t, tr).Add(
		source.Source{Handle: "@lock_c", Type: drivertype.Pg, Location: "postgres://localhost/c"},
	)
	require.NoError(t, stale.Exec("src", "@lock_b"))

	coll := testrun.New(ctx, t, tr).Run.Config.Collection
	require.Equal(t, "@lock_b", coll.ActiveHandle())
	require.True(t, coll.IsExistingSource("@lock_c"))

	// The lock is released before output is written, which can be slow:
	// --expand can resolve secrets.
	tr = testrun.New(ctx, t, tr)
	w := newConfigLockWriter(t, tr)
	require.NoError(t, tr.Exec("src", "@lock_a"))
	require.True(t, w.wrote)
	require.False(t, w.heldOnWrite)
}
