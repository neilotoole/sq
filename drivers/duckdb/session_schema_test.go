package duckdb_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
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
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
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
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(tu.TempDir(t), "no_override.duckdb")),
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
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(tu.TempDir(t), "missing_schema.duckdb")),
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
				Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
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

// TestSchemaOverride_Writes verifies that the driver of a source with a schema
// override changes tables in that schema, and not those of the same name in
// main. See #2355.
func TestSchemaOverride_Writes(t *testing.T) {
	for _, tc := range []struct {
		name, schema, override string
	}{
		// SCHEMA.TABLE is ambiguous if the database has the schema's name.
		{name: "db_name", schema: "sales", override: "sales"},
		{name: "other_case", schema: "Alt", override: "aLT"},
		{name: "special_chars", schema: `a"b.c'd?`, override: `a"b.c'd?`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The names have characters that need quoting.
			const tbl, tblCopy = `t".x'?`, "t_copy"
			fqAlt := tablefq.T{Catalog: "sales", Schema: tc.schema, Table: tbl}
			fqMain := tablefq.T{Catalog: "sales", Schema: "main", Table: tbl}

			th := testh.New(t)
			src := &source.Source{
				Handle:   "@schema_writes",
				Type:     drivertype.DuckDB,
				Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(tu.TempDir(t), "sales.duckdb")),
			}
			execDuckDB(t, src,
				"CREATE SCHEMA "+stringz.DoubleQuote(tc.schema),
				"CREATE TABLE "+fqAlt.String()+" (id INTEGER, name TEXT, mood ENUM ('ok', 'sad'))",
				"INSERT INTO "+fqAlt.String()+" (id) VALUES (1), (2)",
				"CREATE TABLE "+fqMain.String()+" (id INTEGER, name TEXT, mood ENUM ('ok', 'sad'))",
				"INSERT INTO "+fqMain.String()+" (id) VALUES (1), (2), (3)",
				"CREATE TABLE main.main_only (id INTEGER)")

			src.Schema = tc.override
			th.Add(src)
			ctx := th.Context
			grip, err := th.Grips().Open(ctx, src, driver.ModeReadWrite)
			require.NoError(t, err)
			db, err := grip.DB(ctx)
			require.NoError(t, err)
			drvr := grip.SQLDriver()
			count := func(tbl tablefq.T) (n int) {
				t.Helper()
				require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl.String()).Scan(&n))
				return n
			}

			exists, err := drvr.TableExists(ctx, db, "main_only")
			require.NoError(t, err)
			require.False(t, exists)
			exists, err = drvr.TableExists(ctx, db, tbl)
			require.NoError(t, err)
			require.True(t, exists)
			names, err := drvr.ListTableNames(ctx, db, "", true, true)
			require.NoError(t, err)
			require.Equal(t, []string{tbl}, names)

			// The Appender doesn't support an enum, so the second batch uses INSERT.
			for i, col := range []string{"name", "mood"} {
				conn, err := db.Conn(ctx)
				require.NoError(t, err)
				bi, err := drvr.NewBatchInsert(ctx, "test", conn, conn, src, tbl, []string{"id", col})
				require.NoError(t, err)
				rec := []any{int64(10), "ok"}
				require.NoError(t, bi.Munge(rec))
				bi.RecordCh <- rec
				close(bi.RecordCh)
				require.NoError(t, <-bi.ErrCh)
				require.NoError(t, conn.Close())
				require.Equal(t, 3+i, count(fqAlt))
			}

			execer, err := drvr.PrepareUpdateStmt(ctx, db, tbl, []string{"name"}, "id = 10")
			require.NoError(t, err)
			affected, err := execer.Exec(ctx, "k")
			require.NoError(t, err)
			require.NoError(t, execer.Close())
			require.Equal(t, int64(2), affected)

			affected, err = drvr.CopyTable(ctx, db, tablefq.New(tbl), tablefq.New(tblCopy), true)
			require.NoError(t, err)
			require.Equal(t, int64(4), affected)

			require.NoError(t, drvr.AlterTableAddColumn(ctx, db, tblCopy, "extra", kind.Int))
			require.NoError(t, drvr.AlterTableRenameColumn(ctx, db, tblCopy, "extra", "extra2"))
			require.NoError(t, drvr.AlterTableColumnKinds(ctx, db, tblCopy, []string{"extra2"}, []kind.Kind{kind.Text}))
			require.NoError(t, drvr.AlterTableRename(ctx, db, tblCopy, tblCopy+"2"))
			require.Equal(t, 4, count(tablefq.T{Catalog: "sales", Schema: tc.schema, Table: tblCopy + "2"}))
			colTypes, err := drvr.TableColumnTypes(ctx, db, tblCopy+"2", []string{"extra2"})
			require.NoError(t, err)
			require.Equal(t, "VARCHAR", colTypes[0].DatabaseTypeName())

			require.NoError(t, drvr.CreateTable(ctx, db, schema.NewTable("t_new", []string{"id"}, []kind.Kind{kind.Int})))
			require.Zero(t, count(tablefq.T{Catalog: "sales", Schema: tc.schema, Table: "t_new"}))

			// An explicit schema wins over the override.
			require.NoError(t, drvr.DropTable(ctx, db, tablefq.T{Schema: "main", Table: "main_only"}, false))

			require.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tbl), false))
			require.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tbl), true), "it's gone, so this is a no-op")
			require.Equal(t, 3, count(fqMain), "the table in main must not change")

			// Truncate opens the source itself, and the CLI calls it on the
			// registry's driver, which has no override of its own.
			require.NoError(t, th.Grips().Close())
			execDuckDB(t, src, "CREATE TABLE "+fqAlt.String()+" (id INTEGER)")
			regDrvr, err := th.Registry().SQLDriverFor(src.Type)
			require.NoError(t, err)
			for _, d := range []driver.SQLDriver{drvr, regDrvr} {
				execDuckDB(t, src, "INSERT INTO "+fqAlt.String()+" VALUES (1), (2)")
				affected, err = d.Truncate(ctx, src, tbl, true)
				require.NoError(t, err)
				require.Equal(t, int64(2), affected)
			}

			// It uses the schema of its source arg, not that of its driver.
			noOverride := src.Clone()
			noOverride.Schema = ""
			affected, err = drvr.Truncate(ctx, noOverride, tbl, true)
			require.NoError(t, err)
			require.Equal(t, int64(3), affected)
		})
	}
}

// TestSchemaOverride_WritesMissing verifies that if a source's schema override
// doesn't exist, or doesn't have the table, writes fail rather than use the
// table in main. See #2355.
func TestSchemaOverride_WritesMissing(t *testing.T) {
	const tbl = "t"
	for _, name := range []string{"no_such_schema", "empty"} {
		t.Run(name, func(t *testing.T) {
			th := testh.New(t)
			ctx := th.Context
			src := &source.Source{
				Handle:   "@schema_writes_missing",
				Type:     drivertype.DuckDB,
				Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(tu.TempDir(t), "missing.duckdb")),
				Schema:   name,
			}
			execDuckDB(t, src, "CREATE SCHEMA empty", "CREATE TABLE t (id INTEGER)", "INSERT INTO t VALUES (1), (2)")
			th.Add(src)

			regDrvr, err := th.Registry().SQLDriverFor(src.Type)
			require.NoError(t, err)
			_, err = regDrvr.Truncate(ctx, src, tbl, true)
			require.Error(t, err)

			grip, err := th.Grips().Open(ctx, src, driver.ModeReadWrite)
			require.NoError(t, err)
			db, err := grip.DB(ctx)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			require.Error(t, drvr.DropTable(ctx, db, tablefq.New(tbl), false))
			_, err = drvr.CopyTable(ctx, db, tablefq.New(tbl), tablefq.New("t_copy"), true)
			require.Error(t, err)
			_, err = drvr.PrepareInsertStmt(ctx, db, tbl, []string{"id"}, 1)
			require.Error(t, err)
			_, err = drvr.PrepareUpdateStmt(ctx, db, tbl, []string{"id"}, "")
			require.Error(t, err)
			require.Error(t, drvr.AlterTableAddColumn(ctx, db, tbl, "extra", kind.Int))

			// So sq creates the table, rather than insert into the other one.
			exists, err := drvr.TableExists(ctx, db, tbl)
			require.NoError(t, err)
			require.False(t, exists)
			names, err := drvr.ListTableNames(ctx, db, "", true, true)
			require.NoError(t, err)
			require.Empty(t, names)

			err = drvr.CreateTable(ctx, db, schema.NewTable(tbl, []string{"id"}, []kind.Kind{kind.Int}))
			if name == "empty" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}

			var n int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM main.t").Scan(&n))
			require.Equal(t, 2, n)
		})
	}
}

// execDuckDB executes stmts on src's database file, which must not be open.
func execDuckDB(t *testing.T, src *source.Source, stmts ...string) {
	t.Helper()
	db, err := sql.Open("duckdb", strings.TrimPrefix(src.Location.Reveal(), "duckdb://"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	for _, stmt := range stmts {
		_, err = db.ExecContext(context.Background(), stmt)
		require.NoError(t, err, stmt)
	}
}
