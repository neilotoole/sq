package driver_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestGrip_SkipRowCounts verifies that on every driver, metadata that's read with
// SkipRowCounts has a row count of -1, and is otherwise the same as without
// it.
func TestGrip_SkipRowCounts(t *testing.T) {
	t.Parallel()

	handles := append(sakila.SQLAll(), sakila.XLSX, sakila.CSVActor)
	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			grip := th.Open(th.Source(handle))

			tbls := []string{sakila.TblActor, sakila.ViewFilmList}
			switch handle {
			case sakila.CSVActor:
				tbls = []string{source.MonotableName}
			case sakila.XLSX, sakila.Cass:
				// These have no views.
				tbls = tbls[:1]
			}

			var names []string // As the database spells them.
			for _, tbl := range tbls {
				want, err := grip.TableMetadata(th.Context, tbl, driver.MetadataOpts{})
				require.NoError(t, err)
				got, err := grip.TableMetadata(th.Context, tbl, driver.MetadataOpts{SkipRowCounts: true})
				require.NoError(t, err)
				require.NotEmpty(t, got.Columns)
				requireSameExceptRowCount(t, want, got)
				names = append(names, got.Name)
			}

			want, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{})
			require.NoError(t, err)
			got, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{SkipRowCounts: true})
			require.NoError(t, err)
			for _, tbl := range got.Tables {
				require.Equal(t, int64(-1), tbl.RowCount, tbl.Name)
			}

			// Other tests can create tables in the database at the same time, so
			// compare only the tables that they don't change.
			for _, name := range names {
				require.NotNil(t, got.Table(name), name)
				requireSameExceptRowCount(t, want.Table(name), got.Table(name))
			}

			want, got = want.Clone(), got.Clone()
			for _, md := range []*metadata.Source{want, got} {
				md.Tables, md.TableCount, md.ViewCount, md.Size = nil, 0, 0, nil
			}
			require.Equal(t, want, got)
		})
	}
}

// requireSameExceptRowCount requires that got's row count is unknown, and that
// got is otherwise the same as want.
func requireSameExceptRowCount(t *testing.T, want, got *metadata.Table) {
	t.Helper()
	require.Equal(t, int64(-1), got.RowCount, got.Name)
	want = want.Clone()
	want.RowCount = -1
	require.Equal(t, want, got.Clone())
}

// TestGrip_SkipRowCounts_ViewNotRun verifies that reading metadata with
// SkipRowCounts doesn't run the query of a view, by means of views whose
// query always fails when it's run. Counting their rows would fail too.
func TestGrip_SkipRowCounts_ViewNotRun(t *testing.T) {
	t.Parallel()

	// The subquery returns two rows, where only one is allowed. While MySQL and
	// MariaDB plan a query, before they run it, they can run such a subquery if
	// it's compared with an indexed column, or if the view reads no table.
	const (
		subqueryFails = "SELECT v FROM tbl WHERE v = (SELECT v FROM tbl)"
		noTableFails  = "SELECT (SELECT v FROM tbl) AS v"
	)

	testCases := []struct {
		handle string
		views  []string
	}{
		// SQLite uses the first row of the subquery instead of failing, so its view
		// has an overflow. That can't be in the view's column: to find the kind of a
		// column without a declared type, the driver has to run the query.
		{handle: sakila.SL3, views: []string{"SELECT v FROM tbl WHERE v = abs(-9223372036854775807 - 1)"}},
		{handle: sakila.Duck, views: []string{subqueryFails}},
		{handle: sakila.Pg, views: []string{subqueryFails}},
		{handle: sakila.My, views: []string{subqueryFails, noTableFails}},
		{handle: sakila.Maria, views: []string{subqueryFails, noTableFails}},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := newScratchSource(t, th, tc.handle)

			th.ExecSQL(src, "CREATE TABLE tbl (v INTEGER)")
			th.ExecSQL(src, "CREATE INDEX tbl_v ON tbl (v)")
			th.ExecSQL(src, "INSERT INTO tbl VALUES (1), (2)")
			wantNames := []string{"tbl"}
			for i, query := range tc.views {
				name := fmt.Sprintf("vw%d", i)
				th.ExecSQL(src, "CREATE VIEW "+name+" AS "+query)
				wantNames = append(wantNames, name)
			}
			grip := th.Open(src)

			for _, name := range wantNames[1:] {
				require.Error(t, readTableErr(th, grip, name, driver.MetadataOpts{}), "the query of %s should fail", name)

				tblMD, err := grip.TableMetadata(th.Context, name, driver.MetadataOpts{SkipRowCounts: true})
				require.NoError(t, err, name)
				require.Equal(t, int64(-1), tblMD.RowCount)
				require.Empty(t, tblMD.Error)
				require.Len(t, tblMD.Columns, 1)
			}

			srcMD, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{SkipRowCounts: true})
			require.NoError(t, err)
			require.Equal(t, wantNames, srcMD.TableNames())
		})
	}
}

// TestGrip_SkipRowCounts_BrokenView verifies that a view whose table was dropped
// fails in the same way whether or not its rows are counted: a query of the
// view would fail too, and its columns can't be trusted.
func TestGrip_SkipRowCounts_BrokenView(t *testing.T) {
	t.Parallel()

	for _, handle := range []string{sakila.SL3, sakila.Duck, sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := newScratchSource(t, th, handle)

			th.ExecSQL(src, "CREATE TABLE tbl (v INTEGER)")
			th.ExecSQL(src, "CREATE VIEW vw AS SELECT v FROM tbl")
			th.ExecSQL(src, "DROP TABLE tbl")
			grip := th.Open(src)

			wantErr := readTableErr(th, grip, "vw", driver.MetadataOpts{})
			require.Error(t, wantErr)
			gotErr := readTableErr(th, grip, "vw", driver.MetadataOpts{SkipRowCounts: true})
			require.EqualError(t, gotErr, wantErr.Error())
			require.Equal(t, errz.Has[*driver.NotExistError](wantErr), errz.Has[*driver.NotExistError](gotErr))
		})
	}
}

// readTableErr returns the reason that tblName's metadata can't be read, or nil.
// SQLite reports it in the metadata of the table, and the other drivers return it
// as an error.
func readTableErr(th *testh.Helper, grip driver.Grip, tblName string, opts driver.MetadataOpts) error {
	tblMD, err := grip.TableMetadata(th.Context, tblName, opts)
	if err == nil && tblMD.Error != "" {
		return errz.New(tblMD.Error)
	}
	return err
}

// newScratchSource returns a source for an empty database of its own, of the
// same type as handle's, or for an empty schema of its own in handle's
// database. A view that can't be counted would fail other tests that read the
// metadata of a source that they share.
func newScratchSource(t *testing.T, th *testh.Helper, handle string) *source.Source {
	t.Helper()
	base := th.Source(handle)
	src := base.Clone()
	src.Handle = "@" + stringz.UniqTableName("scratch")

	switch src.Type() { //nolint:exhaustive
	case drivertype.SQLite:
		src.Location = location.Parse(src.Type(), "sqlite3://"+filepath.Join(tu.TempDir(t), "scratch.db"))
	case drivertype.DuckDB:
		src.Location = location.Parse(src.Type(), "duckdb://"+filepath.Join(tu.TempDir(t), "scratch.duckdb"))
	default:
		grip := th.Open(base)
		db, err := grip.DB(th.Context)
		require.NoError(t, err)
		src.Schema = stringz.UniqTableName("scratch")
		require.NoError(t, grip.SQLDriver().CreateSchema(th.Context, db, src.Schema))
		t.Cleanup(func() { require.NoError(t, grip.SQLDriver().DropSchema(th.Context, db, src.Schema)) })
	}
	return th.Add(src)
}
