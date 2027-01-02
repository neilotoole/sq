package sqlite3_test

import (
	"context"
	"strings"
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
	require.Equal(t, new(int64(2)), plain.RowCount)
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
			require.Nil(t, got.RowCount, "row count is unknown")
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
	require.Equal(t, new(int64(2)), srcMeta.Table("plain").RowCount)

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
	require.Nil(t, view.RowCount)
	require.Contains(t, view.Error, "no such table: main.film")
	require.NotEmpty(t, view.ViewDefinition)

	fts := srcMeta.Table("post_fts")
	require.NotNil(t, fts)
	require.Equal(t, sqlz.TableTypeVirtual, fts.TableType)
	require.Nil(t, fts.RowCount)
	require.Contains(t, fts.Error, "no such table: main.post")

	// The readable tables are still listed and counted.
	require.Equal(t, new(int64(0)), srcMeta.Table("actor").RowCount)
	require.Equal(t, new(int64(2)), srcMeta.Table("plain").RowCount)
}

// TestMetadata_UncountableTables verifies that a virtual table or view that
// opens, but fails when its rows are read, is listed with its error, and
// doesn't fail the source or hide another table. It also verifies that
// inspecting such a table by name gives the same result.
// See: https://github.com/neilotoole/sq/issues/2482
func TestMetadata_UncountableTables(t *testing.T) {
	// The connection that creates a virtual table keeps it open, so damage the
	// tables with a separate helper.
	src := testh.UnreadableVTabSource(t, "@vtab")
	setup := testh.New(t)
	setup.Add(src)
	for _, stmt := range []string{
		`CREATE TABLE post (body TEXT)`,
		`CREATE VIRTUAL TABLE post_fts USING fts5(body, content='post')`,
		`CREATE VIRTUAL TABLE damaged_fts USING fts5(body)`,
		// This view is the first table that sq counts.
		`CREATE VIEW a_post AS SELECT body FROM post_fts`,
		`CREATE TABLE num (id INTEGER PRIMARY KEY, n INTEGER)`,
		`INSERT INTO num (n) VALUES (1), (-9223372036854775808)`,
		`CREATE VIEW num_abs AS SELECT abs(n) AS a FROM num ORDER BY id DESC`,
		`CREATE VIEW num_where AS SELECT id FROM num WHERE abs(n) > 0`,
		`CREATE TRIGGER num_where_ins INSTEAD OF INSERT ON num_where BEGIN SELECT 1; END`,
		`CREATE VIEW num_with AS WITH w AS (SELECT n, count(*) FROM num WHERE abs(n) > 0 GROUP BY n)
 SELECT w1.n FROM w AS w1 JOIN w AS w2 ON w1.n = w2.n`,
		`CREATE VIEW num_mismatch AS SELECT n FROM num LIMIT (SELECT n FROM num WHERE id = 99)`,
		`CREATE VIEW num_big AS SELECT zeroblob(3000000000) AS z WHERE length(zeroblob(3000000000)) > 0`,
		`CREATE VIRTUAL TABLE doc USING fts5(body)`,
		`INSERT INTO doc VALUES ('hello')`,
		// The table has no column 2.
		`CREATE VIEW num_range AS SELECT snippet(doc, 2, '', '', '', 8) AS s FROM doc WHERE doc MATCH 'hello'`,
		`CREATE TRIGGER num_trg AFTER INSERT ON num BEGIN SELECT 1; END`,
		`CREATE VIEW num_trg AS SELECT n FROM num WHERE abs(n) > 0`,
		`CREATE TABLE child (id INTEGER PRIMARY KEY, fts_id INTEGER REFERENCES damaged_fts(rowid))`,
		`DROP TABLE post`,
		`DROP TABLE damaged_fts_data`,
	} {
		setup.ExecSQL(src, stmt)
	}

	const overflow = "integer overflow"
	wantTbls := map[string]struct {
		err string
		// typed is true if SQLite knows the type of each column. If the rows
		// aren't counted, nothing then reads them, so the table has no error.
		typed bool
	}{
		"a_post":      {err: "no such table: main.post", typed: true},
		"post_fts":    {err: "no such table: main.post"},
		"damaged_fts": {err: `fts5: corruption found reading blob 10 from table "damaged_fts"`},
		"num_abs":     {err: overflow},
		"num_where":   {err: overflow, typed: true},
		// SQLite runs the WITH query even for LIMIT 0, because it's used twice.
		"num_with":     {err: overflow, typed: true},
		"num_mismatch": {err: "datatype mismatch", typed: true},
		"num_big":      {err: "string or blob too big"},
		"num_range":    {err: "column index out of range"},
		// Another table has a trigger of the same name.
		"num_trg": {err: overflow, typed: true},
	}

	testCases := []struct {
		name   string
		counts driver.RowCounts
	}{
		{"with_counts", driver.WithRowCounts},
		{"no_counts", driver.NoRowCounts},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			th.Add(src)
			grip := th.Open(src)

			srcMeta, err := grip.SourceMetadata(th.Context, false, tc.counts)
			require.NoError(t, err)
			require.IsIncreasing(t, srcMeta.TableNames())

			for tblName, want := range wantTbls {
				got := srcMeta.Table(tblName)
				require.NotNil(t, got, tblName)
				require.Nil(t, got.RowCount, tblName)

				if want.typed && tc.counts == driver.NoRowCounts {
					require.Empty(t, got.Error, tblName)
					require.Len(t, got.Columns, 1, tblName)
				} else {
					require.Equal(t, want.err, got.Error, tblName)
					require.Empty(t, got.Columns, tblName)
					require.Contains(t, got.Definition, "CREATE V", tblName) // VIEW or VIRTUAL TABLE.
				}
				if got.DBTableType == sqlz.TableTypeView {
					require.Equal(t, sqlz.TableTypeView, got.TableType, tblName)
					require.Contains(t, got.ViewDefinition, "CREATE VIEW", tblName)
				} else {
					require.Equal(t, sqlz.TableTypeVirtual, got.TableType, tblName)
				}

				for _, name := range []string{tblName, strings.ToUpper(tblName)} {
					tblMeta, err := grip.TableMetadata(th.Context, name, tc.counts)
					require.NoError(t, err, name)
					require.Equal(t, got, tblMeta, name)
				}
			}

			damaged := srcMeta.Table("damaged_fts")
			require.NotNil(t, damaged.FK)
			require.Len(t, damaged.FK.Incoming, 1)
			require.Equal(t, "child", damaged.FK.Incoming[0].Table)

			view := srcMeta.Table("num_where")
			require.Equal(t, sqlz.TableTypeView, view.TableType)
			require.Contains(t, view.ViewDefinition, "CREATE VIEW num_where")
			require.Len(t, view.Triggers, 1)
			require.Equal(t, "num_where_ins", view.Triggers[0].Name)

			// The tables counted after a failure have their own counts.
			for tblName, want := range map[string]int64{"child": 0, "num": 2, "plain": 2} {
				require.Empty(t, srcMeta.Table(tblName).Error)
				if tc.counts == driver.NoRowCounts {
					require.Nil(t, srcMeta.Table(tblName).RowCount, tblName)
					continue
				}
				require.Equal(t, new(want), srcMeta.Table(tblName).RowCount, tblName)
			}
		})
	}
}

// TestMetadata_UnreadableView_Triggers verifies that the triggers of a view
// that can't be opened are listed.
func TestMetadata_UnreadableView_Triggers(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
	th.ExecSQL(src, `CREATE TABLE film (id INTEGER PRIMARY KEY)`)
	th.ExecSQL(src, `CREATE VIEW film_ids AS SELECT id FROM film`)
	th.ExecSQL(src, `CREATE TRIGGER film_ids_ins INSTEAD OF INSERT ON film_ids BEGIN SELECT 1; END`)
	th.ExecSQL(src, `DROP TABLE film`)

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	view := srcMeta.Table("film_ids")
	require.NotNil(t, view)
	require.NotEmpty(t, view.Error)
	require.Len(t, view.Triggers, 1)
	require.Equal(t, "film_ids_ins", view.Triggers[0].Name)

	tblMeta, err := th.TableMetadata(src, "film_ids")
	require.NoError(t, err)
	require.Equal(t, view, tblMeta)
}

// TestMetadata_UnreadableView_ErrorNamesView verifies that a view that exists is
// listed even if SQLite's error says that there's no such table as that view, or
// as another view that exists.
func TestMetadata_UnreadableView_ErrorNamesView(t *testing.T) {
	testCases := []struct {
		name  string
		stmts []string
		// want has the error of each view.
		want map[string]string
	}{
		{
			name:  "itself",
			stmts: []string{`CREATE VIEW broken AS SELECT broken.* FROM plain`},
			want:  map[string]string{"broken": "no such table: broken"},
		},
		{
			// To read the columns of inner_vw, SQLite opens outer_vw, whose error
			// names inner_vw.
			name: "each_other",
			stmts: []string{
				`CREATE VIEW inner_vw AS SELECT name FROM pragma_table_info('outer_vw')`,
				`CREATE VIEW outer_vw AS SELECT inner_vw.* FROM plain`,
			},
			want: map[string]string{
				"inner_vw": "no such table: inner_vw",
				"outer_vw": "no such table: inner_vw",
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
			for _, stmt := range tc.stmts {
				th.ExecSQL(src, stmt)
			}

			srcMeta, err := th.SourceMetadata(src)
			require.NoError(t, err)
			require.Equal(t, new(int64(2)), srcMeta.Table("plain").RowCount)
			for viewName, wantErr := range tc.want {
				view := srcMeta.Table(viewName)
				require.NotNil(t, view, viewName)
				require.Equal(t, wantErr, view.Error, viewName)

				tblMeta, err := th.TableMetadata(src, viewName)
				require.NoError(t, err, viewName)
				require.Equal(t, view, tblMeta, viewName)
			}
		})
	}
}

// TestMetadata_ReadableView_Relations verifies that a foreign key that
// references a view or virtual table in a different case is linked to it, that a
// view that has the same name as a trigger is described as a view, and that
// inspecting an unreadable view by name gives the same foreign keys.
func TestMetadata_ReadableView_Relations(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
	for _, stmt := range []string{
		`CREATE VIEW vw AS SELECT id FROM plain`,
		`CREATE VIEW broken AS SELECT id FROM plain`,
		`CREATE VIRTUAL TABLE fts USING fts5(body)`,
		`CREATE TRIGGER vw AFTER INSERT ON plain BEGIN SELECT 1; END`,
		`CREATE TABLE child (
  a INTEGER REFERENCES VW(id),
  b INTEGER REFERENCES FTS(rowid),
  c INTEGER REFERENCES BROKEN(id))`,
		`DROP VIEW broken`,
		`CREATE TABLE gone (id INTEGER)`,
		`CREATE VIEW broken AS SELECT id FROM gone`,
		`DROP TABLE gone`,
	} {
		th.ExecSQL(src, stmt)
	}

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	for tblName, wantType := range map[string]string{
		"vw": sqlz.TableTypeView, "broken": sqlz.TableTypeView, "fts": sqlz.TableTypeVirtual,
	} {
		want := srcMeta.Table(tblName)
		require.Equal(t, wantType, want.TableType)
		require.NotNil(t, want.FK, tblName)
		require.Len(t, want.FK.Incoming, 1, tblName)
		require.Equal(t, tblName, want.FK.Incoming[0].RefTable)

		got, err := th.TableMetadata(src, tblName)
		require.NoError(t, err)
		if want.Error == "" {
			// Finding the foreign keys means searching every table. That's not done
			// for a readable view or virtual table by itself, because "sq diff"
			// inspects each one in turn.
			require.Nil(t, got.FK)
			got.FK = want.FK
		}
		require.Equal(t, want, got)
	}
	require.Len(t, srcMeta.Table("vw").Columns, 1)

	child, err := th.TableMetadata(src, "child")
	require.NoError(t, err)
	require.Equal(t, srcMeta.Table("child"), child)
}
