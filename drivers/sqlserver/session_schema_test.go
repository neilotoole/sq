package sqlserver_test

import (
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
// the user's default schema. SQL Server can't change a session's default
// schema, so each statement must name the schema. See #2352.
func TestSchemaOverride_Writes(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.MS)
	defaultDB := th.OpenDB(src)
	defaultDrvr := th.Open(src).SQLDriver()
	ctx := th.Context

	// The names have characters that need quoting.
	schma := stringz.UniqSuffix(`gh2352 "s].x'`)
	tbl := stringz.UniqTableName(`gh2352_t"].x'`)
	const tblCopy, tblNew = "gh2352_copy", "gh2352_new"
	t.Cleanup(func() {
		// DropSchema can't drop the tables of a schema with such a name.
		for _, x := range []tablefq.T{
			{Table: tbl},
			{Schema: schma, Table: tbl},
			{Schema: schma, Table: tblCopy},
			{Schema: schma, Table: tblCopy + "2"},
			{Schema: schma, Table: tblNew},
		} {
			assert.NoError(t, defaultDrvr.DropTable(ctx, defaultDB, x, true))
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
		exec("CREATE TABLE " + x.tbl.String() + " (id INT IDENTITY PRIMARY KEY, name NVARCHAR(20))")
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

	// Batch insert. An explicit ID needs SET IDENTITY_INSERT on the table.
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	bi, err := drvr.NewBatchInsert(ctx, "test", conn, conn, override, tbl, []string{"id", "name"})
	require.NoError(t, err)
	rec := []any{int64(10), "j"}
	require.NoError(t, bi.Munge(rec))
	bi.RecordCh <- rec
	close(bi.RecordCh)
	require.NoError(t, <-bi.ErrCh)

	// IDENTITY_INSERT can be ON for one table of a session, so close conn.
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
	regDrvr, err := th.Registry().DriverFor(src.Type)
	require.NoError(t, err)
	for i, d := range []driver.SQLDriver{drvr, regDrvr.(driver.SQLDriver)} {
		affected, err = d.Truncate(ctx, override, tbl, true)
		require.NoError(t, err)
		require.Equal(t, []int64{3, 1}[i], affected)
		require.Zero(t, count(fqAlt))
		exec("INSERT INTO " + fqAlt.String() + " (name) VALUES ('z')")
		var id int
		require.NoError(t, defaultDB.QueryRowContext(ctx, "SELECT id FROM "+fqAlt.String()).Scan(&id))
		require.Equal(t, 2, id, "Truncate reset the identity to 1, so the next is 2")
	}

	// Drop, both ways.
	require.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tbl), false))
	require.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tbl), true), "it's gone, so this is a no-op")
	exists, err = drvr.TableExists(ctx, db, tbl)
	require.NoError(t, err)
	require.False(t, exists)

	// An explicit schema wins over the override.
	require.NoError(t, drvr.DropTable(ctx, db, fqCopy, true))

	require.Equal(t, 3, count(tablefq.New(tbl)), "the table in the default schema must not change")
}

// TestSchemaOverride_MissingSchema verifies that if a source's schema override
// doesn't exist, writes fail rather than use the user's default schema.
func TestSchemaOverride_MissingSchema(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.MS)
	tbl := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

	missing := src.Clone()
	missing.Handle += "_missing"
	missing.Schema = "no_such_schema"
	th.Add(missing)
	grip := th.Open(missing)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = drvr.Truncate(th.Context, missing, tbl, true)
	require.Error(t, err)
	require.Error(t, drvr.DropTable(th.Context, db, tablefq.New(tbl), false))
	require.Error(t, drvr.CreateTable(th.Context, db,
		schema.NewTable("gh2352_missing", []string{"id"}, []kind.Kind{kind.Int})))
	_, err = drvr.PrepareInsertStmt(th.Context, db, tbl, []string{"actor_id"}, 1)
	require.Error(t, err)
	require.Equal(t, int64(sakila.TblActorCount), th.RowCount(src, tbl))
}
