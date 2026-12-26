package driver_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// reopenerDriver is a fakeDriver that implements driver.ReadOnlyReopener.
// Before each Open, it calls onOpen, whose error, if any, Open returns.
type reopenerDriver struct {
	*fakeDriver
	onOpen    func(mode driver.AccessMode) error
	canReopen bool
}

func (d *reopenerDriver) CanReopenReadOnly(string) bool { return d.canReopen }

func (d *reopenerDriver) Open(ctx context.Context, src *source.Source, mode driver.AccessMode) (driver.Grip, error) {
	if d.onOpen != nil {
		if err := d.onOpen(mode); err != nil {
			return nil, err
		}
	}
	return d.fakeDriver.Open(ctx, src, mode)
}

// singleProvider maps every driver type to one driver.
type singleProvider struct{ drvr driver.Driver }

func (p singleProvider) DriverFor(drivertype.Type) (driver.Driver, error) { return p.drvr, nil }

// newReopenTester returns an ingestTester whose Grips use drvr.
func newReopenTester(t *testing.T, drvr driver.Driver) *ingestTester {
	t.Helper()
	it := newIngestTester(t)
	it.gs = driver.NewGrips(singleProvider{drvr: drvr}, it.fs, nil,
		newScratchSrcFn(func(name string) { it.dbPaths = append(it.dbPaths, name) }))
	return it
}

// TestGrips_OpenIngest_reopensReadOnly verifies that after an ingest, the
// cache DB is closed and then reopened read-only, so that a query can't
// change it (gh2037), and that the cache lock is still held exclusive then.
func TestGrips_OpenIngest_reopensReadOnly(t *testing.T) {
	for _, allowCache := range []bool{true, false} {
		t.Run("allowCache="+strconv.FormatBool(allowCache), func(t *testing.T) {
			drvr := &reopenerDriver{fakeDriver: &fakeDriver{}, canReopen: true}
			it := newReopenTester(t, drvr)
			var modes []driver.AccessMode
			drvr.onOpen = func(mode driver.AccessMode) error {
				modes = append(modes, mode)
				require.True(t, lockfiletest.HeldExclusive(t,
					filepath.Join(filepath.Dir(it.dbPaths[0]), "pid.lock")))
				if mode.IsReadOnly() {
					require.True(t, drvr.grips[0].isClosed(), "closed before it's reopened")
				}
				return nil
			}

			g, err := it.open(it.src, allowCache)
			require.NoError(t, err)
			require.Equal(t, []driver.AccessMode{driver.ModeReadWrite, driver.ModeReadOnlyExplicit}, modes)
			require.Equal(t, drvr.opens[0].loc, drvr.opens[1].loc)
			require.False(t, drvr.grips[1].isClosed())
			require.NoError(t, g.Close())
			require.True(t, drvr.grips[1].isClosed())
		})
	}
}

// TestGrips_OpenIngest_cacheHitReadOnly verifies that a valid ingest cache DB
// is opened read-only.
func TestGrips_OpenIngest_cacheHitReadOnly(t *testing.T) {
	drvr := &reopenerDriver{fakeDriver: &fakeDriver{}, canReopen: true}
	it := newReopenTester(t, drvr)
	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.NoError(t, g.Close())

	var modes []driver.AccessMode
	drvr.onOpen = func(mode driver.AccessMode) error {
		modes = append(modes, mode)
		return nil
	}
	g, err = it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 1, it.ingests, "the cache is valid")
	require.Equal(t, []driver.AccessMode{driver.ModeReadOnlyExplicit}, modes)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_notReopened verifies that the scratch DB stays open
// after an ingest if its driver can't reopen it, as for an in-memory DB,
// whose data would be lost.
func TestGrips_OpenIngest_notReopened(t *testing.T) {
	plain, memory := &fakeDriver{}, &fakeDriver{}
	testCases := []struct {
		name string
		drvr driver.Driver
		fake *fakeDriver
	}{
		{name: "not_implemented", drvr: plain, fake: plain},
		{name: "refused", drvr: &reopenerDriver{fakeDriver: memory}, fake: memory},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := newReopenTester(t, tc.drvr).open(&source.Source{
				Handle: source.StdinHandle, Type: drivertype.CSV, Location: source.StdinHandle,
			}, true)
			require.NoError(t, err)
			require.Len(t, tc.fake.opens, 1)
			require.False(t, tc.fake.opens[0].readOnly)
			require.False(t, tc.fake.grips[0].isClosed())
			require.NoError(t, g.Close())
		})
	}
}

// TestGrips_OpenIngest_userScratchDB verifies that a scratch DB that belongs
// to the user, and so has no cleanup func, is reopened read-only only for an
// explicit read-only open, as sq sql uses. A command such as a cross-source
// join also opens the same DB for writing, and DuckDB can't have one file
// open both ways in one process.
func TestGrips_OpenIngest_userScratchDB(t *testing.T) {
	rw, rox := driver.ModeReadWrite, driver.ModeReadOnlyExplicit
	for _, tc := range []struct {
		mode driver.AccessMode
		want []driver.AccessMode
	}{
		{mode: driver.ModeReadWrite, want: []driver.AccessMode{rw}},
		{mode: driver.ModeReadOnly, want: []driver.AccessMode{rw}},
		{mode: driver.ModeReadOnlyExplicit, want: []driver.AccessMode{rw, rox}},
	} {
		for _, allowCache := range []bool{true, false} {
			t.Run(tc.mode.String()+"/allowCache="+strconv.FormatBool(allowCache), func(t *testing.T) {
				var modes []driver.AccessMode
				drvr := &reopenerDriver{fakeDriver: &fakeDriver{}, canReopen: true}
				drvr.onOpen = func(mode driver.AccessMode) error {
					modes = append(modes, mode)
					return nil
				}
				it := newIngestTester(t)
				scratchSrcFn := newScratchSrcFn(nil)
				gs := driver.NewGrips(singleProvider{drvr: drvr}, it.fs, nil,
					func(ctx context.Context, name string) (*source.Source, func() error, error) {
						src, _, err := scratchSrcFn(ctx, name)
						return src, nil, err
					})
				g, err := gs.OpenIngest(it.ctx, it.src, tc.mode, allowCache,
					func(context.Context, driver.Grip) error { return nil })
				require.NoError(t, err)
				require.Equal(t, tc.want, modes)
				require.NoError(t, g.Close())
			})
		}
	}
}

// TestGrips_OpenIngest_reopenFails verifies that if the cache DB can't be
// reopened, the error is returned and the cache lock is released. The private
// dir of an uncached ingest is removed, but the ingest cache DB, which is
// complete, is kept.
func TestGrips_OpenIngest_reopenFails(t *testing.T) {
	for _, allowCache := range []bool{true, false} {
		t.Run("allowCache="+strconv.FormatBool(allowCache), func(t *testing.T) {
			drvr := &reopenerDriver{fakeDriver: &fakeDriver{}, canReopen: true}
			it := newReopenTester(t, drvr)
			errReopen := errors.New("reopen failed")
			drvr.onOpen = func(mode driver.AccessMode) error {
				if mode.IsReadOnly() {
					return errReopen
				}
				return nil
			}

			g, err := it.open(it.src, allowCache)
			require.ErrorIs(t, err, errReopen)
			require.Nil(t, g)
			require.True(t, drvr.grips[0].isClosed())
			dir := filepath.Dir(it.dbPaths[0])
			require.False(t, lockfiletest.Held(t, filepath.Join(dir, "pid.lock")))
			require.Equal(t, allowCache, ioz.FileAccessible(it.dbPaths[0]))
			_, err = os.Stat(dir)
			require.Equal(t, allowCache, err == nil)

			drvr.onOpen = nil
			g, err = it.open(it.src, allowCache)
			require.NoError(t, err)
			require.NoError(t, g.Close())
		})
	}
}
