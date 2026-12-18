package testh_test

import (
	"database/sql"
	"io/fs"
	"os"
	"strings"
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

// TestMain lets this package's tests use testh.OptReadOnly.
func TestMain(m *testing.M) {
	os.Exit(testh.RunMain(m))
}

// TestOptReadOnly_WriteFails verifies that a shared fixture copy can be
// read but not written, so that a test that writes fails instead of changing
// the data that other tests in the process see.
func TestOptReadOnly_WriteFails(t *testing.T) {
	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t, testh.OptReadOnly())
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

// TestOptReadOnly_OneCopy verifies that Helpers with OptReadOnly share a
// fixture copy, and that a Helper without it gets its own.
func TestOptReadOnly_OneCopy(t *testing.T) {
	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		t.Run(handle, func(t *testing.T) {
			p1 := fixturePath(t, testh.New(t, testh.OptReadOnly()).Source(handle))
			p2 := fixturePath(t, testh.New(t, testh.OptReadOnly()).Source(handle))
			own := fixturePath(t, testh.New(t).Source(handle))
			require.Equal(t, p1, p2)
			require.NotEqual(t, p1, own)
		})
	}
}

// TestOptReadOnly_BarePath verifies that a shared fixture copy can't be
// written even through a location that lacks the read-only parameters, such
// as one a test builds from the file path: the file itself is read-only.
func TestOptReadOnly_BarePath(t *testing.T) {
	drvrs := map[string]string{sakila.SL3: "sqlite3", sakila.Duck: "duckdb"}
	for handle, drvr := range drvrs {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t, testh.OptReadOnly())
			p := fixturePath(t, th.Source(handle))

			info, err := os.Stat(p)
			require.NoError(t, err)
			require.Zero(t, info.Mode().Perm()&0o222, "shared fixture copy must not be writable")

			// Root ignores the file mode on Linux and macOS, so the write
			// would succeed. On Windows, Geteuid returns -1.
			if os.Geteuid() == 0 {
				t.Skip("root ignores the file mode, so the write would succeed")
			}

			// The file mode is what stops the write below, whatever the
			// engine reports: opening the file for writing must fail with a
			// permission error. This doesn't depend on the error text, which
			// DuckDB localizes on Windows.
			f, err := os.OpenFile(p, os.O_WRONLY, 0)
			if err == nil {
				_ = f.Close()
			}
			require.ErrorIs(t, err, fs.ErrPermission)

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
		})
	}
}

// TestOptReadOnly_Settings verifies that a shared fixture copy's location asks
// for read-only access, independent of the file mode, which would otherwise
// mask a missing location parameter in the write tests above.
func TestOptReadOnly_Settings(t *testing.T) {
	th := testh.New(t, testh.OptReadOnly())

	var queryOnly int64
	db := th.OpenDB(th.Source(sakila.SL3))
	require.NoError(t, db.QueryRowContext(th.Context, "PRAGMA query_only").Scan(&queryOnly))
	require.Equal(t, int64(1), queryOnly, "SQLite query_only")

	var accessMode string
	db = th.OpenDB(th.Source(sakila.Duck))
	require.NoError(t, db.QueryRowContext(th.Context, "SELECT current_setting('access_mode')").Scan(&accessMode))
	require.Equal(t, "read_only", strings.ToLower(accessMode), "DuckDB access_mode")
}
