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
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

// TestGrip_BackingSource_readOnly verifies that Grip.BackingSource reports that
// a database is open read-only if, and only if, a write to it fails. A param such
// as _query_only, which SQL can turn off again, doesn't count.
func TestGrip_BackingSource_readOnly(t *testing.T) {
	testCases := []struct {
		name   string
		typ    drivertype.Type
		params string
		// loc, if set, is the whole location, of an in-memory database.
		loc  string
		mode driver.AccessMode
		want bool
		// wantWriteErr is true if a write fails even though want is false.
		wantWriteErr bool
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
		// SQLite ignores what comes after a "#", but it uses the last mode before it.
		{
			name: "sqlite_ro_param_rw_fragment_ro", typ: drivertype.SQLite, params: "?mode=rw#x&mode=ro",
			mode: driver.ModeReadOnly,
		},
		{
			name: "sqlite_ro_param_ro_fragment", typ: drivertype.SQLite, params: "?mode=ro#x",
			mode: driver.ModeReadOnly, want: true,
		},
		{name: "sqlite_rw_param_query_only", typ: drivertype.SQLite, params: "?_query_only=1", wantWriteErr: true},
		{name: "sqlite_memory", typ: drivertype.SQLite, loc: "sqlite3://:memory:?mode=ro"},
		{name: "sqlite_memory_immutable", typ: drivertype.SQLite, loc: "sqlite3://:memory:?immutable=1"},
		{name: "sqlite_mode_memory", typ: drivertype.SQLite, loc: "sqlite3://x.db?mode=memory&immutable=1"},
		{name: "sqlite_uri_memory_ro", typ: drivertype.SQLite, loc: "sqlite3://file::memory:?mode=ro", want: true},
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

			loc += tc.params
			if tc.loc != "" {
				loc = tc.loc
			}
			src = &source.Source{Handle: "@test", Location: location.Parse(tc.typ, loc)}
			grip, err = th.DriverFor(src).Open(th.Context, src, tc.mode)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, grip.Close()) })

			gotSrc, readOnly := grip.BackingSource()
			require.Same(t, src, gotSrc)
			require.Equal(t, tc.want, readOnly)

			db, err = grip.DB(th.Context)
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context, "CREATE TABLE t2 (id INTEGER)")
			if tc.want || tc.wantWriteErr {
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
	for _, handle := range []string{sakila.CSVActor, sakila.XLSX, testsrc.PplUD} {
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
