package sqlite3

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestSchemaOverride verifies that the driver's methods use its schema override,
// and leave a table of the same name in main unchanged (gh2378). The schema is an
// attached database.
func TestSchemaOverride(t *testing.T) {
	ctx := context.Background()
	src := &source.Source{
		Handle:   "@sl",
		Location: location.Parse(drivertype.SQLite, Prefix+filepath.ToSlash(filepath.Join(tu.TempDir(t), "t.db"))),
	}
	base := &driveri{log: lgt.New(t)}
	sqlDB, err := base.doOpen(ctx, src, driver.ModeReadWrite)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	// Only the connection that attaches the schema can see it.
	db, err := sqlDB.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, base.CreateSchema(ctx, db, "aux2"))
	d := base.withSchema("aux2")

	exec := func(stmt string) {
		t.Helper()
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	queryInt := func(query string) (n int) {
		t.Helper()
		require.NoError(t, db.QueryRowContext(ctx, query).Scan(&n), query)
		return n
	}
	ddl := func(schma, tbl string) (s string) {
		t.Helper()
		require.NoError(t, db.QueryRowContext(ctx,
			"SELECT sql FROM "+schma+".sqlite_master WHERE name = ?", tbl).Scan(&s))
		return s
	}

	// Only main has the table.
	const mainDDL = "CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, val INTEGER)"
	exec(mainDDL)
	exec("INSERT INTO t VALUES (1, 1), (2, 2), (100, 3)")
	exists, err := d.TableExists(ctx, db, "t")
	require.NoError(t, err)
	require.False(t, exists)
	names, err := d.ListTableNames(ctx, db, "", true, true)
	require.NoError(t, err)
	require.Empty(t, names)
	_, err = d.TableColumnTypes(ctx, db, "t", nil)
	require.Error(t, err)
	_, err = d.CopyTable(ctx, db, tablefq.New("t"), tablefq.New("t_copy"), true)
	require.Error(t, err)
	require.Error(t, d.DropTable(ctx, db, tablefq.New("t"), false))
	require.NoError(t, d.DropTable(ctx, db, tablefq.New("t"), true))
	require.Error(t, d.AlterTableRename(ctx, db, "t", "t_new"))
	require.Error(t, d.AlterTableColumnKinds(ctx, db, "t", []string{"val"}, []kind.Kind{kind.Text}))

	// Now both have it.
	tblDef := schema.NewTable("t", []string{"id", "val"}, []kind.Kind{kind.Int, kind.Int})
	tblDef.PKColName, tblDef.AutoIncrement = "id", true
	require.NoError(t, d.CreateTable(ctx, db, tblDef))
	exists, err = d.TableExists(ctx, db, "T")
	require.NoError(t, err)
	require.True(t, exists)

	ins, err := d.PrepareInsertStmt(ctx, db, "t", []string{"id", "val"}, 1)
	require.NoError(t, err)
	_, err = ins.Exec(ctx, 10, 20)
	require.NoError(t, err)
	require.NoError(t, ins.Close())
	upd, err := d.PrepareUpdateStmt(ctx, db, "t", []string{"val"}, "id = 10")
	require.NoError(t, err)
	_, err = upd.Exec(ctx, 30)
	require.NoError(t, err)
	require.NoError(t, upd.Close())
	require.Equal(t, 30, queryInt("SELECT val FROM aux2.t"))

	// The rebuilt table keeps its own sequence, and not that of main.t.
	exec("INSERT INTO aux2.t VALUES (50, 1)")
	exec("DELETE FROM aux2.t WHERE id = 50")
	require.NoError(t, d.AlterTableColumnKinds(ctx, db, "t", []string{"val"}, []kind.Kind{kind.Text}))
	require.Contains(t, ddl("aux2", "t"), `"val" TEXT`)
	require.Equal(t, 50, queryInt("SELECT seq FROM aux2.sqlite_sequence WHERE name = 't'"))

	require.NoError(t, d.AlterTableAddColumn(ctx, db, "t", "c", kind.Text))
	require.NoError(t, d.AlterTableRenameColumn(ctx, db, "t", "c", "d"))
	copied, err := d.CopyTable(ctx, db, tablefq.New("t"), tablefq.New("t_copy"), true)
	require.NoError(t, err)
	require.Equal(t, int64(1), copied)
	require.NoError(t, d.AlterTableRename(ctx, db, "t_copy", "t_copy2"))
	names, err = d.ListTableNames(ctx, db, "", true, true)
	require.NoError(t, err)
	require.Equal(t, []string{"t", "t_copy2"}, names)
	require.NoError(t, d.DropTable(ctx, db, tablefq.New("t"), false))

	// A name that has a schema keeps it.
	require.Equal(t, `"main"."t"`, d.qualify(tablefq.T{Schema: "main", Table: "t"}).String())

	names, err = base.ListTableNames(ctx, db, "main", true, true)
	require.NoError(t, err)
	require.Equal(t, []string{"t"}, names)
	require.Equal(t, mainDDL, ddl("main", "t"))
	require.Equal(t, 3, queryInt("SELECT count(*) FROM main.t"))
	require.Equal(t, 100, queryInt("SELECT seq FROM main.sqlite_sequence WHERE name = 't'"))
}

// TestTableExists_PragmaNamedTable verifies that a user's table that's named like
// the pragma that TableExists reads isn't used instead of it.
func TestTableExists_PragmaNamedTable(t *testing.T) {
	ctx := context.Background()
	src := &source.Source{
		Handle:   "@sl",
		Location: location.Parse(drivertype.SQLite, Prefix+filepath.ToSlash(filepath.Join(tu.TempDir(t), "t.db"))),
	}
	d := &driveri{log: lgt.New(t)}
	db, err := d.doOpen(ctx, src, driver.ModeReadWrite)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.ExecContext(ctx, "CREATE TABLE pragma_database_list (name TEXT); CREATE TABLE t (id INTEGER)")
	require.NoError(t, err)

	exists, err := d.withSchema("main").TableExists(ctx, db, "t")
	require.NoError(t, err)
	require.True(t, exists)
}

// TestTruncate_SchemaOverride verifies that Truncate uses the schema of the
// source, whatever the driver's own is, and still resets the sequence (gh2378).
func TestTruncate_SchemaOverride(t *testing.T) {
	ctx := context.Background()
	src := &source.Source{
		Handle:   "@sl",
		Location: location.Parse(drivertype.SQLite, Prefix+filepath.ToSlash(filepath.Join(tu.TempDir(t), "t.db"))),
	}
	d := &driveri{log: lgt.New(t)}
	db, err := d.doOpen(ctx, src, driver.ModeReadWrite)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.ExecContext(ctx,
		"CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT); INSERT INTO t VALUES (1), (2)")
	require.NoError(t, err)

	for _, schma := range []string{"nope", "temp"} {
		src.Schema = schma
		_, err = d.Truncate(ctx, src, "t", true)
		require.ErrorContains(t, err, "no such table: "+schma+".t")
	}

	src.Schema = "main"
	affected, err := d.withSchema("nope").Truncate(ctx, src, "t", true)
	require.NoError(t, err)
	require.Equal(t, int64(2), affected)
	var seq int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name = 't'").Scan(&seq))
	require.Zero(t, seq)
}
