package sqlite3_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
)

// TestMetadata_UnreadableVTab verifies that a virtual table that can't be
// opened is reported with an error, and doesn't prevent sq from reading the
// metadata of the other tables.
// See: https://github.com/neilotoole/sq/issues/1693
func TestMetadata_UnreadableVTab(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, []string{"no_module", "no_tokenizer", "plain"}, srcMeta.TableNames())
	require.Equal(t, int64(3), srcMeta.TableCount)

	plain := srcMeta.Table("plain")
	require.Equal(t, int64(2), plain.RowCount)
	require.Len(t, plain.Columns, 1)
	require.Empty(t, plain.Error)
	require.Empty(t, plain.Definition)

	testCases := []struct {
		tbl, wantErr, wantDDL string
		otherCase             string
	}{
		{"no_module", testh.VTabNoModuleErr, testh.VTabNoModuleDDL, "NO_Module"},
		{"no_tokenizer", testh.VTabNoTokenizerErr, testh.VTabNoTokenizerDDL, "NO_Tokenizer"},
	}
	for _, tc := range testCases {
		t.Run(tc.tbl, func(t *testing.T) {
			got := srcMeta.Table(tc.tbl)
			require.Equal(t, tc.wantErr, got.Error)
			require.Equal(t, tc.wantDDL, got.Definition)
			require.Equal(t, "main."+tc.tbl, got.FQName)
			require.Equal(t, sqlz.TableTypeVirtual, got.TableType)
			require.Equal(t, sqlz.TableTypeTable, got.DBTableType)
			require.Equal(t, int64(-1), got.RowCount, "row count is unknown")
			require.Empty(t, got.Columns)

			// Inspecting the table by name gives the same result, in any case.
			for _, name := range []string{tc.tbl, tc.otherCase} {
				tblMeta, err := th.TableMetadata(src, name)
				require.NoError(t, err)
				require.Equal(t, got, tblMeta)
			}
		})
	}
}

// TestMetadata_UnreadableVTab_Only tests a source that has no readable tables.
func TestMetadata_UnreadableVTab_Only(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
	th.ExecSQL(src, "DROP TABLE plain")

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, []string{"no_module", "no_tokenizer"}, srcMeta.TableNames())
}

// TestMetadata_UnreadableVTab_ForeignKey verifies that a table can be read if
// its foreign key references a virtual table that can't be opened, without
// naming the target column. SQLite can't be asked for that table's primary
// key, so the target column is reported as empty.
func TestMetadata_UnreadableVTab_ForeignKey(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
	th.ExecSQL(src, `CREATE TABLE child (
  id INTEGER PRIMARY KEY,
  bad_id INTEGER REFERENCES NO_Module,
  plain_id INTEGER REFERENCES plain
)`)

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, []string{"child", "no_module", "no_tokenizer", "plain"}, srcMeta.TableNames())
	tblMeta, err := th.TableMetadata(src, "child")
	require.NoError(t, err)

	for _, child := range []*metadata.Table{srcMeta.Table("child"), tblMeta} {
		require.Empty(t, child.Error)
		require.NotNil(t, child.FK)
		got := map[string][]string{}
		for _, fk := range child.FK.Outgoing {
			got[fk.RefTable] = fk.RefColumns
		}
		require.Equal(t, map[string][]string{"no_module": {""}, "plain": {"id"}}, got)
	}

	// Inspecting the readable parent sweeps the foreign keys of all tables.
	plain, err := th.TableMetadata(src, "plain")
	require.NoError(t, err)
	require.NotNil(t, plain.FK)
	require.Len(t, plain.FK.Incoming, 1)
	require.Equal(t, []string{"id"}, plain.FK.Incoming[0].RefColumns)
}

// TestMetadata_UnreadableVTab_Corrupt tests a virtual table that can't be opened
// because its own data is damaged, for which SQLite returns
// SQLITE_CORRUPT_VTAB rather than SQLITE_ERROR.
func TestMetadata_UnreadableVTab_Corrupt(t *testing.T) {
	const wantErr = `undersize RTree blobs in "damaged_node"`

	// Damage the table with a separate helper. The connection that creates the
	// table keeps it open, so only a new connection fails to open it.
	src := testh.UnreadableVTabSource(t, "@vtab")
	setup := testh.New(t)
	setup.Add(src)
	setup.ExecSQL(src, "CREATE VIRTUAL TABLE damaged USING rtree(id, x0, x1)")
	setup.ExecSQL(src, "DELETE FROM damaged_node")

	th := testh.New(t)
	th.Add(src)
	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, wantErr, srcMeta.Table("damaged").Error)
	require.Equal(t, int64(2), srcMeta.Table("plain").RowCount)

	tblMeta, err := th.TableMetadata(src, "damaged")
	require.NoError(t, err)
	require.Equal(t, srcMeta.Table("damaged"), tblMeta)
}

// TestMetadata_UnreadableVTab_Canceled verifies that a canceled context is
// returned as an error, and isn't reported as an unreadable table.
func TestMetadata_UnreadableVTab_Canceled(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
	grip := th.Open(src)

	ctx, cancel := context.WithCancel(th.Context)
	cancel()

	_, err := grip.SourceMetadata(ctx, false, driver.WithRowCounts)
	require.ErrorIs(t, err, context.Canceled)
	_, err = grip.TableMetadata(ctx, "no_module", driver.WithRowCounts)
	require.ErrorIs(t, err, context.Canceled)
}

// TestMetadata_UnreadableViewAndDamagedFTS verifies that a view reading a
// missing table, and an FTS5 table whose content table is missing, are listed
// with their error rather than failing inspection or being left out.
// See: https://github.com/neilotoole/sq/issues/2482
func TestMetadata_UnreadableViewAndDamagedFTS(t *testing.T) {
	src := testh.UnreadableVTabSource(t, "@vtab")
	setup := testh.New(t)
	setup.Add(src)
	setup.ExecSQL(src, `CREATE TABLE film (id INTEGER PRIMARY KEY)`)
	setup.ExecSQL(src, `CREATE VIEW film_ids AS SELECT id FROM film`)
	setup.ExecSQL(src, `DROP TABLE film`)
	setup.ExecSQL(src, `CREATE TABLE post (body TEXT)`)
	setup.ExecSQL(src, `CREATE VIRTUAL TABLE post_fts USING fts5(body, content='post')`)
	setup.ExecSQL(src, `DROP TABLE post`)
	setup.ExecSQL(src, `CREATE TABLE actor (id INTEGER PRIMARY KEY)`)

	th := testh.New(t)
	th.Add(src)
	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)

	view := srcMeta.Table("film_ids")
	require.NotNil(t, view)
	require.Equal(t, sqlz.TableTypeView, view.TableType)
	require.Equal(t, int64(-1), view.RowCount)
	require.Contains(t, view.Error, "no such table: main.film")
	require.NotEmpty(t, view.ViewDefinition)

	fts := srcMeta.Table("post_fts")
	require.NotNil(t, fts)
	require.Equal(t, sqlz.TableTypeVirtual, fts.TableType)
	require.Equal(t, int64(-1), fts.RowCount)
	require.Contains(t, fts.Error, "no such table: main.post")

	// The readable tables are still listed and counted.
	require.Equal(t, int64(0), srcMeta.Table("actor").RowCount)
	require.Equal(t, int64(2), srcMeta.Table("plain").RowCount)
}
