package cli_test

import (
	"errors"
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
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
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
	t.Setenv("SQ_TEST_SL3_LOC", src.Location)

	tr := testrun.New(th.Context, t, nil)
	tr.Add(source.Source{
		Handle:   handle,
		Type:     drivertype.SQLite,
		Location: "${env:SQ_TEST_SL3_LOC}",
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
// name. See #2352.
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

			if handle != sakila.MS {
				return
			}

			// On SQL Server, a schema that doesn't exist is an error.
			override.Schema = "no_such_schema"
			require.Error(t, run(override, "tbl", "truncate", tblH))
			require.Error(t, run(override, "tbl", "drop", tblH))
			require.Error(t, run(override, "sql", "--src", handle, "--insert", tblH, "SELECT 9 AS id"))
			require.Equal(t, 3, count(inDefault))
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
