package testh_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestMain lets this package's tests use testh.OptSharedFixtures.
func TestMain(m *testing.M) {
	os.Exit(testh.RunWithSharedFixtures(m))
}

// TestOptSharedFixtures_ReadOnly verifies that a shared fixture copy can be
// read but not written, so that a test that writes fails instead of changing
// the data that other tests in the process see.
func TestOptSharedFixtures_ReadOnly(t *testing.T) {
	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t, testh.OptSharedFixtures())
			src := th.Source(handle)
			db := th.OpenDB(src)

			_, err := db.ExecContext(th.Context, "CREATE TABLE shared_fixture_write_probe (id INTEGER)")
			require.Error(t, err, "a write to a shared fixture copy must fail")

			var n int64
			require.NoError(t, db.QueryRowContext(th.Context, "SELECT COUNT(*) FROM actor").Scan(&n))
			require.Equal(t, int64(sakila.TblActorCount), n)
		})
	}
}

// TestOptSharedFixtures_OneCopy verifies that Helpers with OptSharedFixtures
// share a fixture copy, and that a Helper without it gets its own.
func TestOptSharedFixtures_OneCopy(t *testing.T) {
	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		t.Run(handle, func(t *testing.T) {
			loc1 := testh.New(t, testh.OptSharedFixtures()).Source(handle).Location
			loc2 := testh.New(t, testh.OptSharedFixtures()).Source(handle).Location
			own := testh.New(t).Source(handle).Location
			require.Equal(t, loc1, loc2)
			require.NotEqual(t, loc1, own)
		})
	}
}
