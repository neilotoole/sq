package clickhouse_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestSchemaOverride_SessionSchema verifies that a schema override is the
// current database of every connection, as on Postgres and MySQL, so that
// native SQL, and statements that sq runs on an unqualified table, use it.
// See #1744.
func TestSchemaOverride_SessionSchema(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH)
	defaultDB := th.OpenDB(src)

	dbName := stringz.UniqSuffix("gh1744 db")
	tbl := stringz.UniqTableName("gh1744_tbl")
	quoted := "`" + dbName + "`"
	t.Cleanup(func() {
		for _, stmt := range []string{"DROP DATABASE IF EXISTS " + quoted, "DROP TABLE IF EXISTS " + tbl} {
			_, err := defaultDB.ExecContext(th.Context, stmt)
			assert.NoError(t, err)
		}
	})
	// The table is in both databases.
	const def = " (id Int64) ENGINE = MergeTree ORDER BY id AS SELECT number FROM numbers"
	for _, stmt := range []string{
		"CREATE DATABASE " + quoted,
		"CREATE TABLE " + tbl + def + "(3)",
		"CREATE TABLE " + quoted + "." + tbl + def + "(2)",
	} {
		_, err := defaultDB.ExecContext(th.Context, stmt)
		require.NoError(t, err, stmt)
	}

	override := src.Clone()
	override.Handle += "_override"
	override.Schema = dbName
	th.Add(override)

	grip := th.Open(override)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	gotSchema, err := drvr.CurrentSchema(th.Context, db)
	require.NoError(t, err)
	require.Equal(t, dbName, gotSchema)

	// Every connection in the pool gets the override, not only the first:
	// hold two at once.
	for range 2 {
		conn, err := db.Conn(th.Context)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		var count int
		require.NoError(t, conn.QueryRowContext(th.Context, "SELECT count() FROM "+tbl).Scan(&count))
		require.Equal(t, 2, count)
	}

	// A batch insert opens a connection of its own.
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	bi, err := drvr.NewBatchInsert(th.Context, "test", conn, conn, override, tbl, []string{"id"})
	require.NoError(t, err)
	rec := []any{int64(10)}
	require.NoError(t, bi.Munge(rec))
	bi.RecordCh <- rec
	close(bi.RecordCh)
	require.NoError(t, <-bi.ErrCh)
	require.NoError(t, conn.Close())

	// So does Truncate.
	affected, err := drvr.Truncate(th.Context, override, tbl, false)
	require.NoError(t, err)
	require.Equal(t, int64(3), affected)
	var count int
	require.NoError(t, defaultDB.QueryRowContext(th.Context, "SELECT count() FROM "+quoted+"."+tbl).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, defaultDB.QueryRowContext(th.Context, "SELECT count() FROM "+tbl).Scan(&count))
	require.Equal(t, 3, count, "the table in the default database must not change")
}

// TestSchemaOverride_MissingSchema verifies that a source whose schema
// override doesn't exist can't be opened: ClickHouse refuses the connection.
func TestSchemaOverride_MissingSchema(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH).Clone()
	src.Handle += "_missing"
	src.Schema = "no_such_schema"
	th.Add(src)

	_, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
	require.ErrorContains(t, err, "Database no_such_schema does not exist")
}
