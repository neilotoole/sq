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

// TestTableMetadata_SchemaOverride verifies that TableMetadata doesn't return
// a driver.NotExistError when the source has a schema override. The lookup
// searches the default schema, not the override, so a table that exists only
// in the override schema isn't found there, and isn't missing either: a query
// against the source, which applies the override, finds it.
func TestTableMetadata_SchemaOverride(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "override.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(),
		`CREATE SCHEMA reporting; CREATE TABLE reporting.orders (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@override",
		Type:     drivertype.DuckDB,
		Location: "duckdb://" + dbPath,
		Schema:   "reporting",
	}
	th.Add(src)

	md, err := openReadOnly(t, th, src).TableMetadata(th.Context, "orders")
	require.Error(t, err)
	require.Nil(t, md)
	require.False(t, errz.Has[*driver.NotExistError](err),
		"with a schema override, not found in the default schema isn't NotExistError")

	// Without the override, the same lookup is authoritative.
	src2 := src.Clone()
	src2.Handle = "@no_override"
	src2.Schema = ""
	th.Add(src2)
	_, err = openReadOnly(t, th, src2).TableMetadata(th.Context, "orders")
	require.True(t, errz.Has[*driver.NotExistError](err))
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
