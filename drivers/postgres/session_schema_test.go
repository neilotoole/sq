package postgres_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestSchemaOverride_Writes verifies that the driver of a source with a schema
// override changes tables in that schema, and not those of the same name in
// the default schema. See #2355.
func TestSchemaOverride_Writes(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	defaultDB := th.OpenDB(src)
	defaultDrvr := th.Open(src).SQLDriver()
	ctx := th.Context

	// The names have characters that need quoting.
	schma := stringz.UniqSuffix(`gh2355 "s.x'?`)
	tbl := stringz.UniqTableName(`gh2355_t".x'?`)
	tblCopy := stringz.UniqTableName("gh2355_copy") // It's also in the default schema.
	const tblNew = "gh2355_new"
	defaultSchema, err := defaultDrvr.CurrentSchema(ctx, defaultDB)
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, name := range []string{tbl, tblCopy} {
			assert.NoError(t, defaultDrvr.DropTable(ctx, defaultDB, tablefq.New(name), true))
		}
		assert.NoError(t, defaultDrvr.DropSchema(ctx, defaultDB, schma))
	})
	require.NoError(t, defaultDrvr.CreateSchema(ctx, defaultDB, schma))

	fqAlt := tablefq.T{Schema: schma, Table: tbl}
	exec := func(stmt string) {
		t.Helper()
		_, err := defaultDB.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	count := func(tbl tablefq.T) (n int) {
		t.Helper()
		require.NoError(t, defaultDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tbl.String()).Scan(&n))
		return n
	}

	// The table is in both schemas, with 2 rows in the override's.
	for _, x := range []struct {
		vals string
		tbl  tablefq.T
	}{
		{tbl: fqAlt, vals: "('a'), ('b')"},
		{tbl: tablefq.New(tbl), vals: "('a'), ('b'), ('c')"},
	} {
		exec("CREATE TABLE " + x.tbl.String() + " (id SERIAL PRIMARY KEY, name TEXT)")
		exec("INSERT INTO " + x.tbl.String() + " (name) VALUES " + x.vals)
	}

	override := src.Clone()
	override.Handle += "_override"
	override.Schema = schma
	th.Add(override)
	grip := th.Open(override)
	db, err := grip.DB(ctx)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	gotSchema, err := drvr.CurrentSchema(ctx, db)
	require.NoError(t, err)
	require.Equal(t, schma, gotSchema)

	// The table exists only in the default schema, so isn't the override's.
	const defaultOnly = sakila.TblActor
	exists, err := drvr.TableExists(ctx, db, defaultOnly)
	require.NoError(t, err)
	require.False(t, exists)
	exists, err = drvr.TableExists(ctx, db, tbl)
	require.NoError(t, err)
	require.True(t, exists)

	// An empty schema arg means the current schema.
	names, err := drvr.ListTableNames(ctx, db, "", true, true)
	require.NoError(t, err)
	require.Equal(t, []string{tbl}, names)

	// Batch insert.
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	bi, err := drvr.NewBatchInsert(ctx, "test", conn, conn, override, tbl, []string{"id", "name"})
	require.NoError(t, err)
	rec := []any{int64(10), "j"}
	require.NoError(t, bi.Munge(rec))
	bi.RecordCh <- rec
	close(bi.RecordCh)
	require.NoError(t, <-bi.ErrCh)
	require.NoError(t, conn.Close())
	require.Equal(t, 3, count(fqAlt))
	require.Equal(t, 3, count(tablefq.New(tbl)))

	// Update.
	execer, err := drvr.PrepareUpdateStmt(ctx, db, tbl, []string{"name"}, "id = 10")
	require.NoError(t, err)
	rec = []any{"k"}
	require.NoError(t, execer.Munge(rec))
	affected, err := execer.Exec(ctx, rec...)
	require.NoError(t, err)
	require.NoError(t, execer.Close())
	require.Equal(t, int64(1), affected, "the row with that ID is only in the override's table")

	// Copy.
	affected, err = drvr.CopyTable(ctx, db, tablefq.New(tbl), tablefq.New(tblCopy), true)
	require.NoError(t, err)
	require.Equal(t, int64(3), affected)
	fqCopy := tablefq.T{Schema: schma, Table: tblCopy}
	require.Equal(t, 3, count(fqCopy))

	// Alter. These also check that the new names are in the override's schema.
	require.NoError(t, drvr.AlterTableAddColumn(ctx, db, tblCopy, "extra", kind.Int))
	require.NoError(t, drvr.AlterTableRenameColumn(ctx, db, tblCopy, "extra", "extra2"))
	require.NoError(t, drvr.AlterTableRename(ctx, db, tblCopy, tblCopy+"2"))
	fqCopy.Table += "2"
	colTypes, err := drvr.TableColumnTypes(ctx, db, fqCopy.Table, []string{"extra2"})
	require.NoError(t, err)
	require.Len(t, colTypes, 1)

	// Create.
	require.NoError(t, drvr.CreateTable(ctx, db, schema.NewTable(tblNew, []string{"id"}, []kind.Kind{kind.Int})))
	require.Zero(t, count(tablefq.T{Schema: schma, Table: tblNew}))

	// Truncate, with the grip's driver, and with the registry's, as the CLI does.
	regDrvr, err := th.Registry().DriverFor(src.Type())
	require.NoError(t, err)
	for i, d := range []driver.SQLDriver{drvr, regDrvr.(driver.SQLDriver)} {
		affected, err = d.Truncate(ctx, override, tbl, true)
		require.NoError(t, err)
		require.Equal(t, []int64{3, 1}[i], affected)
		require.Zero(t, count(fqAlt))
		exec("INSERT INTO " + fqAlt.String() + " (name) VALUES ('z')")
		var id int
		require.NoError(t, defaultDB.QueryRowContext(ctx, "SELECT id FROM "+fqAlt.String()).Scan(&id))
		require.Equal(t, 1, id, "Truncate reset the sequence")
	}

	// Truncate uses the schema of its source arg, not that of its driver: the
	// source here has none, so this changes the default schema's table.
	fqDefaultCopy := tablefq.T{Schema: defaultSchema, Table: tblCopy}
	exec("CREATE TABLE " + fqDefaultCopy.String() + " (id INT)")
	exec("CREATE TABLE " + tablefq.T{Schema: schma, Table: tblCopy}.String() + " (id INT)")
	for _, x := range []tablefq.T{fqDefaultCopy, {Schema: schma, Table: tblCopy}} {
		exec("INSERT INTO " + x.String() + " VALUES (1)")
	}
	affected, err = drvr.Truncate(ctx, src, tblCopy, false)
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)
	require.Zero(t, count(fqDefaultCopy))
	require.Equal(t, 1, count(tablefq.T{Schema: schma, Table: tblCopy}))

	// An explicit schema wins over the override.
	require.NoError(t, drvr.DropTable(ctx, db, fqDefaultCopy, true))
	exists, err = defaultDrvr.TableExists(ctx, defaultDB, tblCopy)
	require.NoError(t, err)
	require.False(t, exists)
	require.Equal(t, 1, count(tablefq.T{Schema: schma, Table: tblCopy}))

	// Drop, both ways.
	require.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tbl), false))
	require.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tbl), true), "it's gone, so this is a no-op")
	exists, err = drvr.TableExists(ctx, db, tbl)
	require.NoError(t, err)
	require.False(t, exists)

	require.Equal(t, 3, count(tablefq.New(tbl)), "the table in the default schema must not change")
}

// TestSchemaOverride_MissingSchema verifies that if a source's schema override
// doesn't exist, or doesn't have the table, writes fail rather than use the table
// in the default schema.
func TestSchemaOverride_MissingSchema(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	tbl := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

	const existing = "gh2355_empty"
	defaultDB, defaultDrvr := th.OpenDB(src), th.Open(src).SQLDriver()
	schma := stringz.UniqSuffix(existing)
	require.NoError(t, defaultDrvr.CreateSchema(th.Context, defaultDB, schma))
	t.Cleanup(func() { assert.NoError(t, defaultDrvr.DropSchema(th.Context, defaultDB, schma)) })

	for _, name := range []string{"no_such_schema", schma} {
		t.Run(name, func(t *testing.T) {
			missing := src.Clone()
			missing.Handle += "_" + name
			missing.Schema = name
			th.Add(missing)
			grip := th.Open(missing)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			_, err = drvr.Truncate(th.Context, missing, tbl, true)
			require.Error(t, err)
			require.Error(t, drvr.DropTable(th.Context, db, tablefq.New(tbl), false))
			_, err = drvr.CopyTable(th.Context, db, tablefq.New(tbl), tablefq.New("gh2355_copy"), true)
			require.Error(t, err)
			_, err = drvr.PrepareInsertStmt(th.Context, db, tbl, []string{"actor_id"}, 1)
			require.Error(t, err)
			_, err = drvr.PrepareUpdateStmt(th.Context, db, tbl, []string{"actor_id"}, "")
			require.Error(t, err)
			require.Error(t, drvr.AlterTableAddColumn(th.Context, db, tbl, "extra", kind.Int))

			// So sq creates the table, rather than insert into the other one.
			exists, err := drvr.TableExists(th.Context, db, tbl)
			require.NoError(t, err)
			require.False(t, exists)
			names, err := drvr.ListTableNames(th.Context, db, "", true, true)
			require.NoError(t, err)
			require.Empty(t, names)

			err = drvr.CreateTable(th.Context, db, schema.NewTable(tbl, []string{"id"}, []kind.Kind{kind.Int}))
			if name == schma {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}

			require.Equal(t, int64(sakila.TblActorCount), th.RowCount(src, tbl))
		})
	}
}

// TestSchemaOverride_LongName verifies that a schema override that's longer than
// 63 bytes works: Postgres truncates it in statements, so the lookups must too.
func TestSchemaOverride_LongName(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	defaultDB, defaultDrvr := th.OpenDB(src), th.Open(src).SQLDriver()

	// The unique part is in the first 63 bytes.
	schma := stringz.UniqSuffix("gh2355_long") + strings.Repeat("x", 70)
	require.NoError(t, defaultDrvr.CreateSchema(th.Context, defaultDB, schma))
	t.Cleanup(func() { assert.NoError(t, defaultDrvr.DropSchema(th.Context, defaultDB, schma)) })

	long := src.Clone()
	long.Handle += "_long"
	long.Schema = schma
	th.Add(long)
	grip := th.Open(long)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	const tbl = "gh2355_t"
	require.NoError(t, drvr.CreateTable(th.Context, db, schema.NewTable(tbl, []string{"id"}, []kind.Kind{kind.Int})))
	exists, err := drvr.TableExists(th.Context, db, tbl)
	require.NoError(t, err)
	require.True(t, exists)
	names, err := drvr.ListTableNames(th.Context, db, "", true, true)
	require.NoError(t, err)
	require.Equal(t, []string{tbl}, names)
	execer, err := drvr.PrepareInsertStmt(th.Context, db, tbl, []string{"id"}, 1)
	require.NoError(t, err)
	require.NoError(t, execer.Close())
}
