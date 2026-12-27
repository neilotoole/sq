package cli_test

import (
	"errors"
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
			t.Cleanup(func() { th.DropTable(src, tablefq.From(destTbl1)) })
			tr1 := testrun.New(th.Context, t, nil).Add(*src)
			err := tr1.Exec("tbl", "copy", "--data=false", srcTblHandle, src.Handle+"."+destTbl1)
			require.NoError(t, err)
			require.Equal(t, int64(0), th.RowCount(src, destTbl1),
				"should not have copied any rows because --data=false")

			// --data=true
			destTbl2 := stringz.UniqTableName(sakila.TblActor)
			t.Cleanup(func() { th.DropTable(src, tablefq.From(destTbl2)) })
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
			destTblName := th.CopyTable(true, src, tablefq.From(sakila.TblActor), tablefq.T{}, true)

			tblMeta, err := th.Open(src).TableMetadata(th.Context, destTblName)
			require.NoError(t, err) // verify that the table exists
			// Oracle returns identifiers in their stored case (upper for
			// unquoted), so compare table names case-insensitively.
			if src.Type == drivertype.Oracle {
				require.True(t, strings.EqualFold(destTblName, tblMeta.Name),
					"table name got %q want ~%q", tblMeta.Name, destTblName)
			} else {
				require.Equal(t, destTblName, tblMeta.Name)
			}
			require.Equal(t, int64(sakila.TblActorCount), tblMeta.RowCount)

			err = testrun.New(th.Context, t, nil).Add(*src).Exec("tbl", "drop", src.Handle+"."+destTblName)
			require.NoError(t, err)

			tblMeta, err = th.Open(src).TableMetadata(th.Context, destTblName)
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
	destTblName := th.CopyTable(true, src, tablefq.From(sakila.TblActor), tablefq.T{}, true)
	t.Setenv("SQ_TEST_SL3_LOC", src.Location.Reveal())

	tr := testrun.New(th.Context, t, nil)
	tr.Add(source.Source{
		Handle:   handle,
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "${env:SQ_TEST_SL3_LOC}"),
	})

	err := tr.Exec("tbl", "truncate", handle+"."+destTblName)
	require.NoError(t, err)

	tblMeta, err := th.Open(src).TableMetadata(th.Context, destTblName)
	require.NoError(t, err)
	require.Equal(t, int64(0), tblMeta.RowCount)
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

			destTblName := th.CopyTable(true, src, tablefq.From(sakila.TblActor), tablefq.T{}, true)

			tblMeta, err := th.Open(src).TableMetadata(th.Context, destTblName)
			require.NoError(t, err) // verify that the table exists
			require.Equal(t, destTblName, tblMeta.Name)
			require.Equal(t, int64(sakila.TblActorCount), tblMeta.RowCount)

			err = testrun.New(th.Context, t, nil).Add(*src).Exec("tbl", "truncate", src.Handle+"."+destTblName)
			require.NoError(t, err)
			tblMeta, err = th.Open(src).TableMetadata(th.Context, destTblName)
			require.NoError(t, err)
			require.Equal(t, int64(0), tblMeta.RowCount)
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
	th := testh.New(t)
	src := source.Source{
		Handle:   "@duck",
		Type:     drivertype.DuckDB,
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
