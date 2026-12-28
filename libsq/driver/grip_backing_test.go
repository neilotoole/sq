package driver_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestGrip_BackingSource_readOnly verifies that Grip.BackingSource reports that
// a database is open read-only if, and only if, a write to it fails.
func TestGrip_BackingSource_readOnly(t *testing.T) {
	testCases := []struct {
		name   string
		typ    drivertype.Type
		params string
		mode   driver.AccessMode
		want   bool
	}{
		{name: "sqlite_rw", typ: drivertype.SQLite, mode: driver.ModeReadWrite},
		// The SQLite driver only keeps a file from being created.
		{name: "sqlite_ro", typ: drivertype.SQLite, mode: driver.ModeReadOnly},
		{name: "sqlite_ro_explicit", typ: drivertype.SQLite, mode: driver.ModeReadOnlyExplicit, want: true},
		{name: "sqlite_rw_param_ro", typ: drivertype.SQLite, params: "?mode=ro", want: true},
		{name: "sqlite_rw_param_immutable", typ: drivertype.SQLite, params: "?immutable=1", want: true},
		{
			name: "sqlite_ro_explicit_param_rw", typ: drivertype.SQLite, params: "?mode=rw",
			mode: driver.ModeReadOnlyExplicit, want: true,
		},
		{name: "duckdb_rw", typ: drivertype.DuckDB, mode: driver.ModeReadWrite},
		{name: "duckdb_ro", typ: drivertype.DuckDB, mode: driver.ModeReadOnly, want: true},
		{name: "duckdb_ro_explicit", typ: drivertype.DuckDB, mode: driver.ModeReadOnlyExplicit, want: true},
		{name: "duckdb_rw_param_ro", typ: drivertype.DuckDB, params: "?access_mode=read_only", want: true},
		{
			name: "duckdb_ro_param_rw", typ: drivertype.DuckDB, params: "?access_mode=READ_WRITE",
			mode: driver.ModeReadOnly,
		},
		{
			name: "duckdb_ro_param_automatic", typ: drivertype.DuckDB, params: "?access_mode=AUTOMATIC",
			mode: driver.ModeReadOnly,
		},
		{
			name: "duckdb_ro_explicit_param_automatic", typ: drivertype.DuckDB, params: "?access_mode=AUTOMATIC",
			mode: driver.ModeReadOnlyExplicit, want: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			loc := tc.typ.String() + "://" + filepath.ToSlash(filepath.Join(tu.TempDir(t), "test.db"))

			src := &source.Source{Handle: "@new", Location: location.Parse(tc.typ, loc)}
			grip, err := th.DriverFor(src).Open(th.Context, src, driver.ModeReadWrite)
			require.NoError(t, err)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context, "CREATE TABLE t (id INTEGER)")
			require.NoError(t, err)
			require.NoError(t, grip.Close())

			src = &source.Source{Handle: "@test", Location: location.Parse(tc.typ, loc+tc.params)}
			grip, err = th.DriverFor(src).Open(th.Context, src, tc.mode)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, grip.Close()) })

			gotSrc, readOnly := grip.BackingSource()
			require.Same(t, src, gotSrc)
			require.Equal(t, tc.want, readOnly)

			db, err = grip.DB(th.Context)
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context, "INSERT INTO t VALUES (1)")
			if readOnly {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestGrip_BackingSource_document verifies that the backing source of a document
// is the database that it was ingested into, which sq opens read-only.
func TestGrip_BackingSource_document(t *testing.T) {
	for _, handle := range []string{sakila.CSVActor, sakila.XLSX} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)
			grip, err := th.Grips().Open(th.Context, src, driver.ModeReadWrite)
			require.NoError(t, err)

			backing, readOnly := grip.BackingSource()
			require.Equal(t, handle, grip.Source().Handle)
			require.Equal(t, drivertype.SQLite, backing.Type())
			require.True(t, readOnly)
		})
	}
}
