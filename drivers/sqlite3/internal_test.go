package sqlite3

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDriverMetadata verifies the static driver metadata. SQLite is an
// embedded SQL driver.
func TestDriverMetadata(t *testing.T) {
	md := (&driveri{}).DriverMetadata()
	require.Equal(t, drivertype.SQLite, md.Type)
	require.True(t, md.IsSQL)
	require.True(t, md.IsEmbeddedSQL)
	require.LessOrEqual(t, md.DefaultPort, 0)
}

// TestDialect_SingleWriter verifies that the SQLite dialect is marked
// single-writer (gh975): its rollback journal serializes writers, so
// concurrent cross-source join copies otherwise contend on the file lock
// and fail with "database is locked".
func TestDialect_SingleWriter(t *testing.T) {
	require.True(t, (&driveri{}).Dialect().SingleWriter)
}

var (
	KindFromDBTypeName = kindFromDBTypeName
	RTypeNullTime      = rtypeNullTime
)

// GetTblRowCounts exports getTblRowCounts. The count of a table that couldn't
// be counted is -1.
func GetTblRowCounts(ctx context.Context, db sqlz.DB, tblNames []string) ([]int64, error) {
	results, err := getTblRowCounts(ctx, db, tblNames)
	if err != nil {
		return nil, err
	}
	counts := make([]int64, len(results))
	for i := range results {
		counts[i] = results[i].count
		if results[i].err != nil {
			counts[i] = -1
		}
	}
	return counts, nil
}

func TestPlaceholders(t *testing.T) {
	testCases := []struct {
		numCols int
		numRows int
		want    string
	}{
		{numCols: 0, numRows: 0, want: ""},
		{numCols: 1, numRows: 1, want: "(?)"},
		{numCols: 2, numRows: 1, want: "(?, ?)"},
		{numCols: 1, numRows: 2, want: "(?), (?)"},
		{numCols: 2, numRows: 2, want: "(?, ?), (?, ?)"},
	}

	for _, tc := range testCases {
		got := placeholders(tc.numCols, tc.numRows)
		require.Equal(t, tc.want, got)
	}
}

func TestDsnFromLocation(t *testing.T) {
	testCases := []struct {
		loc     string
		want    string
		wantErr bool
	}{
		{loc: "", wantErr: true},
		{loc: "duckdb://x", wantErr: true},
		{loc: Prefix + "/path/to/foo.db", want: "/path/to/foo.db"},
		{loc: Prefix + "/path/to/foo.db?mode=ro", want: "/path/to/foo.db?mode=ro"},
		{loc: Prefix + "/path/to/foo.db?cache=shared&mode=rw", want: "/path/to/foo.db?cache=shared&mode=rw"},
		{loc: Prefix + "/path/to/foo.db?immutable=1", want: "/path/to/foo.db?immutable=1"},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got, err := dsnFromLocation(tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// Drop an index between pragma_index_list and pragma_index_info to reproduce
// concurrent DDL without depending on the timing of two connections.
type dropIndexDB struct {
	*sql.DB
}

func (db dropIndexDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if len(args) == 1 && args[0] == "ix_gone" {
		if _, err := db.ExecContext(ctx, "DROP INDEX ix_gone"); err != nil {
			return nil, errw(err)
		}
	}
	return db.DB.QueryContext(ctx, query, args...)
}

func TestGetTableIndexes_DroppedIndex(t *testing.T) {
	db, err := sql.Open(dbDrvr, filepath.Join(tu.TempDir(t), "indexes.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	_, err = db.ExecContext(t.Context(), `CREATE TABLE t(a, b);
CREATE INDEX ix_keep ON t(a, b);
CREATE INDEX ix_gone ON t(b);`)
	require.NoError(t, err)

	_, indexes, err := getTableIndexes(t.Context(), dropIndexDB{db}, "t")
	require.NoError(t, err)
	require.Len(t, indexes, 1)
	require.Equal(t, "ix_keep", indexes[0].Name)
	require.Equal(t, []string{"a", "b"}, indexes[0].Columns)
}

func TestConnDSN_ReadOnly(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	const (
		path   = "db %2F #1.sqlite"
		uri    = "file:db%20%252F%20%231.sqlite"
		params = "?_loc=America%2fNew_York&_journal_mode=DELETE"
	)
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	// Preserve parameter order and escaping, and never add a second mode.
	for _, tc := range []struct{ dsn, want string }{
		{path + params, uri + params + "&mode=rw"},
		{uri + params, uri + params + "&mode=rw"},
		{path + params + "#frag", uri + params + "&mode=rw#frag"},
		{uri + "?tag=mode=ro", uri + "?tag=mode=ro&mode=rw"},
		{path + params + "&mode=ro", uri + params + "&mode=ro"},
		{uri + "?mode=ro&cache=private", uri + "?mode=ro&cache=private"},
		{uri + "?mode=rwc", uri + "?mode=rwc"},
		{uri + "?%6dode=rw", uri + "?%6dode=rw"},
		{"file:memdb?mode=memory&cache=shared", "file:memdb?mode=memory&cache=shared"},
		{":memory:?cache=shared", ":memory:?cache=shared"},
	} {
		t.Run(tc.dsn, func(t *testing.T) {
			got, err := connDSN("@db", tc.dsn, driver.ModeReadOnly)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// A read-write DSN is also a file: URI, but gets no mode of its own, so that
// SQLite can create a missing file. Its transactions take the write lock when
// they begin, unless the location has its own _txlock (gh2259).
func TestConnDSN_ReadWrite(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	for _, tc := range []struct{ dsn, want string }{
		{"new #1.db", "file:new%20%231.db?_txlock=immediate"},
		{"new.db?_loc=UTC", "file:new.db?_loc=UTC&_txlock=immediate"},
		{"new.db?mode=rwc", "file:new.db?mode=rwc&_txlock=immediate"},
		{"new.db?immutable=0&cache=true", "file:new.db?immutable=0&cache=shared&_txlock=immediate"},
		{"file:new.db", "file:new.db?_txlock=immediate"},
		{"new.db?_txlock=deferred", "file:new.db?_txlock=deferred"},
		{"new.db?_loc=UTC#frag", "file:new.db?_loc=UTC&_txlock=immediate#frag"},
		{":memory:", ":memory:"},
	} {
		t.Run(tc.dsn, func(t *testing.T) {
			got, err := connDSN("@db", tc.dsn, driver.ModeReadWrite)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// An explicit read-only open ends with mode=ro, which overrides an earlier
// mode, and never uses a shared cache (gh2037).
func TestConnDSN_ReadOnlyExplicit(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	require.NoError(t, os.WriteFile("test.db", nil, 0o600))
	for _, tc := range []struct{ dsn, want string }{
		{"test.db", "file:test.db?mode=ro"},
		{"test.db?mode=ro", "file:test.db?mode=ro"},
		{"test.db?mode=rw", "file:test.db?mode=rw&mode=ro"},
		{"test.db?mode=rwc&cache=shared#frag", "file:test.db?mode=rwc&cache=private&mode=ro#frag"},
		{"test.db?mode=memory", "file:test.db?mode=memory"},
		{"test.db?mode=memory&mode=rwc", "file:test.db?mode=memory&mode=rwc&mode=ro"},
		{"test.db?_journal_mode=WAL&_loc=UTC&_journal=OFF", "file:test.db?_loc=UTC&mode=ro"},
		{"test.db?_auto_vacuum=full&_loc=UTC&_vacuum=2", "file:test.db?_loc=UTC&mode=ro"},
		{"test.db?_synchronous=OFF&_loc=UTC&_sync=0", "file:test.db?_loc=UTC&mode=ro"},
		{":memory:", ":memory:"},
	} {
		t.Run(tc.dsn, func(t *testing.T) {
			got, err := connDSN("@db", tc.dsn, driver.ModeReadOnlyExplicit)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestConnDSN_InvalidURI(t *testing.T) {
	for _, dsn := range []string{"file:/private%zz.db", "file://private@localhost/db", "file://private/db"} {
		_, err := connDSN("@db", dsn, driver.ModeReadOnly)
		require.EqualError(t, err, "@db: invalid SQLite file URI")
	}
}

func TestConnDSN_LegacyCache(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	require.NoError(t, os.WriteFile("test.db", nil, 0o600))
	for _, tc := range []struct{ dsn, want string }{
		{"test.db?cache=true", "file:test.db?cache=shared&mode=rw"},
		{"file:test.db?mode=ro&cache=false", "file:test.db?mode=ro&cache=private"},
		{"test.db?cache=FAST", "file:test.db?mode=rw"},
		{"test.db?cache=shared&mode=ro", "file:test.db?cache=private&mode=ro"},
		{"test.db?cache=true&mode=ro", "file:test.db?cache=private&mode=ro"},
		{"test.db?cache=shared&immutable=YES", "file:test.db?cache=private&immutable=YES&mode=rw"},
		{"test.db?tag=%2f&cache=FAST&tag=cache=true#frag", "file:test.db?tag=%2f&tag=cache=true&mode=rw#frag"},
		{"file:mem?%63ache=%74rue&mode=memory", "file:mem?%63ache=shared&mode=memory"},
	} {
		t.Run(tc.dsn, func(t *testing.T) {
			got, err := connDSN("@db", tc.dsn, driver.ModeReadOnly)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestScrubQueryError(t *testing.T) {
	const dsn = "file:test.db?tag=first&tag=first%2Bsecond&other=last+value&empty="
	err := errz.New("unexpected first%2Bsecond, first+second, last value and first")
	got := scrubQueryError(dsn, err)
	require.EqualError(t, got, "unexpected xxxxx, xxxxx, xxxxx and xxxxx")
	require.ErrorIs(t, got, err)

	// Redaction must preserve both typed errors and their causes.
	pathErr := &os.PathError{Op: "open", Path: "first", Err: context.Canceled}
	got = scrubQueryError("file:test.db?tag=first&_foreign_keys=on", errz.Err(pathErr))
	require.EqualError(t, got, "open xxxxx: context canceled")
	require.ErrorIs(t, got, context.Canceled)
	var target *os.PathError
	require.ErrorAs(t, got, &target)
	require.Same(t, pathErr, target)

	// Preserve the original error and its cause when nothing was exposed.
	canceled := errz.Wrap(context.Canceled, "connect")
	require.Same(t, canceled, scrubQueryError(dsn, canceled))
	require.Same(t, canceled, scrubQueryError("file:test.db?_foreign_keys=on&tag=cont&tag=text&tag=t+can", canceled))
}

// TestGetDBPropertiesNoSideEffects verifies gh699: getDBProperties must
// not execute pragmas that mutate the database or scan it end-to-end.
// The pragma table-valued function mechanism ("SELECT * FROM pragma_x")
// executes the pragma to produce its rows: notably "SELECT * FROM
// pragma_optimize" runs ANALYZE, writing sqlite_stat1 to the db file.
// That made the read-only metadata path a writer, so concurrent
// SourceMetadata calls contended for the file write lock and flaked
// with "database is locked" (SQLITE_BUSY) on loaded CI runners.
func TestGetDBPropertiesNoSideEffects(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(tu.TempDir(t), "gh699.db")

	db, err := sql.Open(dbDrvr, dbFile)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	// Single conn, so the priming query below and the pragma reads share
	// a connection: "PRAGMA optimize" only considers tables that the
	// current connection has queried.
	db.SetMaxOpenConns(1)

	// The dangling FK row (no parent table row, foreign_keys enforcement
	// is off by default) means pragma_foreign_key_check would return a
	// row if executed, making the foreign_key_check assertion below
	// load-bearing: on a violation-free db that pragma returns zero rows
	// and its key would be absent from props regardless.
	_, err = db.ExecContext(ctx, `CREATE TABLE t (a INTEGER);
WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x<5000)
INSERT INTO t SELECT x FROM c;
CREATE INDEX idx_t_a ON t(a);
CREATE TABLE parent (id INTEGER PRIMARY KEY);
CREATE TABLE child (pid INTEGER REFERENCES parent(id));
INSERT INTO child VALUES (999);`)
	require.NoError(t, err)

	// Prime the connection's query history so that, were getDBProperties
	// to execute pragma_optimize, the ANALYZE would actually fire.
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM t WHERE a = 42`).Scan(&n))
	require.Equal(t, 1, n)

	// Snapshot the db file: getDBProperties must not modify it. The
	// setup writes above are committed (delete journal mode, no other
	// connections), so the on-disk bytes are stable here.
	fileBytesBefore, err := os.ReadFile(dbFile)
	require.NoError(t, err)

	props, err := getDBProperties(ctx, db)
	require.NoError(t, err)
	require.NotEmpty(t, props)
	require.Contains(t, props, "journal_mode")

	// Side-effecting and whole-db-scanning pragmas must not be executed,
	// and thus must not appear as properties.
	for _, banned := range []string{
		"foreign_key_check", "incremental_vacuum", "integrity_check",
		"optimize", "quick_check", "wal_checkpoint",
	} {
		require.NotContains(t, props, banned)
	}

	// The acid test: the db must not have been modified. If
	// pragma_optimize executed, ANALYZE would have created sqlite_stat1.
	var statCount int
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE name LIKE 'sqlite_stat%'`).Scan(&statCount))
	require.Equal(t, 0, statCount, "getDBProperties must not write to the db (ANALYZE via pragma_optimize)")

	// Stronger still: the file bytes must be untouched. Unlike the
	// sqlite_stat1 check, this catches ANY write, independent of the
	// bundled SQLite's PRAGMA optimize heuristics.
	fileBytesAfter, err := os.ReadFile(dbFile)
	require.NoError(t, err)
	require.Equal(t, fileBytesBefore, fileBytesAfter, "getDBProperties must not modify the db file")
}

func TestFilePathFromLocation(t *testing.T) {
	testCases := []struct {
		loc  string
		want string
	}{
		{loc: "", want: ""},
		{loc: "duckdb:///foo.db", want: ""},
		{loc: Prefix, want: ""},
		{loc: Prefix + "/path/to/foo.db", want: "/path/to/foo.db"},
		{loc: Prefix + "/path/to/foo.db?mode=ro", want: "/path/to/foo.db"},
		{loc: Prefix + "/path/to/foo.db?cache=shared&mode=rw", want: "/path/to/foo.db"},
		{loc: Prefix + "/path/to/foo.db?immutable=1", want: "/path/to/foo.db"},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.want, filePathFromLocation(tc.loc))
		})
	}
}

func TestParseSemver(t *testing.T) {
	testCases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "3.45.1", want: "v3.45.1"},
		{raw: "3.46.0", want: "v3.46.0"},
		{raw: "not-a-version", wantErr: true},
		{raw: "", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := parseSemver(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

type countingDB struct {
	sqlz.DB
	queryRowCalls int
}

func (c *countingDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.queryRowCalls++
	return c.DB.QueryRowContext(ctx, query, args...)
}

// TestPopulateUntypedColumns_SingleQuery verifies that populateUntypedColumns
// issues a single SELECT typeof(...) query per table regardless of how many
// untyped columns the table has, and issues no queries when every column has
// a declared type. See #1758.
func TestPopulateUntypedColumns_SingleQuery(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(tu.TempDir(t), "untyped_batch.db")

	db, err := sql.Open(dbDrvr, dbFile)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	db.SetMaxOpenConns(1)

	_, err = db.ExecContext(ctx, `
CREATE TABLE multi (id INTEGER, a, b, c);
INSERT INTO multi VALUES (1, 'hello', 42, 3.5);
CREATE TABLE empty_untyped (x, y);
CREATE TABLE all_typed (id INTEGER, name TEXT);`)
	require.NoError(t, err)

	cdb := &countingDB{DB: db}

	multiMeta := &metadata.Table{
		Name: "multi",
		Columns: []*metadata.Column{
			{Name: "id", BaseType: "INTEGER", ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "a"},
			{Name: "b"},
			{Name: "c"},
		},
	}
	require.NoError(t, populateUntypedColumns(ctx, cdb, multiMeta))
	require.Equal(t, 1, cdb.queryRowCalls, "expected one query for all untyped columns")
	require.Equal(t, "INTEGER", multiMeta.Columns[0].BaseType)
	require.Empty(t, multiMeta.Columns[1].BaseType)
	require.Empty(t, multiMeta.Columns[1].ColumnType)
	require.Equal(t, kind.Text, multiMeta.Columns[1].Kind)
	require.Empty(t, multiMeta.Columns[2].BaseType)
	require.Equal(t, kind.Int, multiMeta.Columns[2].Kind)
	require.Empty(t, multiMeta.Columns[3].BaseType)
	require.Equal(t, kind.Float, multiMeta.Columns[3].Kind)

	cdb.queryRowCalls = 0
	emptyMeta := &metadata.Table{
		Name:    "empty_untyped",
		Columns: []*metadata.Column{{Name: "x"}, {Name: "y"}},
	}
	require.NoError(t, populateUntypedColumns(ctx, cdb, emptyMeta))
	require.Equal(t, 1, cdb.queryRowCalls)
	require.Empty(t, emptyMeta.Columns[0].BaseType)
	require.Equal(t, kind.Bytes, emptyMeta.Columns[0].Kind)
	require.Empty(t, emptyMeta.Columns[1].BaseType)
	require.Equal(t, kind.Bytes, emptyMeta.Columns[1].Kind)

	cdb.queryRowCalls = 0
	typedMeta := &metadata.Table{
		Name: "all_typed",
		Columns: []*metadata.Column{
			{Name: "id", BaseType: "INTEGER", ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "name", BaseType: "TEXT", ColumnType: "TEXT", Kind: kind.Text},
		},
	}
	require.NoError(t, populateUntypedColumns(ctx, cdb, typedMeta))
	require.Equal(t, 0, cdb.queryRowCalls, "expected no query when all columns have declared types")
}

// dropBeforeTypeofDB is a sqlz.DB that runs dropStmt just before the first
// SELECT typeof(...) query on table tblName, as another process or connection
// writing to the database file could.
type dropBeforeTypeofDB struct {
	sqlz.DB
	dropErr  error
	tblName  string
	dropStmt string
	dropped  bool
}

func (d *dropBeforeTypeofDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if !d.dropped && strings.HasPrefix(query, "SELECT typeof(") &&
		strings.HasSuffix(query, ` FROM "`+d.tblName+`" LIMIT 1`) {
		d.dropped = true
		_, d.dropErr = d.ExecContext(ctx, d.dropStmt)
	}
	return d.DB.QueryRowContext(ctx, query, args...)
}

// TestGetAllTableMetadata_VanishedBeforeTypeof verifies that
// getAllTableMetadata omits a table that's dropped after its row count and
// before the types of its untyped columns are read, rather than failing the
// whole scan. A view whose query reads a table that's dropped at that point
// still exists, so it's listed with its error.
func TestGetAllTableMetadata_VanishedBeforeTypeof(t *testing.T) {
	const ddl = `
CREATE TABLE base (x INTEGER);
INSERT INTO base VALUES (1);
CREATE TABLE gone (a);
INSERT INTO gone VALUES (1);
CREATE TABLE keep (b);
INSERT INTO keep VALUES ('k');
CREATE VIEW vb AS SELECT x + 0 AS y FROM base;
CREATE VIEW "" AS SELECT x + 0 AS z FROM base;`

	openDB := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open(dbDrvr, filepath.Join(tu.TempDir(t), "vanish.db"))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		db.SetMaxOpenConns(1)
		_, err = db.ExecContext(context.Background(), ddl)
		require.NoError(t, err)
		return db
	}

	// The pool has one connection, so a query run while another's rows
	// are open would wait forever: the deadline turns that into a failure.
	callCtx := func(t *testing.T) context.Context {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		return ctx
	}

	t.Run("dropped_table_omitted", func(t *testing.T) {
		db := &dropBeforeTypeofDB{DB: openDB(t), tblName: "gone", dropStmt: `DROP TABLE gone`}
		tbls, err := getAllTableMetadata(callCtx(t), db, "main", driver.MetadataOpts{})
		require.True(t, db.dropped)
		require.NoError(t, db.dropErr)
		require.NoError(t, err)

		var names []string
		for _, tbl := range tbls {
			names = append(names, tbl.Name)
		}
		require.Equal(t, []string{"", "base", "keep", "vb"}, names)
		require.Empty(t, tbls[2].Columns[0].BaseType)
		require.Equal(t, kind.Text, tbls[2].Columns[0].Kind)
	})

	// The view named "" checks that the empty Name of the error for a
	// schema-qualified table doesn't match the view's empty name.
	for _, viewName := range []string{"vb", ""} {
		t.Run("view_of_dropped_table_listed/"+viewName, func(t *testing.T) {
			db := &dropBeforeTypeofDB{DB: openDB(t), tblName: viewName, dropStmt: `DROP TABLE base`}
			tbls, err := getAllTableMetadata(callCtx(t), db, "main", driver.MetadataOpts{})
			require.True(t, db.dropped)
			require.NoError(t, db.dropErr)
			require.NoError(t, err)

			i := slices.IndexFunc(tbls, func(tbl *metadata.Table) bool { return tbl.Name == viewName })
			require.GreaterOrEqual(t, i, 0, "the view should be listed")
			require.Equal(t, "no such table: main.base", tbls[i].Error)
			require.Equal(t, int64(-1), tbls[i].RowCount)
			require.Empty(t, tbls[i].Columns)
		})
	}
}

// TestGetDBProperties_ExplicitReadOnly verifies that getDBProperties leaves
// out the query_only pragma, which an explicit read-only connection isn't
// allowed to read, rather than failing (gh2037). Other connections still
// report it.
func TestGetDBProperties_ExplicitReadOnly(t *testing.T) {
	ctx := context.Background()
	src := &source.Source{
		Handle:   "@props",
		Location: location.Parse(drivertype.SQLite, Prefix+filepath.ToSlash(filepath.Join(tu.TempDir(t), "props.db"))),
	}
	drvr := &driveri{log: lgt.New(t)}

	for _, mode := range []driver.AccessMode{
		driver.ModeReadWrite, driver.ModeReadOnly, driver.ModeReadOnlyExplicit,
	} {
		t.Run(mode.String(), func(t *testing.T) {
			grip, err := drvr.Open(ctx, src, mode)
			require.NoError(t, err)
			defer func() { require.NoError(t, grip.Close()) }()
			db, err := grip.DB(ctx)
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, "SELECT 1")
			require.NoError(t, err)

			props, err := getDBProperties(ctx, db)
			require.NoError(t, err)
			require.Contains(t, props, "page_size")
			if mode == driver.ModeReadOnlyExplicit {
				require.NotContains(t, props, "query_only")
			} else {
				require.Contains(t, props, "query_only")
			}
		})
	}
}

// TestCanReopenReadOnly verifies the driver.ReadOnlyReopener implementation:
// an in-memory or temporary database can't be reopened, because closing it
// discards its data.
func TestCanReopenReadOnly(t *testing.T) {
	testCases := []struct {
		loc  string
		want bool
	}{
		{loc: "sqlite3:///d/x.db", want: true},
		{loc: "sqlite3:///d/x.db" + scratchConnParams, want: true},
		{loc: "sqlite3:///d/x.db?mode=rwc", want: true},
		{loc: "sqlite3:///d/x.db?mode=memory&mode=rwc", want: true},
		{loc: "sqlite3:///d/100%/x#1.db", want: true},
		{loc: "sqlite3://file:/d/x.db?cache=shared", want: true},
		{loc: "sqlite3://", want: false},
		{loc: "sqlite3://?_synchronous=OFF", want: false},
		{loc: "sqlite3://:memory:", want: false},
		{loc: "sqlite3://:memory:?cache=shared", want: false},
		{loc: "sqlite3://x.db?mode=memory", want: false},
		{loc: "sqlite3://x.db?mode=rwc&mode=memory", want: false},
		{loc: "sqlite3://file::memory:?cache=shared", want: false},
		{loc: "sqlite3://file:%3Amemory%3A", want: false},
		{loc: "sqlite3://file:?mode=rwc", want: false},
		{loc: "sqlite3://file:x?mode=memory&cache=shared", want: false},
		{loc: "sqlite3:///d/x.db?vfs=memdb", want: false},
		{loc: "sqlite3://file:x?mode=memory#frag", want: false},
		{loc: "sqlite3://file:x?vfs=memdb#frag", want: false},
		{loc: "sqlite3://file:/d/x.db?mode=rwc#frag", want: true},
		{loc: "sqlite3:///d/x.db?mode=memory#frag", want: false},
		{loc: "sqlite3:///d/x.db?vfs=memdb#frag", want: false},
		{loc: "sqlite3:///d/x.db?mode=rwc#frag", want: true},
		{loc: "sqlite3:///d/x#1.db?mode=memory", want: false},
		{loc: "sqlite3://x.db?mode=%zz", want: false},
		{loc: "/d/x.db", want: false},
	}
	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			require.Equal(t, tc.want, (&driveri{}).CanReopenReadOnly(location.Parse(drivertype.SQLite, tc.loc)))
		})
	}
}

// TestMetadataForeignKeys_ImplicitTarget tests foreign keys declared without
// target columns, such as "REFERENCES parent". They target the parent's primary
// key, and SQLite reports each target column as NULL.
func TestMetadataForeignKeys_ImplicitTarget(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	for _, stmt := range []string{
		`CREATE TABLE parent (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE child (parent_id INTEGER REFERENCES parent)`,
		// The primary key order differs from the column order.
		`CREATE TABLE parent2 (a INTEGER, b INTEGER, PRIMARY KEY (b, a))`,
		`CREATE TABLE child2 (x INTEGER, y INTEGER, FOREIGN KEY (x, y) REFERENCES parent2)`,
		// SQLite allows a foreign key to a table that doesn't exist.
		`CREATE TABLE orphan (missing_id INTEGER REFERENCES missing)`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	allTables, err := getAllTableMetadata(ctx, db, "main", driver.MetadataOpts{})
	require.NoError(t, err)
	metadata.LinkForeignKeys(lgt.New(t), &metadata.Source{Tables: allTables})
	bulk := map[string]*metadata.Table{}
	for _, tbl := range allTables {
		bulk[tbl.Name] = tbl
	}

	testCases := []struct {
		child, parent    string
		columns, refCols []string
	}{
		{"child", "parent", []string{"parent_id"}, []string{"id"}},
		{"child2", "parent2", []string{"x", "y"}, []string{"b", "a"}},
		{"orphan", "", []string{"missing_id"}, []string{""}},
	}
	for _, tc := range testCases {
		single, err := getTableMetadata(ctx, db, tc.child, driver.MetadataOpts{})
		require.NoError(t, err)
		for _, tbl := range []*metadata.Table{single, bulk[tc.child]} {
			require.NotNil(t, tbl.FK)
			require.Len(t, tbl.FK.Outgoing, 1)
			require.Equal(t, tc.columns, tbl.FK.Outgoing[0].Columns)
			require.Equal(t, tc.refCols, tbl.FK.Outgoing[0].RefColumns)
		}

		if tc.parent == "" {
			continue
		}
		single, err = getTableMetadata(ctx, db, tc.parent, driver.MetadataOpts{})
		require.NoError(t, err)
		for _, tbl := range []*metadata.Table{single, bulk[tc.parent]} {
			require.NotNil(t, tbl.FK)
			require.Len(t, tbl.FK.Incoming, 1)
			require.Equal(t, tc.child, tbl.FK.Incoming[0].Table)
			require.Equal(t, tc.columns, tbl.FK.Incoming[0].Columns)
			require.Equal(t, tc.refCols, tbl.FK.Incoming[0].RefColumns)
		}
	}
}
