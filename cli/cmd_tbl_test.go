package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdTblCopy(t *testing.T) { //nolint:tparallel
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			srcTblHandle := src.Handle + "." + sakila.TblActor
			destTbl1 := stringz.UniqTableName(sakila.TblActor)

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The commands below write to the source.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The commands below write to the source.
			}

			// Register the drop before executing the copy: if the command or
			// an assertion below fails, the table must still be reaped from
			// the shared container. Helper.DropTable uses ifExists semantics,
			// so it's a no-op if the table was never created.
			t.Cleanup(func() { th.DropTable(src, tablefq.New(destTbl1)) })
			tr1 := testrun.New(th.Context, t, nil).Add(*src)
			err := tr1.Exec("tbl", "copy", "--data=false", srcTblHandle, src.Handle+"."+destTbl1)
			require.NoError(t, err)
			require.Equal(t, int64(0), th.RowCount(src, destTbl1),
				"should not have copied any rows because --data=false")

			// --data=true
			destTbl2 := stringz.UniqTableName(sakila.TblActor)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(destTbl2)) })
			tr2 := testrun.New(th.Context, t, nil).Add(*src)
			err = tr2.Exec("tbl", "copy", "--data=true", srcTblHandle, src.Handle+"."+destTbl2)
			require.NoError(t, err)
			require.Equal(t, int64(sakila.TblActorCount), th.RowCount(src, destTbl2),
				"should have copied rows because --data=true")
		})
	}
}

func TestCmdTblDrop(t *testing.T) { //nolint:tparallel
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The commands below write to the source.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The commands below write to the source.
			}

			// dropAfter=true registers an ifExists drop at creation time, so
			// the table is reaped even if an assertion below fails; it's a
			// no-op after the "tbl drop" command drops the table.
			destTblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			tblMeta, err := th.Open(src).TableMetadata(th.Context, destTblName, driver.WithRowCounts)
			require.NoError(t, err) // verify that the table exists
			// Oracle returns identifiers in their stored case (upper for
			// unquoted), so compare table names case-insensitively.
			if src.Type() == drivertype.Oracle {
				require.True(t, strings.EqualFold(destTblName, tblMeta.Name),
					"table name got %q want ~%q", tblMeta.Name, destTblName)
			} else {
				require.Equal(t, destTblName, tblMeta.Name)
			}
			require.Equal(t, new(int64(sakila.TblActorCount)), tblMeta.RowCount)

			err = testrun.New(th.Context, t, nil).Add(*src).Exec("tbl", "drop", src.Handle+"."+destTblName)
			require.NoError(t, err)

			tblMeta, err = th.Open(src).TableMetadata(th.Context, destTblName, driver.WithRowCounts)
			require.Error(t, err, "should get an error because the table was dropped")
			require.Nil(t, tblMeta)
		})
	}
}

// TestCmdTblTruncate_Placeholder verifies that "sq tbl truncate" resolves
// a secret placeholder in the source location before calling the driver,
// as the other commands do.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestCmdTblTruncate_Placeholder(t *testing.T) {
	const handle = "@sl3_ph"

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	destTblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)
	t.Setenv("SQ_TEST_SL3_LOC", src.Location.Reveal())

	tr := testrun.New(th.Context, t, nil)
	tr.Add(source.Source{
		Handle:   handle,
		Location: location.Parse(drivertype.SQLite, "${env:SQ_TEST_SL3_LOC}"),
	})

	err := tr.Exec("tbl", "truncate", handle+"."+destTblName)
	require.NoError(t, err)

	tblMeta, err := th.Open(src).TableMetadata(th.Context, destTblName, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, new(int64(0)), tblMeta.RowCount)
}

func TestCmdTblTruncate(t *testing.T) {
	t.Parallel()

	testCases := []string{sakila.MS, sakila.My, sakila.Maria, sakila.Pg, sakila.DBX, sakila.BQ}
	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The commands below write to the source.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The commands below write to the source.
			}

			destTblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			tblMeta, err := th.Open(src).TableMetadata(th.Context, destTblName, driver.WithRowCounts)
			require.NoError(t, err) // verify that the table exists
			require.Equal(t, destTblName, tblMeta.Name)
			require.Equal(t, new(int64(sakila.TblActorCount)), tblMeta.RowCount)

			err = testrun.New(th.Context, t, nil).Add(*src).Exec("tbl", "truncate", src.Handle+"."+destTblName)
			require.NoError(t, err)
			tblMeta, err = th.Open(src).TableMetadata(th.Context, destTblName, driver.WithRowCounts)
			require.NoError(t, err)
			require.Equal(t, new(int64(0)), tblMeta.RowCount)
		})
	}
}

// TestCmdTbl_SchemaOverride verifies that the commands that change a table use
// the source's schema, not the default schema, if both have a table of that
// name, or if only the default schema does. See #2352 and #2355.
func TestCmdTbl_SchemaOverride(t *testing.T) {
	t.Parallel()

	for _, handle := range []string{sakila.MS, sakila.Pg} {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)
			drvr := th.Open(src).SQLDriver()

			schma := stringz.UniqSuffix("gh2352_")
			tbl := stringz.UniqTableName("gh2352_t")
			tblCopy := stringz.UniqTableName("gh2352_copy")
			inDefault, inOverride := tablefq.New(tbl), tablefq.T{Schema: schma, Table: tbl}
			t.Cleanup(func() {
				th.DropTable(src, inDefault)
				th.DropTable(src, tablefq.New(tblCopy))
				assert.NoError(t, drvr.DropSchema(th.Context, db, schma))
			})

			require.NoError(t, drvr.CreateSchema(th.Context, db, schma))
			for _, stmt := range []string{
				"CREATE TABLE " + inOverride.String() + " (id INT)",
				"CREATE TABLE " + inDefault.String() + " (id INT)",
				"INSERT INTO " + inOverride.String() + " VALUES (1), (2)",
				"INSERT INTO " + inDefault.String() + " VALUES (1), (2), (3)",
			} {
				_, err := db.ExecContext(th.Context, stmt)
				require.NoError(t, err, stmt)
			}

			count := func(tbl tablefq.T) (n int) {
				t.Helper()
				require.NoError(t, db.QueryRowContext(th.Context, "SELECT COUNT(*) FROM "+tbl.String()).Scan(&n))
				return n
			}
			run := func(src source.Source, args ...string) error {
				t.Helper()
				return testrun.New(th.Context, t, nil).Add(src).Exec(args...)
			}

			// The flag, on the source that is also the destination.
			tblH, copyH := handle+"."+tbl, handle+"."+tblCopy
			require.NoError(t, run(*src, "."+tbl, "--src", handle, "--src.schema", schma, "--insert", tblH))
			require.Equal(t, 4, count(inOverride))

			override := *src
			override.Schema = schma

			require.NoError(t, run(override, "sql", "--src", handle, "--insert", tblH, "SELECT 9 AS id"))
			require.Equal(t, 5, count(inOverride))

			// The destination table doesn't exist, so sq creates it.
			require.NoError(t, run(override, tblH, "--insert", copyH))
			require.Equal(t, 5, count(tablefq.T{Schema: schma, Table: tblCopy}))
			require.NoError(t, run(override, "tbl", "drop", copyH))

			require.NoError(t, run(override, "tbl", "copy", tblH, copyH))
			require.Equal(t, 5, count(tablefq.T{Schema: schma, Table: tblCopy}))

			require.NoError(t, run(override, "tbl", "truncate", tblH))
			require.Zero(t, count(inOverride))

			require.NoError(t, run(override, "tbl", "drop", tblH))
			schemaTbls, err := drvr.ListTableNames(th.Context, db, schma, true, false)
			require.NoError(t, err)
			require.Equal(t, []string{tblCopy}, schemaTbls)

			require.Equal(t, 3, count(inDefault), "the table in the default schema must not change")
			exists, err := drvr.TableExists(th.Context, db, tblCopy)
			require.NoError(t, err)
			require.False(t, exists, "the copy must not be in the default schema")

			// The schema doesn't have the table now, so sq doesn't find it, and
			// --insert creates it.
			require.Error(t, run(override, "tbl", "truncate", tblH))
			require.Error(t, run(override, "tbl", "copy", tblH, handle+"."+tblCopy+"2"))
			require.Error(t, run(override, "tbl", "drop", tblH))
			require.NoError(t, run(override, "sql", "--src", handle, "--insert", tblH, "SELECT 9 AS id"))
			require.Equal(t, 1, count(inOverride))

			// A schema that doesn't exist is an error.
			override.Schema = "no_such_schema"
			require.Error(t, run(override, "tbl", "truncate", tblH))
			require.Error(t, run(override, "tbl", "copy", tblH, handle+"."+tblCopy+"2"))
			require.Error(t, run(override, "tbl", "drop", tblH))
			require.Error(t, run(override, "sql", "--src", handle, "--insert", tblH, "SELECT 9 AS id"))
			require.Equal(t, 3, count(inDefault))
		})
	}
}

// TestCmdTbl_SchemaOverride_DuckDB is like TestCmdTbl_SchemaOverride, but for
// DuckDB. The database has the same name as the schema, and so SCHEMA.TABLE is
// ambiguous. See #2355.
func TestCmdTbl_SchemaOverride_DuckDB(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := source.Source{
		Handle:   "@duck",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(tu.TempDir(t), "sales.duckdb")),
	}
	run := func(schma string, args ...string) (string, error) {
		t.Helper()
		src := src
		src.Schema = schma
		tr := testrun.New(th.Context, t, nil).Add(src)
		err := tr.Exec(args...)
		return strings.TrimSpace(tr.OutString()), err
	}
	requireOK := func(schma string, args ...string) {
		t.Helper()
		_, err := run(schma, args...)
		require.NoError(t, err)
	}
	requireCount := func(want, tbl string) {
		t.Helper()
		got, err := run("", "sql", "--csv", "--no-header", "SELECT count(*) FROM "+tbl)
		require.NoError(t, err)
		require.Equal(t, want, got, tbl)
	}

	for _, stmt := range []string{
		"CREATE SCHEMA sales",
		"CREATE TABLE sales.sales.t (id INTEGER)",
		"CREATE TABLE sales.main.t (id INTEGER)",
		"INSERT INTO sales.sales.t VALUES (1), (2)",
		"INSERT INTO sales.main.t VALUES (1), (2), (3)",
	} {
		requireOK("", "sql", stmt)
	}

	requireOK("sales", "sql", "--insert", "@duck.t", "SELECT 9 AS id")
	requireCount("3", "sales.sales.t")
	requireOK("sales", "sql", "--insert", "@duck.t_new", "SELECT 9 AS id")
	requireCount("1", "sales.sales.t_new")
	requireOK("SALES", "sql", "--insert", "@duck.t_new", "SELECT 9 AS id") // DuckDB ignores case.
	requireCount("2", "sales.sales.t_new")
	requireOK("sales", "tbl", "copy", "@duck.t", "@duck.t_copy")
	requireCount("3", "sales.sales.t_copy")
	requireOK("sales", "tbl", "truncate", "@duck.t")
	requireCount("0", "sales.sales.t")
	requireOK("sales", "tbl", "drop", "@duck.t")

	// Now only main has the table.
	for _, schma := range []string{"sales", "no_such_schema"} {
		for _, args := range [][]string{
			{"tbl", "truncate", "@duck.t"},
			{"tbl", "copy", "@duck.t", "@duck.t_copy2"},
			{"tbl", "drop", "@duck.t"},
		} {
			_, err := run(schma, args...)
			require.Error(t, err, "%s: %v", schma, args)
		}
	}
	_, err := run("no_such_schema", "sql", "--insert", "@duck.t", "SELECT 9 AS id")
	require.Error(t, err)
	requireOK("sales", "sql", "--insert", "@duck.t", "SELECT 9 AS id")
	requireCount("1", "sales.sales.t")
	requireCount("3", "sales.main.t")
}

// TestDuckDB_SchemaNamedLikeDatabase verifies queries and writes if a schema has
// the same name as the database, which DuckDB derives from the file name. DuckDB
// can't resolve "sales"."t" then. It also verifies that sq ignores the case of
// names, as DuckDB does. See #2365 and #2368.
func TestDuckDB_SchemaNamedLikeDatabase(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	dir := tu.TempDir(t)
	newSrc := func(handle, name string) source.Source {
		return source.Source{
			Handle:   handle,
			Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(dir, name)),
		}
	}
	sales, shop := newSrc("@sales", "sales.duckdb"), newSrc("@shop", "shop.duckdb")
	run := func(srcs []source.Source, args ...string) (string, error) {
		t.Helper()
		tr := testrun.New(th.Context, t, nil).Add(srcs...)
		if args[0] != "inspect" {
			args = append(args, "--csv", "--no-header")
		}
		err := tr.Exec(args...)
		return strings.TrimSpace(tr.OutString()), err
	}

	srcs := []source.Source{sales, shop} // The first is active.
	for _, args := range [][]string{
		{"@sales", "CREATE SCHEMA sales"},
		{"@sales", "CREATE TABLE sales.sales.t (id INTEGER)"},
		{"@sales", "INSERT INTO sales.sales.t VALUES (1)"},
		{"@sales", `CREATE TABLE sales.sales."Mixed" (id INTEGER, name TEXT)`},
		{"@sales", `INSERT INTO sales.sales."Mixed" VALUES (1, 'a')`},
		{"@sales", "CREATE TABLE sales.main.t (id INTEGER)"},
		{"@sales", "INSERT INTO sales.main.t VALUES (7)"},
		// Every DuckDB connection has databases of these names.
		{"@sales", "CREATE SCHEMA sales.temp"},
		{"@sales", "CREATE TABLE sales.temp.t (id INTEGER)"},
		{"@sales", "INSERT INTO sales.temp.t VALUES (4)"},
		{"@sales", "CREATE SCHEMA sales.system"},
		{"@sales", "CREATE TABLE sales.system.t (id INTEGER)"},
		{"@sales", "INSERT INTO sales.system.t VALUES (5)"},
		{"@shop", "CREATE TABLE t (id INTEGER)"},
		{"@shop", "INSERT INTO t VALUES (1)"},
	} {
		_, err := run(srcs, "sql", "--src", args[0], args[1])
		require.NoError(t, err, args)
	}

	for _, tc := range []struct {
		schema, query, want string
	}{
		{"sales", ".t", "1"},
		{"SALES", ".t", "1"},
		{"sales.sales", ".t", "1"},
		{"sales.", ".t", "7"}, // The database, and so its default schema.
		{"temp", ".t", "4"},
		{"System", ".t", "5"},
		{"sales", ".t | join(.Mixed, .id) | .name", "a"},
		{"sales", ".t | .[0:1] | join(.Mixed, .id) | .Mixed.name", "a"},
		{"sales", ".t | join(.Mixed, .id) | unique | .t.id", "1"},
		{"sales", ".t | join(@shop.t, .id) | .[0:1] | count", "1"},
		{"sales", ".t | .id | where(.id == 1) | .[0:1]", "1"},
	} {
		got, err := run(srcs, "--src.schema", tc.schema, tc.query)
		require.NoError(t, err, "%+v", tc)
		require.Equal(t, tc.want, got, "%+v", tc)
	}

	// The catalog has only the tables of its default schema.
	_, err := run(srcs, "--src.schema", "sales.", ".pg_tables")
	require.Error(t, err)
	for _, schma := range []string{"sales", "temp", "system"} {
		_, err = run(srcs, "inspect", "@sales.t", "--src.schema", schma)
		require.NoError(t, err, schma)
	}
	_, err = run(srcs, "--src.schema", "sales", ".t", "--insert", "@sales.t2")
	require.NoError(t, err)
	_, err = run(srcs, "sql", "--src.schema", "SaLeS", "--insert", "@sales.mIXED", "SELECT 2 AS ID")
	require.NoError(t, err)
	got, err := run(srcs, "sql", "SELECT (SELECT count(*) FROM sales.sales.t2), (SELECT sum(id) FROM sales.sales.mixed)")
	require.NoError(t, err)
	require.Equal(t, "1,3", got)

	// DuckDB finds this schema only without the name of the database.
	infoSchema := sales
	infoSchema.Schema = "information_schema"
	got, err = run([]source.Source{infoSchema}, `.schemata | where(.schema_name == "sales") | count`)
	require.NoError(t, err)
	require.Equal(t, "1", got)

	// The saved schema doesn't exist, but it's the name of the database.
	noSchema, noCatalog := shop, shop
	noSchema.Schema = "shop"
	_, err = run([]source.Source{noSchema}, ".t")
	require.Error(t, err, "the query must not read from main")

	// The saved catalog isn't the source's database.
	noCatalog.Catalog = "nope"
	for _, args := range [][]string{
		{".t"},
		{"tbl", "truncate", ".t"},
		{"tbl", "copy", ".t", ".t_copy"},
		{"tbl", "drop", ".t"},
		{"sql", "--insert", "@shop.t", "SELECT 2 AS id"},
		{"sql", "--insert", "@shop.t_new", "SELECT 2 AS id"},
	} {
		tr := testrun.New(th.Context, t, nil).Add(noCatalog)
		require.Error(t, tr.Exec(args...), "%v", args)
	}

	// It would be a database that the query attaches, but that takes several statements.
	_, err = run([]source.Source{noCatalog}, "sql", "--insert", "@shop.t",
		"ATTACH '"+filepath.ToSlash(filepath.Join(dir, "sales.duckdb"))+"' AS nope; SELECT 2 AS id")
	require.ErrorContains(t, err, "sql: --insert can't be used with several statements")

	// It's the name of a schema, which DuckDB would read from.
	noCatalog = sales
	noCatalog.Catalog = "temp"
	_, err = run([]source.Source{noCatalog}, ".t")
	require.Error(t, err)

	// The saved catalog is the source's database.
	noCatalog = shop
	noCatalog.Catalog = "shop"
	_, err = run([]source.Source{noCatalog}, ".t", "--insert", "@shop.t")
	require.NoError(t, err)
	got, err = run([]source.Source{shop}, "sql",
		"SELECT (SELECT count(*) FROM t), (SELECT count(*) FROM duckdb_tables())")
	require.NoError(t, err)
	require.Equal(t, "2,1", got)

	// A query that isn't valid doesn't open the source, which would create the
	// file.
	missing := newSrc("@missing", "missing.duckdb?access_mode=READ_WRITE")
	missing.Schema = "alt"
	for _, query := range []string{
		"@missing.t | where(.id > 0) | where(.id < 10)",
		"@missing.t:a | join(@shop.t:a, .id)",
	} {
		_, err = run([]source.Source{missing, shop}, query)
		require.Error(t, err, query)
		require.NoFileExists(t, filepath.Join(dir, "missing.duckdb"), query)
	}
}

// TestCmdTbl_SchemaOverride_SQLite is like TestCmdTbl_SchemaOverride, but for the
// drivers whose databases are SQLite underneath. The commands used the table in
// main if the source's schema didn't exist, or didn't have the table. See #2378.
func TestCmdTbl_SchemaOverride_SQLite(t *testing.T) {
	t.Parallel()

	for _, handle := range []string{"@sl", sakila.RQ} {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			var src source.Source
			if handle == sakila.RQ {
				src = *th.Source(handle)
			} else {
				src = source.Source{
					Handle: handle,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "t.db"))),
				}
			}
			run := func(schma string, args ...string) (string, error) {
				t.Helper()
				src := src
				src.Schema = schma
				tr := testrun.New(th.Context, t, nil).Add(src)
				err := tr.Exec(args...)
				return strings.TrimSpace(tr.OutString()), err
			}
			requireOK := func(schma string, args ...string) {
				t.Helper()
				_, err := run(schma, args...)
				require.NoError(t, err)
			}

			tbl := stringz.UniqTableName("gh2378_t")
			tblCopy, tblNew := tbl+"_copy", tbl+"_new"
			tblH, copyH, newH := handle+"."+tbl, handle+"."+tblCopy, handle+"."+tblNew
			t.Cleanup(func() {
				for _, name := range []string{tbl, tblCopy, tblNew} {
					_, err := run("", "sql", "DROP TABLE IF EXISTS "+name)
					assert.NoError(t, err)
				}
			})
			// requireTables requires that these are the test's only tables.
			requireTables := func(want ...string) {
				t.Helper()
				got, err := run("", "sql", "--csv", "--no-header",
					"SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE '"+tbl+"%' ORDER BY name")
				require.NoError(t, err)
				require.Equal(t, want, strings.Fields(got))
			}
			requireCount := func(want, tbl string) {
				t.Helper()
				got, err := run("", "sql", "--csv", "--no-header", "SELECT count(*) FROM "+tbl)
				require.NoError(t, err)
				require.Equal(t, want, got, tbl)
			}

			requireOK("", "sql", "CREATE TABLE "+tbl+" (id INTEGER)")
			requireOK("", "sql", "INSERT INTO "+tbl+" VALUES (1), (2)")

			// Every SQLite connection has the temp schema.
			for _, schma := range []string{"no_such_schema", "temp", "TEMP"} {
				for _, args := range [][]string{
					{tblH},
					{"tbl", "truncate", tblH},
					{"tbl", "copy", tblH, copyH},
					{"tbl", "copy", "--data=false", tblH, copyH},
					{"tbl", "drop", tblH},
					{"sql", "--src", handle, "--insert", tblH, "SELECT 9 AS id"},
					{"sql", "--src", handle, "--insert", newH, "SELECT 9 AS id"},
				} {
					_, err := run(schma, args...)
					require.Error(t, err, "%s: %v", schma, args)
					require.NotContains(t, err.Error(), "may have been created")
					requireTables(tbl)
					requireCount("2", tbl)
				}
			}

			for _, schma := range []string{"main", "MAIN"} { // SQLite ignores case.
				requireOK(schma, "sql", "--src", handle, "--insert", tblH, "SELECT 9 AS id")
				requireCount("3", tbl)
				requireOK(schma, "sql", "--src", handle, "--insert", newH, "SELECT 9 AS id")
				requireCount("1", tblNew)
				requireOK(schma, "tbl", "copy", tblH, copyH)
				requireCount("3", tblCopy)
				requireOK(schma, "tbl", "truncate", copyH)
				requireCount("0", tblCopy)
				requireOK(schma, "tbl", "drop", copyH, newH)
				requireTables(tbl)
				requireOK("", "sql", "DELETE FROM "+tbl+" WHERE id = 9")
			}
		})
	}
}

// requireUnsupported requires that err matches errors.ErrUnsupported, as
// sq's writes to a read-only source do.
func requireUnsupported(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, errors.ErrUnsupported)
	var fe *driver.FeatureUnavailableError
	require.ErrorAs(t, err, &fe)
	require.Equal(t, driver.ReasonDriver, fe.Reason)
	require.Equal(t, testh.ReadOnlyType, fe.Driver)
	require.Equal(t, "@ro", fe.Handle)
	require.Equal(t, "writes", fe.Feature)
}

func TestCmdTblCopyJSON(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	srcTblHandle := src.Handle + "." + sakila.TblActor

	t.Run("with data", func(t *testing.T) {
		destTbl := stringz.UniqTableName(sakila.TblActor)
		t.Cleanup(func() { th.DropTable(src, tablefq.New(destTbl)) })

		tr := testrun.New(th.Context, t, nil).Add(*src)
		err := tr.Exec("tbl", "copy", "--json", srcTblHandle, src.Handle+"."+destTbl)
		require.NoError(t, err)

		var got struct {
			Target       string `json:"target"`
			FromTable    string `json:"from_table"`
			ToTable      string `json:"to_table"`
			DataCopied   bool   `json:"data_copied"`
			RowsAffected *int64 `json:"rows_affected"`
		}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
		require.Equal(t, src.Handle, got.Target)
		require.Equal(t, sakila.TblActor, got.FromTable)
		require.Equal(t, destTbl, got.ToTable)
		require.True(t, got.DataCopied)
		require.NotNil(t, got.RowsAffected)
		require.Equal(t, int64(sakila.TblActorCount), *got.RowsAffected)
		require.NotContains(t, tr.Out.String(), "Copied table:")
	})

	t.Run("without data", func(t *testing.T) {
		destTbl := stringz.UniqTableName(sakila.TblActor)
		t.Cleanup(func() { th.DropTable(src, tablefq.New(destTbl)) })

		tr := testrun.New(th.Context, t, nil).Add(*src)
		err := tr.Exec("tbl", "copy", "-j", "--data=false", srcTblHandle, src.Handle+"."+destTbl)
		require.NoError(t, err)

		var got struct {
			Target       string `json:"target"`
			FromTable    string `json:"from_table"`
			ToTable      string `json:"to_table"`
			DataCopied   bool   `json:"data_copied"`
			RowsAffected *int64 `json:"rows_affected"`
		}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
		require.Equal(t, src.Handle, got.Target)
		require.Equal(t, sakila.TblActor, got.FromTable)
		require.Equal(t, destTbl, got.ToTable)
		require.False(t, got.DataCopied)
		require.Nil(t, got.RowsAffected)
		require.Equal(t, int64(0), th.RowCount(src, destTbl))
	})
}

func TestCmdTblTruncateJSON(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	srcTblHandle := src.Handle + "." + sakila.TblActor

	dest1 := stringz.UniqTableName(sakila.TblActor)
	dest2 := stringz.UniqTableName(sakila.TblActor)
	t.Cleanup(func() {
		th.DropTable(src, tablefq.New(dest1))
		th.DropTable(src, tablefq.New(dest2))
	})

	for _, dest := range []string{dest1, dest2} {
		tr := testrun.New(th.Context, t, nil).Add(*src)
		err := tr.Exec("tbl", "copy", srcTblHandle, src.Handle+"."+dest)
		require.NoError(t, err)
	}

	tr := testrun.New(th.Context, t, nil).Add(*src)
	err := tr.Exec("tbl", "truncate", "--json", src.Handle+"."+dest1, src.Handle+"."+dest2)
	require.NoError(t, err)

	var got []struct {
		Target       string `json:"target"`
		Table        string `json:"table"`
		RowsAffected *int64 `json:"rows_affected"`
	}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
	require.Len(t, got, 2)
	for i, wantTbl := range []string{dest1, dest2} {
		require.Equal(t, src.Handle, got[i].Target)
		require.Equal(t, wantTbl, got[i].Table)
		require.NotNil(t, got[i].RowsAffected)
		require.Equal(t, int64(sakila.TblActorCount), *got[i].RowsAffected)
		require.Equal(t, int64(0), th.RowCount(src, wantTbl))
	}
	require.NotContains(t, tr.Out.String(), "Truncated")
}

// TestCmdTblTruncate_PartialFailure tests that if a table can't be truncated,
// the command still reports the tables that it truncated before that one on
// stdout, and prints the error to stderr.
func TestCmdTblTruncate_PartialFailure(t *testing.T) {
	t.Parallel()

	const missingTbl = "no_such_table"

	testCases := []struct {
		name string
		args []string
		// want returns the expected stdout, given the truncated table.
		want func(handle, tbl string) string
	}{
		{
			name: "text",
			args: []string{"--text"},
			want: func(handle, tbl string) string {
				return fmt.Sprintf("Truncated %d rows from %s.%s\n", sakila.TblActorCount, handle, tbl)
			},
		},
		{
			name: "json",
			args: []string{"--json"},
			want: func(handle, tbl string) string {
				return fmt.Sprintf(`[
  {
    "target": %q,
    "table": %q,
    "rows_affected": %d
  }
]
`, handle, tbl, sakila.TblActorCount)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.SL3)
			tbl1 := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)
			tbl3 := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			// The missing table comes second, so tbl3 is never reached.
			args := append([]string{"tbl", "truncate"}, tc.args...)
			args = append(args, src.Handle+"."+tbl1, src.Handle+"."+missingTbl, src.Handle+"."+tbl3)
			tr := testrun.New(th.Context, t, nil).Add(*src)
			err := tr.Exec(args...)
			require.ErrorContains(t, err, missingTbl)
			require.Equal(t, tc.want(src.Handle, tbl1), tr.Out.String())
			require.Contains(t, tr.ErrOut.String(), "sq: no such table: "+missingTbl)
			require.Equal(t, int64(0), th.RowCount(src, tbl1))
			require.Equal(t, int64(sakila.TblActorCount), th.RowCount(src, tbl3))
		})
	}

	t.Run("first_table_fails", func(t *testing.T) {
		t.Parallel()

		th := testh.New(t)
		src := th.Source(sakila.SL3)
		tr := testrun.New(th.Context, t, nil).Add(*src)
		err := tr.Exec("tbl", "truncate", "--json", src.Handle+"."+missingTbl)
		require.ErrorContains(t, err, missingTbl)
		require.Empty(t, tr.Out.String())
		require.Contains(t, tr.ErrOut.String(), "sq: no such table: "+missingTbl)
	})
}

// TestCmdTbl_ActiveHandle tests that if the table is given as "@active.tbl",
// the output has the source's actual handle. The alias would refer to another
// source after the active source changes.
func TestCmdTbl_ActiveHandle(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	exec := func(args ...string) string {
		tr := testrun.New(th.Context, t, nil).Add(*src) // Add makes src active.
		require.NoError(t, tr.Exec(args...))
		return tr.Out.String()
	}
	newTbl := func() string {
		tbl := stringz.UniqTableName(sakila.TblActor)
		t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
		return tbl
	}

	tbl1, tbl2 := newTbl(), newTbl()
	got := exec("tbl", "copy", "--text", source.ActiveHandle+"."+sakila.TblActor, "."+tbl1)
	require.Equal(t, fmt.Sprintf("Copied table: %[1]s.%[2]s --> %[1]s.%[3]s (%[4]d rows copied)\n",
		src.Handle, sakila.TblActor, tbl1, sakila.TblActorCount), got)

	got = exec("tbl", "copy", "--json", "--compact", source.ActiveHandle+"."+sakila.TblActor, "."+tbl2)
	require.Equal(t, fmt.Sprintf(
		`{"target":%q,"from_table":%q,"to_table":%q,"data_copied":true,"rows_affected":%d}`+"\n",
		src.Handle, sakila.TblActor, tbl2, sakila.TblActorCount,
	), got)

	// This also tests that truncate has the --compact flag.
	got = exec("tbl", "truncate", "--json", "--compact", source.ActiveHandle+"."+tbl2)
	require.Equal(t, fmt.Sprintf(`[{"target":%q,"table":%q,"rows_affected":%d}]`+"\n",
		src.Handle, tbl2, sakila.TblActorCount), got)
}

// TestCmdTbl_NoActiveSource tests that a table without a handle is an error if
// there's no active source.
func TestCmdTbl_NoActiveSource(t *testing.T) {
	for _, args := range [][]string{
		{"copy", ".actor"},
		{"copy", ".actor", ".actor2"},
		{"truncate", ".actor"},
		{"drop", ".actor"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush()
			err := tr.Exec(append([]string{"tbl"}, args...)...)
			require.EqualError(t, err, "arg[0] {.actor} doesn't specify a handle and there's no active source")
			require.Empty(t, tr.Out.String())
		})
	}
}

// TestCmdTblTruncate_JSONMultipleSources tests that truncating tables in
// different sources outputs one array, with each table's own source handle. The
// sources are separate databases that have a table of the same name, but with
// different row counts, so that truncating via the wrong source is detected.
func TestCmdTblTruncate_JSONMultipleSources(t *testing.T) {
	th := testh.New(t)
	newSrc := func(handle, values string) *source.Source {
		loc := "sqlite3://" + filepath.ToSlash(filepath.Join(tu.TempDir(t), "test.db"))
		src := &source.Source{Handle: handle, Location: location.Parse(drivertype.SQLite, loc)}
		th.ExecSQL(src, "CREATE TABLE t (id INTEGER)")
		th.ExecSQL(src, "INSERT INTO t VALUES "+values)
		return src
	}
	src1, src2 := newSrc("@db1", "(1), (2)"), newSrc("@db2", "(1), (2), (3)")
	untouched := newSrc("@db3", "(1)")

	tr := testrun.New(th.Context, t, nil).Add(*untouched, *src1, *src2)
	err := tr.Exec("tbl", "truncate", "--json", "--compact", "@db2.t", "@db1.t")
	require.NoError(t, err)
	require.Equal(t, `[{"target":"@db2","table":"t","rows_affected":3},`+
		`{"target":"@db1","table":"t","rows_affected":2}]`+"\n", tr.Out.String())
	require.Equal(t, int64(0), th.RowCount(src1, "t"))
	require.Equal(t, int64(0), th.RowCount(src2, "t"))
	require.Equal(t, int64(1), th.RowCount(untouched, "t"))
}

// TestCmdTbl_ConfigFormat tests that the "format" config option selects JSON
// without the --json flag, and that --text overrides it.
func TestCmdTbl_ConfigFormat(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tbl := stringz.UniqTableName(sakila.TblActor)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	tr := testrun.New(th.Context, t, nil).Add(*src)
	require.NoError(t, tr.Exec("config", "set", "format", "json"))

	tr = testrun.New(th.Context, t, tr)
	require.NoError(t, tr.Exec("tbl", "copy", "--compact", "."+sakila.TblActor, "."+tbl))
	require.Equal(t, fmt.Sprintf(
		`{"target":%q,"from_table":%q,"to_table":%q,"data_copied":true,"rows_affected":%d}`+"\n",
		src.Handle, sakila.TblActor, tbl, sakila.TblActorCount,
	), tr.Out.String())

	tr = testrun.New(th.Context, t, tr)
	require.NoError(t, tr.Exec("tbl", "truncate", "--compact", "."+tbl))
	require.Equal(t, fmt.Sprintf(`[{"target":%q,"table":%q,"rows_affected":%d}]`+"\n",
		src.Handle, tbl, sakila.TblActorCount), tr.Out.String())

	tr = testrun.New(th.Context, t, tr)
	require.NoError(t, tr.Exec("tbl", "truncate", "--text", "."+tbl))
	require.Equal(t, fmt.Sprintf("Truncated 0 rows from %s.%s\n", src.Handle, tbl), tr.Out.String())
}
