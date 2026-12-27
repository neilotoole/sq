package duckdb_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestSchemaOverride_SessionSchema verifies that a schema override is the
// current schema of every connection, as on Postgres and MySQL, so that
// CurrentSchema, native SQL and the source metadata follow it, not only the
// table names SLQ renders. See #1744.
func TestSchemaOverride_SessionSchema(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "session_schema.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(),
		`CREATE SCHEMA alt; CREATE TABLE alt.t (id INTEGER); INSERT INTO alt.t VALUES (1), (2)`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@session_schema",
		Type:     drivertype.DuckDB,
		Location: "duckdb://" + dbPath,
		Schema:   "alt",
	}
	th.Add(src)

	grip, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	gotSchema, err := grip.SQLDriver().CurrentSchema(th.Context, db)
	require.NoError(t, err)
	require.Equal(t, "alt", gotSchema)

	// Every connection in the pool gets the override, not only the first:
	// hold two at once.
	conn1, err := db.Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn1.Close() })
	conn2, err := db.Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn2.Close() })
	for _, conn := range []*sql.Conn{conn1, conn2} {
		var count int
		require.NoError(t, conn.QueryRowContext(th.Context, `SELECT count(*) FROM t`).Scan(&count))
		require.Equal(t, 2, count)
	}

	md, err := grip.SourceMetadata(th.Context, true)
	require.NoError(t, err)
	require.Equal(t, "alt", md.Schema)
}

// TestSchemaOverride_NoOverride verifies that without a schema override the
// current schema stays DuckDB's default, main.
func TestSchemaOverride_NoOverride(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@no_schema_override",
		Type:     drivertype.DuckDB,
		Location: "duckdb://" + filepath.Join(tu.TempDir(t), "no_override.duckdb"),
	}
	th.Add(src)

	grip, err := th.Grips().Open(th.Context, src, driver.ModeReadWrite)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	gotSchema, err := grip.SQLDriver().CurrentSchema(th.Context, db)
	require.NoError(t, err)
	require.Equal(t, "main", gotSchema)
}

// TestSchemaOverride_MissingSchema verifies that a schema override that
// doesn't exist leaves the connection on DuckDB's default schema, as before,
// rather than failing the open: sq doesn't check a config schema when it
// opens a source, and SLQ can be rendered for one without reading it.
func TestSchemaOverride_MissingSchema(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@missing_schema_override",
		Type:     drivertype.DuckDB,
		Location: "duckdb://" + filepath.Join(tu.TempDir(t), "missing_schema.duckdb"),
		Schema:   "no_such_schema",
	}
	th.Add(src)

	grip, err := th.Grips().Open(th.Context, src, driver.ModeReadWrite)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	gotSchema, err := grip.SQLDriver().CurrentSchema(th.Context, db)
	require.NoError(t, err)
	require.Equal(t, "main", gotSchema)
}

// TestSchemaOverride_SpecialChars verifies that a schema override whose name
// has a character that's special in a qualified name, a quoted identifier or a
// string literal is the session's current schema. See #2168.
func TestSchemaOverride_SpecialChars(t *testing.T) {
	for _, schemaName := range []string{"a.b", `a"b`, "a'b", "a b", "main.t"} {
		t.Run(schemaName, func(t *testing.T) {
			dbPath := filepath.Join(tu.TempDir(t), "special_chars.duckdb")
			rawDB, err := sql.Open("duckdb", dbPath)
			require.NoError(t, err)
			_, err = rawDB.ExecContext(context.Background(), `CREATE SCHEMA `+stringz.DoubleQuote(schemaName))
			require.NoError(t, err)
			require.NoError(t, rawDB.Close())

			th := testh.New(t)
			src := &source.Source{
				Handle:   "@special_chars",
				Type:     drivertype.DuckDB,
				Location: "duckdb://" + dbPath,
				Schema:   schemaName,
			}
			th.Add(src)

			grip, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
			require.NoError(t, err)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			gotSchema, err := grip.SQLDriver().CurrentSchema(th.Context, db)
			require.NoError(t, err)
			require.Equal(t, schemaName, gotSchema)
		})
	}
}
