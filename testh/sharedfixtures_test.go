package testh_test

import (
	"database/sql"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// readOnlyErr matches the errors SQLite ("attempt to write a readonly
// database") and DuckDB ("... attached in read-only mode") return for a
// write to a read-only database.
const readOnlyErr = `(?i)read.?only`

// readOnlyFileErr matches the errors for a write to a read-only file:
// SQLite's "attempt to write a readonly database", and DuckDB refusing the
// read-write open with "Permission denied" (EACCES on Linux and macOS) or
// "Access is denied." (FormatMessage on Windows, which a non-English Windows
// install translates).
const readOnlyFileErr = `(?i)read.?only|permission denied|access is denied`

// fixturePath returns the file path of src, a SQLite or DuckDB source.
func fixturePath(t *testing.T, src *source.Source) string {
	t.Helper()
	if src.Handle == sakila.Duck {
		p, err := duckdb.PathFromLocation(src)
		require.NoError(t, err)
		return p
	}
	p, err := sqlite3.PathFromLocation(src)
	require.NoError(t, err)
	return p
}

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
			require.Regexp(t, readOnlyErr, err.Error())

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
			p1 := fixturePath(t, testh.New(t, testh.OptSharedFixtures()).Source(handle))
			p2 := fixturePath(t, testh.New(t, testh.OptSharedFixtures()).Source(handle))
			own := fixturePath(t, testh.New(t).Source(handle))
			require.Equal(t, p1, p2)
			require.NotEqual(t, p1, own)
		})
	}
}

// TestOptSharedFixtures_BarePath verifies that a shared fixture copy can't be
// written even through a location that lacks the read-only parameters, such
// as one a test builds from the file path: the file itself is read-only.
func TestOptSharedFixtures_BarePath(t *testing.T) {
	drvrs := map[string]string{sakila.SL3: "sqlite3", sakila.Duck: "duckdb"}
	for handle, drvr := range drvrs {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t, testh.OptSharedFixtures())
			p := fixturePath(t, th.Source(handle))

			info, err := os.Stat(p)
			require.NoError(t, err)
			require.Zero(t, info.Mode().Perm()&0o222, "shared fixture copy must not be writable")

			// Root ignores the file mode on Linux and macOS, so the write
			// would succeed. On Windows, Geteuid returns -1.
			if os.Geteuid() == 0 {
				t.Skip("root ignores the file mode, so the write would succeed")
			}

			// Open the file directly, without the read-only parameters, and
			// without sq. DuckDB refuses a read-write open of a read-only
			// file; SQLite opens it and refuses the write. Either way, the
			// write must not succeed.
			db, err := sql.Open(drvr, p)
			if err == nil {
				t.Cleanup(func() { _ = db.Close() })
				_, err = db.ExecContext(th.Context, "CREATE TABLE shared_fixture_write_probe (id INTEGER)")
			}
			require.Error(t, err, "a write to a shared fixture copy must fail")
			t.Logf("write error: %v", err)
			// Require the file mode to be the reason. Any error would also
			// pass for a DuckDB configuration mismatch with a read-only
			// handle still open, or a probe table that already exists.
			require.Regexp(t, readOnlyFileErr, err.Error())
		})
	}
}
