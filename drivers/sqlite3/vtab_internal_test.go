package sqlite3

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/tu"
)

// TestProbeTable_ErrorNotAboutTable verifies that an error that says nothing
// about whether the table can be opened is returned, rather than reported as
// the table being unreadable.
func TestProbeTable_ErrorNotAboutTable(t *testing.T) {
	const ddl = `CREATE VIRTUAL TABLE vt USING fts4(body)`
	ctx := context.Background()
	fp := tu.TempFile(t, "vtab.db")

	setup, err := sql.Open(dbDrvr, fp)
	require.NoError(t, err)
	t.Cleanup(func() { _ = setup.Close() })
	_, err = setup.ExecContext(ctx, ddl)
	require.NoError(t, err)

	db, err := sql.Open(dbDrvr, fp+"?_busy_timeout=0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	tblMeta, err := probeTable(ctx, db, "main", "vt", ddl, sqlz.TableTypeTable)
	require.NoError(t, err)
	require.Nil(t, tblMeta, "the table can be opened")

	// Another connection has locked the database. Discard db's idle
	// connection, so that the probe must read the schema under the lock.
	db.SetMaxIdleConns(-1)
	lock, err := setup.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	_, err = lock.ExecContext(ctx, `BEGIN EXCLUSIVE`)
	require.NoError(t, err)

	tblMeta, err = probeTable(ctx, db, "main", "vt", ddl, sqlz.TableTypeTable)
	var sqliteErr sqlite3.Error
	require.ErrorAs(t, err, &sqliteErr)
	require.Equal(t, sqlite3.ErrBusy, sqliteErr.Code)
	require.Nil(t, tblMeta)
}

// ddlBeforeQueryDB is a sqlz.DB that runs stmt just before the first query that
// contains match, as another connection to the database could.
type ddlBeforeQueryDB struct {
	sqlz.DB
	err         error
	match, stmt string
	done        bool
}

func (d *ddlBeforeQueryDB) before(ctx context.Context, query string) {
	if !d.done && strings.Contains(query, d.match) {
		d.done = true
		_, d.err = d.ExecContext(ctx, d.stmt)
	}
}

func (d *ddlBeforeQueryDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	d.before(ctx, query)
	return d.DB.QueryContext(ctx, query, args...)
}

func (d *ddlBeforeQueryDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	d.before(ctx, query)
	return d.DB.QueryRowContext(ctx, query, args...)
}

// openTestDB returns a new database for which each of stmts has been run. It
// has one connection, so a query run while another's rows are open would block.
func openTestDB(t *testing.T, stmts ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open(dbDrvr, tu.TempFile(t, "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)
	for _, stmt := range stmts {
		_, err = db.ExecContext(t.Context(), stmt)
		require.NoError(t, err)
	}
	return db
}

// TestGetAllTableMetadata_ConcurrentDrop verifies that a table or view that's
// dropped during the scan is left out, whatever its name, and that a view whose
// table is dropped is listed with its error.
func TestGetAllTableMetadata_ConcurrentDrop(t *testing.T) {
	const (
		probe   = "EXPLAIN SELECT 1 FROM"
		columns = "pragma_table_xinfo(m.name)"
		count   = "SELECT COUNT(*) FROM"
		typeOf  = "SELECT typeof("
	)
	const viewErr = "no such table: main.gone"

	testCases := []struct {
		name  string
		setup []string
		// drop is run before the first query that contains before.
		before, drop string
		// want has the error of each table that should be listed in addition to
		// "keep".
		want map[string]string
	}{
		{
			name:   "dotted_table_before_count",
			setup:  []string{`CREATE TABLE "a.b" (x INTEGER)`},
			before: count, drop: `DROP TABLE "a.b"`,
		},
		{
			name:   "dotted_table_before_typeof",
			setup:  []string{`CREATE TABLE "a.b" (x)`},
			before: typeOf, drop: `DROP TABLE "a.b"`,
		},
		{
			name:   "view_before_probe",
			setup:  []string{`CREATE VIEW vw AS SELECT x FROM keep`},
			before: probe, drop: `DROP VIEW vw`,
		},
		{
			name:   "view_before_count",
			setup:  []string{`CREATE VIEW vw AS SELECT x FROM keep`},
			before: count, drop: `DROP VIEW vw`,
		},
		{
			name:   "view_before_typeof",
			setup:  []string{`CREATE VIEW vw AS SELECT x + 0 AS y FROM keep`},
			before: typeOf, drop: `DROP VIEW vw`,
		},
		{
			name:   "dotted_view_before_probe",
			setup:  []string{`CREATE VIEW "v.w" AS SELECT x FROM keep`},
			before: probe, drop: `DROP VIEW "v.w"`,
		},
		{
			name:   "dotted_view_before_count",
			setup:  []string{`CREATE VIEW "v.w" AS SELECT x FROM keep`},
			before: count, drop: `DROP VIEW "v.w"`,
		},
		{
			name:   "empty_name_before_count",
			setup:  []string{`CREATE VIEW "" AS SELECT x FROM keep`},
			before: count, drop: `DROP VIEW ""`,
		},
		{
			name:   "padded_name_before_count",
			setup:  []string{`CREATE VIEW " vw " AS SELECT x FROM keep`},
			before: count, drop: `DROP VIEW " vw "`,
		},
		{
			name: "broken_view_after_probe",
			setup: []string{
				`CREATE TABLE gone (x INTEGER)`, `CREATE VIEW vw AS SELECT x FROM gone`, `DROP TABLE gone`,
			},
			before: columns, drop: `DROP VIEW vw`,
		},
		{
			name:   "table_of_view_before_columns",
			setup:  []string{`CREATE TABLE gone (x INTEGER)`, `CREATE VIEW vw AS SELECT x FROM gone`},
			before: columns, drop: `DROP TABLE gone`,
			want: map[string]string{"vw": viewErr},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setup := append([]string{`CREATE TABLE keep (x INTEGER)`}, tc.setup...)
			db := &ddlBeforeQueryDB{DB: openTestDB(t, setup...), match: tc.before, stmt: tc.drop}

			tbls, err := getAllTableMetadata(t.Context(), db, "main", driver.WithRowCounts)
			require.True(t, db.done)
			require.NoError(t, db.err)
			require.NoError(t, err)

			got := map[string]string{}
			for _, tbl := range tbls {
				got[tbl.Name] = tbl.Error
			}
			want := map[string]string{"keep": ""}
			maps.Copy(want, tc.want)
			require.Equal(t, want, got)
		})
	}
}

// TestGetTableMetadata_ConcurrentDrop verifies that a view whose table is
// dropped after its rows were counted is reported with its error.
func TestGetTableMetadata_ConcurrentDrop(t *testing.T) {
	db := &ddlBeforeQueryDB{
		DB: openTestDB(t, `CREATE TABLE gone (x INTEGER)`, `CREATE VIEW vw AS SELECT x FROM gone`),
		// This isn't the query that counts the rows.
		match: "pragma_table_xinfo(?)", stmt: `DROP TABLE gone`,
	}
	tblMeta, err := getTableMetadata(t.Context(), db, "vw", driver.WithRowCounts)
	require.True(t, db.done)
	require.NoError(t, db.err)
	require.NoError(t, err)
	require.Equal(t, "no such table: main.gone", tblMeta.Error)
	require.Equal(t, int64(-1), tblMeta.RowCount)
}

// TestGetTableMetadata_Dropped verifies that a view that's dropped while it's
// inspected is an error, and isn't reported as an unreadable view.
func TestGetTableMetadata_Dropped(t *testing.T) {
	for _, viewName := range []string{"vw", "v.w"} {
		t.Run(viewName, func(t *testing.T) {
			db := &ddlBeforeQueryDB{
				DB:    openTestDB(t, `CREATE TABLE keep (x INTEGER)`, `CREATE VIEW "`+viewName+`" AS SELECT x + 0 AS y FROM keep`),
				match: "SELECT typeof(", stmt: `DROP VIEW "` + viewName + `"`,
			}
			tblMeta, err := getTableMetadata(t.Context(), db, viewName, driver.WithRowCounts)
			require.True(t, db.done)
			require.NoError(t, db.err)
			require.True(t, errz.Has[*driver.NotExistError](err))
			require.Nil(t, tblMeta)
		})
	}
}

// TestGetAllTableMetadata_Batches verifies that if views in different batches
// can't be counted, each has its own error, and every other table has its own
// count.
func TestGetAllTableMetadata_Batches(t *testing.T) {
	const numTables = 1100 // Three batches.
	badViews := []int{0, 498, 499, 750, 999, 1099}

	db := openTestDB(t, `CREATE TABLE "a_num" (n INTEGER)`, `INSERT INTO a_num VALUES (-9223372036854775808)`)
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	// The table a_num sorts first, so tbl_0498 ends the first batch.
	for i := range numTables {
		stmt := fmt.Sprintf("CREATE TABLE tbl_%04d (n INTEGER)", i) +
			strings.Repeat(fmt.Sprintf("; INSERT INTO tbl_%04d VALUES (1)", i), i%3)
		if slices.Contains(badViews, i) {
			stmt = fmt.Sprintf("CREATE VIEW tbl_%04d AS SELECT n FROM a_num WHERE abs(n) > 0", i)
		}
		_, err = tx.ExecContext(t.Context(), stmt)
		require.NoError(t, err)
	}
	require.NoError(t, tx.Commit())

	tbls, err := getAllTableMetadata(t.Context(), db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, tbls, numTables+1)
	for i, tbl := range tbls[1:] {
		require.Equal(t, fmt.Sprintf("tbl_%04d", i), tbl.Name)
		if slices.Contains(badViews, i) {
			require.Equal(t, "integer overflow", tbl.Error, tbl.Name)
			require.Equal(t, int64(-1), tbl.RowCount, tbl.Name)
			continue
		}
		require.Empty(t, tbl.Error, tbl.Name)
		require.Equal(t, int64(i%3), tbl.RowCount, tbl.Name)
	}
}

// TestGetAllTableMetadata_CorruptDatabase verifies that a damaged database page
// is an error, even if it's a view that reads the page.
func TestGetAllTableMetadata_CorruptDatabase(t *testing.T) {
	fp := tu.TempFile(t, "corrupt.db")
	db, err := sql.Open(dbDrvr, fp)
	require.NoError(t, err)
	var rootPage, pageSize int64
	_, err = db.ExecContext(t.Context(), `CREATE TABLE tbl (n INTEGER);
INSERT INTO tbl VALUES (1);
CREATE VIEW a_view AS SELECT n FROM tbl`)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT rootpage, (SELECT page_size FROM pragma_page_size) FROM sqlite_master WHERE name = 'tbl'`,
	).Scan(&rootPage, &pageSize))
	require.NoError(t, db.Close())

	f, err := os.OpenFile(fp, os.O_RDWR, 0)
	require.NoError(t, err)
	_, err = f.WriteAt(bytes.Repeat([]byte{0xFF}, int(pageSize)), (rootPage-1)*pageSize)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	db, err = sql.Open(dbDrvr, fp)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	requireCorrupt := func(err error) {
		t.Helper()
		var sqliteErr sqlite3.Error
		require.ErrorAs(t, err, &sqliteErr)
		require.Equal(t, sqlite3.ErrCorrupt, sqliteErr.Code)
	}
	_, err = getAllTableMetadata(t.Context(), db, "main", driver.WithRowCounts)
	requireCorrupt(err)
	_, err = getTableMetadata(t.Context(), db, "a_view", driver.WithRowCounts)
	requireCorrupt(err)
}

// TestTableMetadata_ViewForeignKeys verifies that the metadata of a view or virtual
// table has the foreign keys that reference it, and that they're the same whether
// it's read by name or with the whole source.
func TestTableMetadata_ViewForeignKeys(t *testing.T) {
	db := openTestDB(t,
		`CREATE TABLE actor (id INTEGER PRIMARY KEY)`,
		`CREATE VIEW vw AS SELECT id FROM actor`,
		`CREATE VIEW lonely AS SELECT id FROM actor`,
		`CREATE VIRTUAL TABLE vt USING rtree(id, x0, x1)`,
		// The names are in another letter case, and some have no target column.
		`CREATE TABLE child2 (a REFERENCES VW (id) ON DELETE CASCADE, b REFERENCES vt)`,
		`CREATE TABLE child1 (a REFERENCES vw, b REFERENCES VT (id))`,
		// SQL can quote or escape these names in several ways.
		`CREATE VIEW "it's ""v""" AS SELECT id FROM actor`,
		`CREATE VIEW [a b] AS SELECT id FROM actor`,
		`CREATE TABLE child3 (a REFERENCES 'it''s "v"' (id), b REFERENCES "A B" (id))`,
	)

	all, err := getAllTableMetadata(t.Context(), db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	src := &metadata.Source{Tables: all}
	metadata.LinkForeignKeys(nil, src)

	for name, want := range map[string][]string{
		"vw":       {"child1.a", "child2.a"},
		"vt":       {"child1.b", "child2.b"},
		`it's "v"`: {"child3.a"},
		"a b":      {"child3.b"},
		"lonely":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			bulk := src.Table(name)
			require.NotNil(t, bulk)
			for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
				single, err := getTableMetadata(t.Context(), db, strings.ToUpper(name), counts)
				require.NoError(t, err)
				require.Empty(t, single.Error)
				if want == nil {
					require.Nil(t, single.FK)
					require.Nil(t, bulk.FK)
					continue
				}
				require.NotNil(t, single.FK)
				require.Empty(t, single.FK.Outgoing)
				var got []string
				for _, fk := range single.FK.Incoming {
					require.Equal(t, name, fk.RefTable)
					got = append(got, fk.Table+"."+strings.Join(fk.Columns, ","))
				}
				require.Equal(t, want, got)
				require.Equal(t, bulk.FK, single.FK)
			}
		})
	}
}

// TestTableMetadata_ViewForeignKeys_Queries verifies that inspecting a view by name
// runs a query to read the foreign keys that reference it only if there are any. Each
// query slows down "sq diff" for a source with many views.
func TestTableMetadata_ViewForeignKeys_Queries(t *testing.T) {
	count := 0
	db := countDB{substr: "fkl.on_update", count: &count, DB: openTestDB(t,
		`CREATE TABLE actor (id INTEGER PRIMARY KEY)`,
		`CREATE VIEW lonely AS SELECT id FROM actor`,
		`CREATE VIEW vw AS SELECT id FROM actor`,
		// The SQL has the name "lonely", but no foreign key references that view.
		`CREATE TABLE child (lonely REFERENCES actor, b REFERENCES VW (id))`,
	)}
	for name, want := range map[string]int{"lonely": 0, "vw": 1} {
		count = 0
		_, err := getTableMetadata(t.Context(), db, name, driver.WithRowCounts)
		require.NoError(t, err)
		require.Equal(t, want, count, name)
	}
}

// TestIsFKParentViewExpr verifies that the expression finds the foreign keys that
// reference a view or virtual table, and isn't true for an ordinary table, whose
// foreign keys are always read.
func TestIsFKParentViewExpr(t *testing.T) {
	db := openTestDB(t,
		`CREATE TABLE actor (id INTEGER PRIMARY KEY)`,
		`CREATE VIEW vw AS SELECT id FROM actor`,
		`CREATE VIEW lonely AS SELECT id FROM actor`,
		`CREATE VIRTUAL TABLE vt USING rtree(id, x0, x1)`,
		`CREATE TABLE child (a REFERENCES actor, b REFERENCES VW, c REFERENCES VT, d REFERENCES missing)`,
	)
	for name, want := range map[string]int{"vw": 1, "Vw": 1, "vt": 1, "lonely": 0, "actor": 0, "missing": 0} {
		var got int
		require.NoError(t, db.QueryRowContext(t.Context(), "SELECT "+sl3shared.IsFKParentViewExpr, name, name).Scan(&got))
		require.Equal(t, want, got, name)
	}
}

// countDB counts the queries that contain substr.
type countDB struct {
	sqlz.DB
	count  *int
	substr string
}

func (db countDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, db.substr) {
		*db.count++
	}
	return db.DB.QueryContext(ctx, query, args...)
}

// TestIsUnreadableErr tests which errors mean that a virtual table or view
// can't be read, and that an ordinary table is never reported as unreadable.
func TestIsUnreadableErr(t *testing.T) {
	view := &metadata.Table{Name: "vw", TableType: sqlz.TableTypeView}
	vtab := &metadata.Table{Name: "vt", TableType: sqlz.TableTypeVirtual}
	tbl := &metadata.Table{Name: "tbl", TableType: sqlz.TableTypeTable}
	db := openTestDB(t, `CREATE TABLE tbl (x INTEGER)`, `CREATE VIEW vw AS SELECT x FROM tbl`)

	testCases := []struct {
		name string
		err  error
		want bool
	}{
		{"error", sqlite3.Error{Code: sqlite3.ErrError}, true},
		{"corrupt_vtab", sqlite3.Error{Code: sqlite3.ErrCorrupt, ExtendedCode: sqlite3.ErrCorruptVTab}, true},
		{"mismatch", sqlite3.Error{Code: sqlite3.ErrMismatch}, true},
		{"too_big", sqlite3.Error{Code: sqlite3.ErrTooBig}, true},
		{"range", sqlite3.Error{Code: sqlite3.ErrRange}, true},
		{"corrupt", sqlite3.Error{Code: sqlite3.ErrCorrupt}, false},
		{"busy", sqlite3.Error{Code: sqlite3.ErrBusy}, false},
		{"locked", sqlite3.Error{Code: sqlite3.ErrLocked}, false},
		{"io", sqlite3.Error{Code: sqlite3.ErrIoErr}, false},
		{"canceled", context.Canceled, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := errw(tc.err)
			require.Equal(t, tc.want, isUnreadableErr(err))
			require.Equal(t, tc.want, canBeUnreadable(view, err))
			require.Equal(t, tc.want, canBeUnreadable(vtab, err))
			require.False(t, canBeUnreadable(tbl, err))

			got, gotErr := getUnreadableTable(t.Context(), db, "vw", err)
			require.NoError(t, gotErr)
			require.Equal(t, tc.want, got != nil)
			got, gotErr = getUnreadableTable(t.Context(), db, "tbl", err)
			require.NoError(t, gotErr)
			require.Nil(t, got)
		})
	}
}
