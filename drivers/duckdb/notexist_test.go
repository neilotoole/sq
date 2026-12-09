package duckdb_test

import (
	"context"
	"database/sql"
	"path/filepath"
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
	grip := th.Open(src)

	md, err := grip.TableMetadata(th.Context, "orders")
	require.Error(t, err)
	require.Nil(t, md)
	require.False(t, errz.Has[*driver.NotExistError](err),
		"with a schema override, not found in the default schema isn't NotExistError")

	// Without the override, the same lookup is authoritative.
	src2 := src.Clone()
	src2.Handle = "@no_override"
	src2.Schema = ""
	th.Add(src2)
	_, err = th.Open(src2).TableMetadata(th.Context, "orders")
	require.True(t, errz.Has[*driver.NotExistError](err))
}

// TestTableMetadata_SchemaOverrideIsDefault verifies that a schema override
// that names the schema the lookup searches anyway doesn't stop a missing
// table being reported as driver.NotExistError.
func TestTableMetadata_SchemaOverrideIsDefault(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "override_default.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(), `CREATE TABLE t (id INTEGER)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@override_default",
		Type:     drivertype.DuckDB,
		Location: "duckdb://" + dbPath,
		Schema:   "main",
	}
	th.Add(src)

	_, err = th.Open(src).TableMetadata(th.Context, "does_not_exist")
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
}
