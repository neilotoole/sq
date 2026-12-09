package duckdb_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestTableMetadata_SchemaOverride verifies that TableMetadata searches the
// source's schema override, as a query against the source does. DuckDB
// ignores case in a schema name, so "REPORTING" names the schema reporting
// too.
func TestTableMetadata_SchemaOverride(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "override.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(),
		`CREATE SCHEMA reporting; CREATE TABLE reporting.orders (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, override := range []string{"reporting", "REPORTING"} {
		src := &source.Source{
			Handle:   "@override_" + strconv.Itoa(i),
			Type:     drivertype.DuckDB,
			Location: "duckdb://" + dbPath,
			Schema:   override,
		}
		th.Add(src)

		md, err := openReadOnly(t, th, src).TableMetadata(th.Context, "orders")
		require.NoError(t, err, "override %q", override)
		require.Equal(t, "reporting.orders", md.FQName)
	}

	// Without the override, the table isn't in the default schema.
	src := &source.Source{
		Handle:   "@no_override",
		Type:     drivertype.DuckDB,
		Location: "duckdb://" + dbPath,
	}
	th.Add(src)
	_, err = openReadOnly(t, th, src).TableMetadata(th.Context, "orders")
	require.True(t, errz.Has[*driver.NotExistError](err))
}

// TestTableMetadata_BrokenView verifies that TableMetadata doesn't return a
// driver.NotExistError for a view whose table was dropped. Reading the view
// fails because its table doesn't exist, but the view does, so sq diff
// mustn't treat it as absent. One view is in the default schema, and the
// other only in a schema override.
func TestTableMetadata_BrokenView(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "broken_view.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(), `CREATE SCHEMA reporting;
CREATE TABLE main.base (id INTEGER);
CREATE VIEW main.v AS SELECT * FROM main.base;
DROP TABLE main.base;
CREATE TABLE reporting.base (id INTEGER);
CREATE VIEW reporting.w AS SELECT * FROM reporting.base;
DROP TABLE reporting.base`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, tc := range []struct{ override, view string }{{"", "v"}, {"reporting", "w"}} {
		src := &source.Source{
			Handle:   "@broken_view_" + strconv.Itoa(i),
			Type:     drivertype.DuckDB,
			Location: "duckdb://" + dbPath,
			Schema:   tc.override,
		}
		th.Add(src)

		_, err = openReadOnly(t, th, src).TableMetadata(th.Context, tc.view)
		require.Error(t, err, "override %q", tc.override)
		require.False(t, errz.Has[*driver.NotExistError](err), "override %q: %v", tc.override, err)
	}
}

// openReadOnly opens src read-only. The tests in this file open the same file
// from more than one source, which Windows allows only read-only.
func openReadOnly(t *testing.T, th *testh.Helper, src *source.Source) driver.Grip {
	t.Helper()
	grip, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
	require.NoError(t, err)
	return grip
}

// TestTableMetadata_SchemaOverrideIsDefault verifies that a schema override
// that names the schema the lookup searches anyway doesn't stop a missing
// table being reported as driver.NotExistError. DuckDB ignores case in a
// schema name, so "MAIN" names the schema main too.
func TestTableMetadata_SchemaOverrideIsDefault(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "override_default.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(), `CREATE TABLE t (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	for i, override := range []string{"main", "MAIN"} {
		src := &source.Source{
			Handle:   "@override_default_" + strconv.Itoa(i),
			Type:     drivertype.DuckDB,
			Location: "duckdb://" + dbPath,
			Schema:   override,
		}
		th.Add(src)

		_, err = openReadOnly(t, th, src).TableMetadata(th.Context, "does_not_exist")
		require.True(t, errz.Has[*driver.NotExistError](err), "override %q: %v", override, err)
	}
}
