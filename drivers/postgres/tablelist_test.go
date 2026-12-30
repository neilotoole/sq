package postgres_test

import (
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// createFileFDWMu guards the creation of the file_fdw extension: IF NOT EXISTS
// doesn't prevent an error if two sessions create an extension at once.
var createFileFDWMu sync.Mutex

// withUser returns loc, which must be a URL, with the given login.
func withUser(t *testing.T, loc location.Loc, user, password string) location.Loc {
	t.Helper()
	u, err := url.Parse(loc.Reveal())
	require.NoError(t, err)
	u.User = url.UserPassword(user, password)
	return loc.WithText(u.String())
}

// newTableKindsSchema creates a schema with a relation of each kind that
// Postgres has, and returns a source for that schema, and a func that executes
// a statement in it. The schema is dropped when the test ends.
func newTableKindsSchema(t *testing.T, th *testh.Helper) (src *source.Source, exec func(stmt string)) {
	t.Helper()

	base := th.Source(sakila.Pg)
	schma := stringz.UniqTableName("table_kinds")
	server := stringz.UniqTableName("table_kinds_server")

	// The connection's search_path is set, so that the statements don't need
	// to qualify names.
	conn, err := th.OpenDB(base).Conn(th.Context)
	require.NoError(t, err)
	exec = func(stmt string) {
		t.Helper()
		_, err := conn.ExecContext(th.Context, stmt)
		require.NoError(t, err, stmt)
	}
	t.Cleanup(func() {
		_, err := conn.ExecContext(th.Context, "DROP SERVER IF EXISTS "+server+" CASCADE")
		require.NoError(t, err)
		_, err = conn.ExecContext(th.Context, "DROP SCHEMA IF EXISTS "+schma+" CASCADE")
		require.NoError(t, err)
		_, err = conn.ExecContext(th.Context, "RESET search_path")
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	})

	exec("CREATE SCHEMA " + schma)
	exec("SET search_path TO " + schma)
	exec("CREATE TABLE tbl (id INT PRIMARY KEY)")
	exec("INSERT INTO tbl SELECT generate_series(1, 3)")
	exec("CREATE SEQUENCE seq")
	exec("CREATE VIEW vw AS SELECT * FROM tbl")
	exec("CREATE MATERIALIZED VIEW matvw AS SELECT * FROM tbl")
	exec("CREATE MATERIALIZED VIEW matvw_unfilled AS SELECT * FROM tbl WITH NO DATA")
	exec("CREATE VIEW vw_unfilled AS SELECT * FROM matvw_unfilled")

	// The foreign table reads a file that every Postgres server has, of one
	// line.
	var dataDir string
	require.NoError(t, conn.QueryRowContext(th.Context, "SELECT current_setting('data_directory')").Scan(&dataDir))
	// A database can have an extension only once, so the tests share it, and none
	// of them can drop it.
	func() {
		createFileFDWMu.Lock()
		defer createFileFDWMu.Unlock()
		exec("CREATE EXTENSION IF NOT EXISTS file_fdw SCHEMA public")
	}()
	exec("CREATE SERVER " + server + " FOREIGN DATA WRAPPER file_fdw")
	exec("CREATE FOREIGN TABLE foreign_tbl (version TEXT) SERVER " + server +
		" OPTIONS (filename " + stringz.SingleQuote(dataDir+"/PG_VERSION") + ")")

	src = base.Clone()
	src.Handle += "_" + schma
	src.Schema = schma
	th.Add(src)
	return src, exec
}

// TestDriver_ListTableNames_Kinds verifies that ListTableNames lists
// materialized views, which aren't in information_schema.tables, and foreign
// tables.
func TestDriver_ListTableNames_Kinds(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src, _ := newTableKindsSchema(t, th)
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	wantTables := []string{"foreign_tbl", "tbl"}
	wantViews := []string{"matvw", "matvw_unfilled", "vw", "vw_unfilled"}

	testCases := []struct {
		name          string
		tables, views bool
		want          []string
	}{
		{name: "tables", tables: true, want: wantTables},
		{name: "views", views: true, want: wantViews},
		{name: "both", tables: true, views: true, want: []string{
			"foreign_tbl", "matvw", "matvw_unfilled", "tbl", "vw", "vw_unfilled",
		}},
		{name: "neither", want: []string{}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// An empty schema arg means the source's schema.
			for _, schma := range []string{"", src.Schema} {
				got, err := grip.SQLDriver().ListTableNames(th.Context, db, schma, tc.tables, tc.views)
				require.NoError(t, err)
				require.Equal(t, tc.want, got, "schema arg: %q", schma)
			}
		})
	}
}

// TestPostgres_SourceMetadata_Kinds verifies the type and row count of a
// relation of each kind. The row count of a materialized view that isn't filled
// is unknown, as is that of a view that reads one: neither is an error.
func TestPostgres_SourceMetadata_Kinds(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src, exec := newTableKindsSchema(t, th)
	grip := th.Open(src)

	// Older Postgres versions have another name for a foreign table's type.
	var foreignType string
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(th.Context,
		"SELECT table_type FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'foreign_tbl'",
		src.Schema).Scan(&foreignType))
	require.Contains(t, []string{"FOREIGN", "FOREIGN TABLE"}, foreignType)

	want := []*metadata.Table{
		{Name: "foreign_tbl", TableType: sqlz.TableTypeTable, DBTableType: foreignType, RowCount: 1},
		{Name: "matvw", TableType: sqlz.TableTypeMaterializedView, DBTableType: "MATERIALIZED VIEW", RowCount: 3},
		{Name: "matvw_unfilled", TableType: sqlz.TableTypeMaterializedView, DBTableType: "MATERIALIZED VIEW", RowCount: -1},
		{Name: "tbl", TableType: sqlz.TableTypeTable, DBTableType: "BASE TABLE", RowCount: 3},
		{Name: "vw", TableType: sqlz.TableTypeView, DBTableType: "VIEW", RowCount: 3},
		{Name: "vw_unfilled", TableType: sqlz.TableTypeView, DBTableType: "VIEW", RowCount: -1},
	}
	requireTable := func(want, got *metadata.Table) {
		t.Helper()
		require.Equal(t, want.Name, got.Name)
		require.Equal(t, want.TableType, got.TableType, want.Name)
		require.Equal(t, want.DBTableType, got.DBTableType, want.Name)
		require.Equal(t, want.RowCount, got.RowCount, want.Name)
		require.Len(t, got.Columns, 1, want.Name)
		if want.TableType != sqlz.TableTypeTable {
			require.NotEmpty(t, got.ViewDefinition, want.Name)
		}
	}

	srcMeta, err := grip.SourceMetadata(th.Context, false)
	require.NoError(t, err)
	require.Len(t, srcMeta.Tables, len(want))
	require.Equal(t, int64(2), srcMeta.TableCount)
	require.Equal(t, int64(4), srcMeta.ViewCount)
	for i := range want {
		requireTable(want[i], srcMeta.Tables[i])

		tblMeta, err := grip.TableMetadata(th.Context, want[i].Name)
		require.NoError(t, err, want[i].Name)
		requireTable(want[i], tblMeta)
	}

	// Once the materialized view is filled, its row count is known, until it's
	// emptied again.
	for _, tc := range []struct {
		stmt string
		want int64
	}{
		{stmt: "REFRESH MATERIALIZED VIEW matvw_unfilled", want: 3},
		{stmt: "REFRESH MATERIALIZED VIEW matvw_unfilled WITH NO DATA", want: -1},
	} {
		exec(tc.stmt)
		for _, name := range []string{"matvw_unfilled", "vw_unfilled"} {
			tblMeta, err := grip.TableMetadata(th.Context, name)
			require.NoError(t, err)
			require.Equal(t, tc.want, tblMeta.RowCount, "%s: %s", tc.stmt, name)
		}
	}
}

// TestPostgres_UnreadableMatview verifies that a materialized view that the
// user can't read is left out, as information_schema.tables leaves out a table
// that the user has no access to, instead of failing the scan of the source.
func TestPostgres_UnreadableMatview(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src, exec := newTableKindsSchema(t, th)

	const password = "p_ssW0rd"
	role := stringz.UniqTableName("table_kinds_role")
	exec("CREATE ROLE " + role + " LOGIN PASSWORD '" + password + "'")
	t.Cleanup(func() {
		db := th.OpenDB(th.Source(sakila.Pg))
		_, err := db.ExecContext(th.Context, "DROP OWNED BY "+role)
		require.NoError(t, err)
		_, err = db.ExecContext(th.Context, "DROP ROLE "+role)
		require.NoError(t, err)
	})
	exec("CREATE MATERIALIZED VIEW matvw_col AS SELECT id, id AS hidden FROM tbl")
	exec("GRANT USAGE ON SCHEMA " + src.Schema + " TO " + role)
	exec("GRANT SELECT ON tbl, matvw TO " + role)
	// Access to one column is enough to count the rows.
	exec("GRANT SELECT (id) ON matvw_col TO " + role)

	limited := src.Clone()
	limited.Handle += "_limited"
	limited.Location = withUser(t, src.Location, role, password)
	th.Add(limited)
	grip := th.Open(limited)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	want := []string{"matvw", "matvw_col", "tbl"}
	got, err := grip.SQLDriver().ListTableNames(th.Context, db, "", true, true)
	require.NoError(t, err)
	require.Equal(t, want, got)

	srcMeta, err := grip.SourceMetadata(th.Context, false)
	require.NoError(t, err)
	require.Equal(t, want, srcMeta.TableNames())

	// By name, it isn't found, as for a table that the user has no access to.
	// If it were another error, a diff with a source whose user can read the
	// materialized view would fail, instead of treating it as missing.
	exec("CREATE TABLE tbl_unreadable (id INT)")
	exec("CREATE MATERIALIZED VIEW matvw_unreadable AS SELECT * FROM tbl")
	for _, name := range []string{"tbl_unreadable", "matvw_unreadable"} {
		_, err = grip.TableMetadata(th.Context, name)
		require.True(t, errz.Has[*driver.NotExistError](err), "%s: %v", name, err)
	}
}
