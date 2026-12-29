package driver_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestGrips_OpenIngest_stdinCacheDir verifies that a stdin ingest writes its
// cache DB into the cache dir that it locked, and that each stdin ingest gets
// its own cache dir. A second stdin ingest in the same process, for example
// when stdin is opened both read-only and read-write, must not clear the
// cache DB of the first, which is still open.
func TestGrips_OpenIngest_stdinCacheDir(t *testing.T) {
	ctx := context.Background()
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, nil, noopLock, tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })

	var dbPaths []string
	newSource := func(_ context.Context, name string) (*source.Source, func() error, error) {
		dbPaths = append(dbPaths, name)
		scratch := &source.Source{
			Handle: "@scratch", Location: location.Parse(drivertype.SQLite, name),
		}
		return scratch, func() error { return nil }, nil
	}
	gs := driver.NewGrips(&fakeProvider{drvr: &fakeDriver{}}, fs, nil,
		driver.ScratchEngines{Ingest: testh.ScratchEngine{NewSourceFn: newSource}})
	t.Cleanup(func() { require.NoError(t, gs.Close()) })

	src := &source.Source{
		Handle: source.StdinHandle, Location: location.Parse(drivertype.CSV, source.StdinHandle),
	}
	for i := range 2 {
		var g driver.Grip
		g, err = gs.OpenIngest(ctx, src, false, func(context.Context, driver.Grip) error {
			require.Len(t, dbPaths, i+1)
			lockPath := filepath.Join(filepath.Dir(dbPaths[i]), "pid.lock")
			require.True(t, lockfiletest.Held(t, lockPath),
				"the cache DB's dir must be locked during the ingest")
			return nil
		})
		require.NoError(t, err)
		// Each grip holds its cache dir's lock until it's closed. Keep it
		// open for the rest of the test, as the second ingest must not
		// disturb the first's cache DB, but close it before the temp dirs
		// are removed: on Windows, the open lock file can't be.
		t.Cleanup(func() { require.NoError(t, g.Close()) })
	}

	require.NotEqual(t, filepath.Dir(dbPaths[0]), filepath.Dir(dbPaths[1]),
		"each stdin ingest must get its own cache dir")
}
