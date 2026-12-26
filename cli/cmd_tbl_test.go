package cli_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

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
		t.Cleanup(func() { th.DropTable(src, tablefq.From(destTbl)) })

		tr := testrun.New(th.Context, t, nil).Add(*src)
		err := tr.Exec("tbl", "copy", "--json", srcTblHandle, src.Handle+"."+destTbl)
		require.NoError(t, err)

		var got struct {
			From       string `json:"from"`
			To         string `json:"to"`
			Data       bool   `json:"data"`
			RowsCopied *int64 `json:"rows_copied"`
		}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
		require.Equal(t, srcTblHandle, got.From)
		require.Equal(t, src.Handle+"."+destTbl, got.To)
		require.True(t, got.Data)
		require.NotNil(t, got.RowsCopied)
		require.Equal(t, int64(sakila.TblActorCount), *got.RowsCopied)
		require.NotContains(t, tr.Out.String(), "Copied table:")
	})

	t.Run("without data", func(t *testing.T) {
		destTbl := stringz.UniqTableName(sakila.TblActor)
		t.Cleanup(func() { th.DropTable(src, tablefq.From(destTbl)) })

		tr := testrun.New(th.Context, t, nil).Add(*src)
		err := tr.Exec("tbl", "copy", "-j", "--data=false", srcTblHandle, src.Handle+"."+destTbl)
		require.NoError(t, err)

		var got struct {
			From       string `json:"from"`
			To         string `json:"to"`
			Data       bool   `json:"data"`
			RowsCopied *int64 `json:"rows_copied"`
		}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
		require.Equal(t, srcTblHandle, got.From)
		require.Equal(t, src.Handle+"."+destTbl, got.To)
		require.False(t, got.Data)
		require.Nil(t, got.RowsCopied)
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
		th.DropTable(src, tablefq.From(dest1))
		th.DropTable(src, tablefq.From(dest2))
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
