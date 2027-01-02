package postgres_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/postgres"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestSourceMetadata_DroppedTable(t *testing.T) {
	t.Parallel()

	th, src, drvr, _, db := testh.NewWith(t, sakila.Pg)
	ctx := th.Context
	schema := stringz.UniqSuffix("inspect_drop")
	require.NoError(t, drvr.CreateSchema(ctx, db, schema))
	t.Cleanup(func() { require.NoError(t, drvr.DropSchema(ctx, db, schema)) })

	src = src.Clone()
	src.Handle += "_inspect_drop"
	src.Schema = schema
	scanDB := th.OpenDB(src)
	_, err := scanDB.ExecContext(ctx, "CREATE TABLE disappearing (id int)")
	require.NoError(t, err)

	md, err := postgres.GetSourceMetadata(ctx, src, dropBeforeColumnMetadata{DB: scanDB}, false, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, schema, md.Schema)
	require.Empty(t, md.Tables, "the table dropped during the scan should be omitted")
}

// dropBeforeColumnMetadata drops the table after the scan has looked it up, but
// before its columns are read, then injects the XX000 that a concurrent DROP can
// cause (#1025).
type dropBeforeColumnMetadata struct{ *sql.DB }

func (db dropBeforeColumnMetadata) BeginTx(ctx context.Context, _ *sql.TxOptions) (*sql.Tx, error) {
	if _, err := db.ExecContext(ctx, "DROP TABLE disappearing"); err != nil {
		return nil, errz.Err(err)
	}
	return nil, &pgconn.PgError{Severity: "ERROR", Code: "XX000", Message: "could not open relation with OID 12345"}
}

// TestMetadata_VanishedBeforeColumnRead verifies the metadata of a table, view
// or materialized view that's dropped after it was looked up, but before its
// columns are read. The column query then returns no rows and no error, so the
// relation must be read again, to tell it from one that has no columns (#2574).
//
//   - dropped: a scan of the source leaves out the relation, and a lookup of
//     the relation itself returns the usual not-found error.
//   - recreated, altered: the relation is returned as it now is.
//   - no_columns: Postgres allows a relation with no columns. It's kept.
//
// If rows are counted, that must be done once, and be the last query of a lookup,
// so that no other query of the lookup can cause a view's query to be run again.
func TestMetadata_VanishedBeforeColumnRead(t *testing.T) {
	t.Parallel()

	const tblName = "probe"

	testCases := []struct {
		name   string
		create string
		// drop is executed just before the first read of the relation's columns,
		// and recreate just after it. Either can be empty.
		drop, recreate string
		// wantType is the relation's type, or empty if it shouldn't be found.
		wantType string
		wantCols []string
		wantRows int64 // The row count, if rows are counted.
	}{
		{
			name:   "table/dropped",
			create: "CREATE TABLE probe (id int)",
			drop:   "DROP TABLE probe",
		},
		{
			name:     "table/recreated",
			create:   "CREATE TABLE probe (id int)",
			drop:     "DROP TABLE probe",
			recreate: "CREATE TABLE probe AS SELECT 'x'::text AS a, 'y'::text AS b FROM generate_series(1, 3)",
			wantType: sqlz.TableTypeTable,
			wantCols: []string{"a", "b"},
			wantRows: 3,
		},
		{
			name:     "table/recreated_no_columns",
			create:   "CREATE TABLE probe (id int)",
			drop:     "DROP TABLE probe",
			recreate: "CREATE MATERIALIZED VIEW probe AS SELECT FROM generate_series(1, 3)",
			wantType: sqlz.TableTypeMaterializedView,
			wantRows: 3,
		},
		{
			name:     "table/no_columns",
			create:   "CREATE TABLE probe (); INSERT INTO probe DEFAULT VALUES",
			wantType: sqlz.TableTypeTable,
			wantRows: 1,
		},
		{
			name:   "view/dropped",
			create: "CREATE VIEW probe AS SELECT 1 AS id",
			drop:   "DROP VIEW probe",
		},
		{
			name:     "view/altered",
			create:   "CREATE VIEW probe AS SELECT",
			recreate: "CREATE OR REPLACE VIEW probe AS SELECT 1 AS id",
			wantType: sqlz.TableTypeView,
			wantCols: []string{"id"},
			wantRows: 1,
		},
		{
			name:     "view/no_columns",
			create:   "CREATE VIEW probe AS SELECT",
			wantType: sqlz.TableTypeView,
			wantRows: 1,
		},
		{
			name:   "matview/dropped",
			create: "CREATE MATERIALIZED VIEW probe AS SELECT 1 AS id",
			drop:   "DROP MATERIALIZED VIEW probe",
		},
		{
			name:     "matview/no_columns",
			create:   "CREATE MATERIALIZED VIEW probe AS SELECT",
			wantType: sqlz.TableTypeMaterializedView,
			wantRows: 1,
		},
	}

	for _, tc := range testCases {
		for countsName, counts := range map[string]driver.RowCounts{
			"counts": driver.WithRowCounts, "no_counts": driver.NoRowCounts,
		} {
			t.Run(tc.name+"/"+countsName, func(t *testing.T) {
				t.Parallel()

				th, src, drvr, _, db := testh.NewWith(t, sakila.Pg)
				ctx := th.Context

				// newScanDB returns a DB for a new schema that has the relation.
				newScanDB := func(t *testing.T) (*source.Source, *columnReadHookDB) {
					t.Helper()
					schema := stringz.UniqSuffix("inspect_vanished")
					require.NoError(t, drvr.CreateSchema(ctx, db, schema))
					t.Cleanup(func() { require.NoError(t, drvr.DropSchema(ctx, db, schema)) })

					scanSrc := src.Clone()
					scanSrc.Handle += "_" + schema
					scanSrc.Schema = schema
					scanDB := th.OpenDB(scanSrc)
					_, err := scanDB.ExecContext(ctx, tc.create)
					require.NoError(t, err)

					return scanSrc, &columnReadHookDB{DB: scanDB, t: t, before: tc.drop, after: tc.recreate}
				}

				requireTable := func(t *testing.T, tbl *metadata.Table, hookDB *columnReadHookDB) {
					t.Helper()
					require.NotNil(t, tbl)
					require.Equal(t, tblName, tbl.Name)
					require.Equal(t, tc.wantType, tbl.TableType)
					var gotCols []string
					for _, col := range tbl.Columns {
						gotCols = append(gotCols, col.Name)
					}
					require.Equal(t, tc.wantCols, gotCols)

					if counts == driver.NoRowCounts {
						require.Nil(t, tbl.RowCount)
						require.Zero(t, hookDB.rowCounts)
						return
					}
					require.Equal(t, new(tc.wantRows), tbl.RowCount)
					require.Equal(t, 1, hookDB.rowCounts, "the rows should be counted once")
				}

				t.Run("source", func(t *testing.T) {
					scanSrc, hookDB := newScanDB(t)
					md, err := postgres.GetSourceMetadata(ctx, scanSrc, hookDB, false, counts)
					require.NoError(t, err)
					if tc.wantType == "" {
						require.Empty(t, md.Tables, "the dropped relation should be left out")
						return
					}
					require.Len(t, md.Tables, 1)
					requireTable(t, md.Tables[0], hookDB)
				})

				t.Run("table", func(t *testing.T) {
					_, hookDB := newScanDB(t)
					tbl, err := postgres.GetTableMetadata(ctx, hookDB, tblName, counts)
					if tc.wantType == "" {
						requireNotExist(t, err, tblName)
						require.Nil(t, tbl)
						return
					}
					require.NoError(t, err)
					requireTable(t, tbl, hookDB)
					require.Equal(t, counts == driver.WithRowCounts, hookDB.countedLast,
						"counting the rows should be the lookup's last query")
				})
			})
		}
	}
}

// TestMetadata_RowCountNotExist verifies the metadata of a relation if counting
// its rows fails because a relation doesn't exist. That doesn't mean that it's
// the one being counted: a view can call a function that reads a table that's
// gone. Then the view must be kept, with an unknown row count (#2581).
func TestMetadata_RowCountNotExist(t *testing.T) {
	t.Parallel()

	const (
		probeFn = `CREATE FUNCTION probe_fn() RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN PERFORM 1 FROM no_such_table; RETURN true; END; $$; `
		brokenView = probeFn + "CREATE VIEW probe AS SELECT 1 AS id WHERE probe_fn()"
	)

	testCases := []struct {
		name   string
		create string
		// beforeCount is executed after the columns are read, but before the rows
		// are counted, and afterCount after they're first counted.
		beforeCount, afterCount string
		// failCheck makes the check for whether the relation still exists fail.
		failCheck bool
		// wantType is the relation's type, or empty if it shouldn't be found.
		wantType string
		wantCol  string
		wantRows *int64 // Nil if unknown.
		// lookupFails is whether a lookup of the relation itself returns an error
		// that doesn't name it. A scan of the source tries again.
		lookupFails bool
	}{
		{
			name:     "view_reads_missing_table",
			create:   brokenView,
			wantType: sqlz.TableTypeView,
			wantCol:  "id",
			wantRows: nil,
		},
		{
			name:      "check_fails",
			create:    brokenView,
			failCheck: true,
		},
		{
			name:        "table_dropped",
			create:      "CREATE TABLE probe (id int)",
			beforeCount: "DROP TABLE probe",
		},
		{
			name:        "matview_dropped",
			create:      "CREATE MATERIALIZED VIEW probe AS SELECT 1 AS id",
			beforeCount: "DROP MATERIALIZED VIEW probe",
		},
		{
			name:       "view_dropped_after_count",
			create:     brokenView,
			afterCount: "DROP VIEW probe",
		},
		{
			name:        "replaced_after_count",
			create:      "CREATE TABLE probe (id int)",
			beforeCount: "DROP TABLE probe",
			afterCount:  "CREATE MATERIALIZED VIEW probe AS SELECT 1 AS new_id",
			wantType:    sqlz.TableTypeMaterializedView,
			wantCol:     "new_id",
			wantRows:    new(int64(1)),
			lookupFails: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, sakila.Pg)
			ctx := th.Context

			newScanDB := func(t *testing.T) (*source.Source, *columnReadHookDB) {
				t.Helper()
				schema := stringz.UniqSuffix("inspect_count")
				require.NoError(t, drvr.CreateSchema(ctx, db, schema))
				t.Cleanup(func() { require.NoError(t, drvr.DropSchema(ctx, db, schema)) })

				scanSrc := src.Clone()
				scanSrc.Handle += "_" + schema
				scanSrc.Schema = schema
				hookDB := &columnReadHookDB{
					DB: th.OpenDB(scanSrc), t: t,
					after: tc.beforeCount, afterCount: tc.afterCount, failCheck: tc.failCheck,
				}
				_, err := hookDB.ExecContext(ctx, tc.create)
				require.NoError(t, err)
				return scanSrc, hookDB
			}

			requireTable := func(t *testing.T, tbl *metadata.Table) {
				t.Helper()
				require.NotNil(t, tbl)
				require.Equal(t, "probe", tbl.Name)
				require.Equal(t, tc.wantType, tbl.TableType)
				require.Equal(t, tc.wantRows, tbl.RowCount)
				require.Len(t, tbl.Columns, 1)
				require.Equal(t, tc.wantCol, tbl.Columns[0].Name)
			}

			// requireCheckFailed requires that err is the error from the check. It
			// must not be a not-found error, or a scan would leave out the relation.
			requireCheckFailed := func(t *testing.T, err error) {
				t.Helper()
				require.ErrorContains(t, err, "division by zero")
				require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
			}

			t.Run("source", func(t *testing.T) {
				scanSrc, hookDB := newScanDB(t)
				md, err := postgres.GetSourceMetadata(ctx, scanSrc, hookDB, false, driver.WithRowCounts)
				if tc.failCheck {
					requireCheckFailed(t, err)
					return
				}
				require.NoError(t, err)
				if tc.wantType == "" {
					require.Empty(t, md.Tables, "the dropped relation should be left out")
					return
				}
				require.Len(t, md.Tables, 1)
				requireTable(t, md.Tables[0])
			})

			t.Run("table", func(t *testing.T) {
				_, hookDB := newScanDB(t)
				tbl, err := postgres.GetTableMetadata(ctx, hookDB, "probe", driver.WithRowCounts)
				require.Equal(t, 1, hookDB.rowCounts)
				switch {
				case tc.failCheck:
					requireCheckFailed(t, err)
					require.Nil(t, tbl)
				case tc.lookupFails:
					requireNotExist(t, err, "")
					require.True(t, postgres.IsErrRelationNotExist(err), "a scan should try again")
					require.Nil(t, tbl)
				case tc.wantType == "":
					requireNotExist(t, err, "probe")
					require.Nil(t, tbl)
				default:
					require.NoError(t, err)
					requireTable(t, tbl)
				}
			})
		})
	}
}

// requireNotExist requires that err is a driver.NotExistError for the relation
// name. If name is empty, the error must not name a relation.
func requireNotExist(t *testing.T, err error, name string) {
	t.Helper()
	require.Error(t, err)
	notExistErr, ok := errz.As[*driver.NotExistError](err)
	require.True(t, ok, "got: %v", err)
	require.Equal(t, name, notExistErr.Name)
}

// columnReadHookDB executes statements at these points:
//
//   - before: just before the first read of a relation's columns. Only the column
//     queries use a transaction, so BeginTx marks the read.
//   - after: before the next call to QueryContext, which is the query for a
//     table's or view's constraints, or before the rows are counted, if that's
//     sooner, as for a materialized view.
//   - afterCount: after the first query that counts rows, if it fails.
//
// If failCheck is true, the first query after a failed count fails too, with a
// division by zero.
//
// It also tracks the queries that count rows. It isn't safe for concurrent use,
// so a scan must have only one relation.
type columnReadHookDB struct {
	*sql.DB
	t             *testing.T
	before, after string
	afterCount    string
	failCheck     bool
	countFailed   bool
	colsRead      bool
	rowCounts     int  // The number of queries that counted rows.
	countedLast   bool // Whether the latest query counted rows.
}

func (db *columnReadHookDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if err := db.execOnce(ctx, &db.before); err != nil {
		return nil, err
	}
	db.colsRead = true
	db.countedLast = false
	tx, err := db.DB.BeginTx(ctx, opts)
	return tx, errz.Err(err)
}

func (db *columnReadHookDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if db.colsRead {
		if err := db.execOnce(ctx, &db.after); err != nil {
			return nil, err
		}
	}
	db.countedLast = false
	rows, err := db.DB.QueryContext(ctx, query, args...)
	return rows, errz.Err(err)
}

func (db *columnReadHookDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	db.countedLast = strings.HasPrefix(query, "SELECT COUNT(*) FROM ")
	if !db.countedLast {
		if db.failCheck && db.countFailed {
			db.countFailed = false
			return db.DB.QueryRowContext(ctx, "SELECT 1/0")
		}
		return db.DB.QueryRowContext(ctx, query, args...)
	}
	db.rowCounts++
	// QueryRowContext can't return an error of its own. This can be called on
	// another goroutine, so it can't use require.
	if err := db.execOnce(ctx, &db.after); err != nil {
		db.t.Errorf("before the count: %v", err)
	}
	row := db.DB.QueryRowContext(ctx, query, args...)
	if row.Err() != nil {
		// The query failed, so it doesn't hold a lock on the relation.
		db.countFailed = true
		if err := db.execOnce(ctx, &db.afterCount); err != nil {
			db.t.Errorf("after the count: %v", err)
		}
	}
	return row
}

// execOnce executes *stmt, unless it's empty, and then empties it.
func (db *columnReadHookDB) execOnce(ctx context.Context, stmt *string) error {
	if *stmt == "" {
		return nil
	}
	_, err := db.ExecContext(ctx, *stmt)
	*stmt = ""
	return errz.Err(err)
}

func TestSourceMetadata_MissingDefinitions(t *testing.T) {
	t.Parallel()

	th, src, drvr, _, db := testh.NewWith(t, sakila.Pg)
	ctx := th.Context
	schema := stringz.UniqSuffix("inspect_definitions")
	require.NoError(t, drvr.CreateSchema(ctx, db, schema))
	t.Cleanup(func() { require.NoError(t, drvr.DropSchema(ctx, db, schema)) })

	src = src.Clone()
	src.Handle += "_inspect_definitions"
	src.Schema = schema
	scanDB := th.OpenDB(src)
	_, err := scanDB.ExecContext(ctx, `CREATE TABLE probe (
  id int,
  CONSTRAINT a_missing CHECK (id > 0),
  CONSTRAINT b_retained CHECK (id < 100)
);
CREATE FUNCTION probe_fn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END; $$;
CREATE TRIGGER a_missing BEFORE INSERT ON probe FOR EACH ROW EXECUTE PROCEDURE probe_fn();
CREATE TRIGGER b_retained BEFORE INSERT ON probe FOR EACH ROW EXECUTE PROCEDURE probe_fn();`)
	require.NoError(t, err)

	t.Run("check_constraint", func(t *testing.T) {
		t.Parallel()

		db := nullDefinitionDB{DB: scanDB, replace: strings.NewReplacer(
			"pg_get_constraintdef(con.oid, TRUE)",
			"pg_get_constraintdef(CASE WHEN con.conname = 'a_missing' THEN 0::oid ELSE con.oid END, TRUE)",
		)}
		md, err := postgres.GetSourceMetadata(ctx, src, db, false, driver.WithRowCounts)
		require.NoError(t, err)
		tbl := md.Table("probe")
		require.NotNil(t, tbl)
		require.Len(t, tbl.CheckConstraints, 1)
		require.Equal(t, "b_retained", tbl.CheckConstraints[0].Name)
		require.Contains(t, tbl.CheckConstraints[0].Clause, "id < 100")
	})

	t.Run("trigger", func(t *testing.T) {
		t.Parallel()

		db := nullDefinitionDB{DB: scanDB, replace: strings.NewReplacer(
			"pg_get_triggerdef(t.oid, TRUE)",
			"pg_get_triggerdef(CASE WHEN t.tgname = 'a_missing' THEN 0::oid ELSE t.oid END, TRUE)",
		)}
		md, err := postgres.GetSourceMetadata(ctx, src, db, false, driver.WithRowCounts)
		require.NoError(t, err)
		tbl := md.Table("probe")
		require.NotNil(t, tbl)
		require.Len(t, tbl.Triggers, 1)
		require.Equal(t, "b_retained", tbl.Triggers[0].Name)
		require.Contains(t, tbl.Triggers[0].Definition, "CREATE TRIGGER b_retained")
	})
}

// nullDefinitionDB makes Postgres deparse a missing OID for a catalog row,
// which returns the same NULL as when a definition vanishes mid-scan (#1025).
type nullDefinitionDB struct {
	*sql.DB
	replace *strings.Replacer
}

func (db nullDefinitionDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := db.DB.QueryContext(ctx, db.replace.Replace(query), args...)
	return rows, errz.Err(err)
}

func pgIndexByName(idxs []*metadata.Index, name string) *metadata.Index {
	for _, idx := range idxs {
		if idx.Name == name {
			return idx
		}
	}
	return nil
}

// TestIndexes_ExpressionArity_Postgres verifies that a Postgres
// expression key (attnum=0 in pg_index.indkey) is preserved as an
// empty-string sentinel, and that an all-expression index is omitted.
func TestIndexes_ExpressionArity_Postgres(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("idx_arity")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" (a INT, b TEXT, c INT)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	_, err = db.ExecContext(th.Context,
		"CREATE INDEX ix_mixed ON "+tbl+" (a, lower(b), c)")
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context,
		"CREATE INDEX ix_allexpr ON "+tbl+" (lower(b))")
	require.NoError(t, err)

	md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)

	mixed := pgIndexByName(md.Indexes, "ix_mixed")
	require.NotNil(t, mixed, "ix_mixed should be reported")
	require.Equal(t, []string{"a", "", "c"}, mixed.Columns,
		"the lower(b) key position must be the empty-string sentinel")
	require.Nil(t, pgIndexByName(md.Indexes, "ix_allexpr"),
		"an all-expression index must be omitted")
}

// TestIndexes_IncludeFilter_Postgres pins that INCLUDE/covering columns
// are excluded from Index.Columns (only key columns appear).
func TestIndexes_IncludeFilter_Postgres(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	// INCLUDE covering indexes were added in Postgres 11; there is no pre-11
	// equivalent to introspect.
	if !th.DBSemverAtLeast(sakila.Pg, "v11.0.0") {
		t.Skip("INCLUDE covering indexes require Postgres >= 11")
	}

	tbl := stringz.UniqTableName("idx_include")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" (k INT, extra TEXT)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	_, err = db.ExecContext(th.Context,
		"CREATE UNIQUE INDEX ix_inc ON "+tbl+" (k) INCLUDE (extra)")
	require.NoError(t, err)

	md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)

	inc := pgIndexByName(md.Indexes, "ix_inc")
	require.NotNil(t, inc)
	require.Equal(t, []string{"k"}, inc.Columns,
		"INCLUDE column 'extra' must not appear in Index.Columns")
}

// Postgres allows different tables to reuse a foreign key name. Both
// directions must agree with the full schema, even for identical column names.
func TestForeignKey_ReusedName_Postgres(t *testing.T) {
	t.Parallel()

	th, src, drvr, _, db := testh.NewWith(t, sakila.Pg)
	ctx := th.Context
	schema := stringz.UniqSuffix("fk_names")
	require.NoError(t, drvr.CreateSchema(ctx, db, schema))
	t.Cleanup(func() { require.NoError(t, drvr.DropSchema(ctx, db, schema)) })

	src = src.Clone()
	src.Handle += "_fk_names"
	src.Schema = schema
	grip := th.Open(src)
	_, err := th.OpenDB(src).ExecContext(ctx, `CREATE TABLE users (id int PRIMARY KEY);
CREATE TABLE orgs (id int PRIMARY KEY);
CREATE TABLE orders (owner_id int, CONSTRAINT fk_owner FOREIGN KEY (owner_id)
  REFERENCES users(id) ON DELETE CASCADE);
CREATE TABLE invoices (owner_id int, CONSTRAINT fk_owner FOREIGN KEY (owner_id)
  REFERENCES orgs(id) ON UPDATE RESTRICT);
CREATE TABLE shipments (owner_id int, CONSTRAINT fk_owner FOREIGN KEY (owner_id)
  REFERENCES users(id) ON DELETE SET DEFAULT);`)
	require.NoError(t, err)

	all, err := grip.SourceMetadata(ctx, false, driver.WithRowCounts)
	require.NoError(t, err)
	key := func(child, parent, onDelete, onUpdate string) *metadata.ForeignKey {
		return &metadata.ForeignKey{
			Name: "fk_owner", Table: child, Columns: []string{"owner_id"},
			RefTable: parent, RefColumns: []string{"id"}, OnDelete: onDelete, OnUpdate: onUpdate,
		}
	}
	orders := key("orders", "users", "CASCADE", "NO ACTION")
	invoices := key("invoices", "orgs", "NO ACTION", "RESTRICT")
	shipments := key("shipments", "users", "SET DEFAULT", "NO ACTION")
	for name, want := range map[string]*metadata.FKGroup{
		"orders":    {Outgoing: []*metadata.ForeignKey{orders}},
		"invoices":  {Outgoing: []*metadata.ForeignKey{invoices}},
		"shipments": {Outgoing: []*metadata.ForeignKey{shipments}},
		"users":     {Incoming: []*metadata.ForeignKey{orders, shipments}},
		"orgs":      {Incoming: []*metadata.ForeignKey{invoices}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tbl, err := grip.TableMetadata(ctx, name, driver.WithRowCounts)
			require.NoError(t, err)
			require.Equal(t, want, tbl.FK)
			require.NotNil(t, all.Table(name))
			require.Equal(t, want, all.Table(name).FK)
		})
	}
}

// A foreign key can also share a name with another table's primary or
// unique key. Only the declaring table's columns belong to each constraint.
func TestForeignKey_ConstraintScope_Postgres(t *testing.T) {
	t.Parallel()

	th, src, drvr, _, db := testh.NewWith(t, sakila.Pg)
	ctx := th.Context
	schema := stringz.UniqSuffix("fk_scope")
	other := schema + "_other"
	for _, name := range []string{schema, other} {
		require.NoError(t, drvr.CreateSchema(ctx, db, name))
		t.Cleanup(func() { require.NoError(t, drvr.DropSchema(ctx, db, name)) })
	}

	src = src.Clone()
	src.Handle += "_fk_scope"
	src.Schema = schema
	grip := th.Open(src)
	_, err := th.OpenDB(src).ExecContext(ctx, `CREATE TABLE users (
  id int CONSTRAINT user_id PRIMARY KEY,
  code int CONSTRAINT user_code UNIQUE,
  manager int REFERENCES users(id)
);
CREATE TABLE `+other+`.users (id int PRIMARY KEY);
CREATE TABLE orders (
  owner_id int CONSTRAINT user_id REFERENCES `+other+`.users(id),
  owner_code int CONSTRAINT user_code REFERENCES users(code)
);
CREATE TABLE `+other+`.orders (owner_id int REFERENCES users(id));`)
	require.NoError(t, err)

	users, err := grip.TableMetadata(ctx, "users", driver.WithRowCounts)
	require.NoError(t, err)
	orders, err := grip.TableMetadata(ctx, "orders", driver.WithRowCounts)
	require.NoError(t, err)
	all, err := grip.SourceMetadata(ctx, false, driver.WithRowCounts)
	require.NoError(t, err)
	for _, tbl := range []*metadata.Table{orders, all.Table("orders")} {
		require.NotNil(t, tbl)
		require.NotNil(t, tbl.Column("owner_id"))
		require.False(t, tbl.Column("owner_id").PrimaryKey)
		require.NotNil(t, tbl.FK)
		require.Len(t, tbl.FK.Outgoing, 2)
		require.Equal(t, other, tbl.FK.Outgoing[1].RefSchema)
	}
	for _, tbl := range []*metadata.Table{users, all.Table("users")} {
		require.NotNil(t, tbl)
		require.Len(t, tbl.UniqueConstraints, 1)
		require.Equal(t, []string{"code"}, tbl.UniqueConstraints[0].Columns)
		require.NotNil(t, tbl.FK)
		require.Len(t, tbl.FK.Incoming, 2)
		require.Equal(t, "user_code", tbl.FK.Incoming[0].Name)
		require.Len(t, tbl.FK.Outgoing, 1)
		require.Equal(t, tbl.FK.Outgoing[0], tbl.FK.Incoming[1])
	}
}

// TestForeignKey_CompositeOrdering_Postgres verifies that a composite FK
// preserves the declared column pairing across (Columns, RefColumns) —
// a driver miscounting ordinal positions in the row scan would scramble
// the pairing and ship a structurally invalid FK.
//
// The parent PK is declared (b, a) — alphabetically descending — while
// the child FK is declared (x, y) — alphabetically ascending. This
// asymmetry means a loader that pairs by position correctly produces
// Columns=[x,y] / RefColumns=[b,a], but any loader bug that sorts
// either side independently (or that pairs by name rather than by
// position) yields a deterministically wrong result that this test
// catches.
func TestForeignKey_CompositeOrdering_Postgres(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_comp_parent")
	child := stringz.UniqTableName("fk_comp_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (a INT, b INT, PRIMARY KEY (b, a))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+child+" (x INT, y INT, FOREIGN KEY (x, y) REFERENCES "+parent+" (b, a))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

	md, err := th.Open(src).TableMetadata(th.Context, child, driver.WithRowCounts)
	require.NoError(t, err)
	require.NotNil(t, md.FK)
	require.Len(t, md.FK.Outgoing, 1)
	fk := md.FK.Outgoing[0]
	require.Equal(t, parent, fk.RefTable)
	require.Equal(t, []string{"x", "y"}, fk.Columns)
	require.Equal(t, []string{"b", "a"}, fk.RefColumns)
}

// TestForeignKey_OnDeleteOnUpdate_Postgres pins that the loader
// translates explicit delete and update actions from pg_constraint.
func TestForeignKey_OnDeleteOnUpdate_Postgres(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_act_parent")
	child := stringz.UniqTableName("fk_act_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (id INT PRIMARY KEY)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+child+" (parent_id INT REFERENCES "+parent+
			" (id) ON DELETE CASCADE ON UPDATE SET NULL)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

	md, err := th.Open(src).TableMetadata(th.Context, child, driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, md.FK.Outgoing, 1)
	fk := md.FK.Outgoing[0]
	require.Equal(t, "CASCADE", fk.OnDelete)
	require.Equal(t, "SET NULL", fk.OnUpdate)
}

// TestForeignKey_ReservedWordColumn_Postgres verifies that a quoted
// reserved-word column name ("from") round-trips through the FK loader
// unquoted in Columns / RefColumns. A loader that strips or
// double-quotes the identifier would surface the wrong name.
func TestForeignKey_ReservedWordColumn_Postgres(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_rw_parent")
	child := stringz.UniqTableName("fk_rw_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (id INT PRIMARY KEY)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		`CREATE TABLE `+child+` ("from" INT, FOREIGN KEY ("from") REFERENCES `+parent+` (id))`)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

	md, err := th.Open(src).TableMetadata(th.Context, child, driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, md.FK.Outgoing, 1)
	fk := md.FK.Outgoing[0]
	require.Equal(t, []string{"from"}, fk.Columns,
		`quoted reserved-word column "from" must round-trip unquoted in Columns`)
	require.Equal(t, []string{"id"}, fk.RefColumns)
}

// TestPostgres_CheckConstraints verifies that CHECK constraints are
// populated from the Postgres catalog via pg_constraint.
func TestPostgres_CheckConstraints(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("chk_widget")
	conName := tbl + "_price_positive"
	_, err := db.ExecContext(th.Context,
		`CREATE TABLE `+tbl+` (id INT, price NUMERIC, CONSTRAINT `+conName+` CHECK (price > 0))`)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)
	require.NotEmpty(t, md.CheckConstraints, "CheckConstraints should not be empty")

	var found bool
	for _, cc := range md.CheckConstraints {
		if cc.Name == conName {
			found = true
			require.Contains(t, cc.Clause, "price",
				"CHECK clause should contain 'price'")
			break
		}
	}
	require.True(t, found, "CHECK constraint %q not found in CheckConstraints", conName)
}

// TestPostgres_QuotedTableName_Metadata pins that table metadata loads for a
// table whose name contains a double-quote. getTableMetadata must resolve the
// OID via a pg_class JOIN on the bound name and use an escaped identifier in the
// COUNT subquery; raw interpolation built malformed SQL, which surfaced as a
// flake when a full-source scan happened to run while such a table existed
// (issue #1025).
func TestPostgres_QuotedTableName_Metadata(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	// The PRIMARY KEY matters: getPgConstraints resolves each constraint row's
	// table via quote_ident(kcu.table_name)::regclass, and that expression only
	// evaluates when the table has at least one constraint. Without the PK, the
	// constraint path would go untested for a quoted name.
	tbl := stringz.UniqTableName(`me"ta`)
	qtbl := stringz.DoubleQuote(tbl)
	_, err := db.ExecContext(th.Context, `CREATE TABLE `+qtbl+` (id INT PRIMARY KEY, name TEXT)`)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	_, err = db.ExecContext(th.Context, `INSERT INTO `+qtbl+` (id, name) VALUES (1, 'a'), (2, 'b')`)
	require.NoError(t, err)

	md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, tbl, md.Name)
	require.Equal(t, new(int64(2)), md.RowCount, "RowCount must load for a quoted table name")
	require.Len(t, md.Columns, 2)

	idCol := md.Column("id")
	require.NotNil(t, idCol)
	require.True(t, idCol.PrimaryKey,
		"PK must load for a quoted table name (getPgConstraints)")
}

// TestPostgres_QuotedMatviewName_Metadata pins that matview metadata loads for
// a name that regclass text-parsing mishandles. getMatviewMetadata resolves
// name via quote_ident($1)::regclass; the previous raw $1::regclass parsed the
// value as SQL identifier syntax, so an uppercase name case-folded to a miss,
// a dotted name was read as a schema qualifier, and a leading double-quote was
// a syntax error. (An embedded mid-name double-quote happens to survive the
// old form, so it alone would not catch a regression.) The name here combines
// uppercase, a dot, and a double-quote to cover case-folding, qualification,
// and the COUNT(*) identifier escaping at once.
func TestPostgres_QuotedMatviewName_Metadata(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	// Not stringz.UniqTableName, which lowercases: the uppercase char is part
	// of the regression surface.
	mv := `Mv.we"ird__` + stringz.Uniq8()
	qmv := stringz.DoubleQuote(mv)
	_, err := db.ExecContext(th.Context,
		`CREATE MATERIALIZED VIEW `+qmv+` AS SELECT 1 AS id, 'a' AS label`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, `DROP MATERIALIZED VIEW IF EXISTS `+qmv)
	})

	md, err := th.Open(src).TableMetadata(th.Context, mv, driver.WithRowCounts)
	require.NoError(t, err, "TableMetadata must load for a quoted matview name")
	require.Equal(t, mv, md.Name)
	require.Equal(t, sqlz.TableTypeMaterializedView, md.TableType)
	require.Equal(t, new(int64(1)), md.RowCount, "RowCount must load for a quoted matview name")
	require.Len(t, md.Columns, 2)
	require.NotEmpty(t, md.ViewDefinition, "ViewDefinition must load for a quoted matview name")
}

// TestPostgres_TempTableShadow_TableMetadata pins that per-table metadata
// describes the schema table even when a same-named temp table exists in the
// session. A relation name cannot be a bind parameter in a FROM clause, so the
// row-count query interpolates the identifier; if that identifier (or a
// quote_ident()::regclass lookup) is unqualified, it resolves via the search
// path, where pg_temp precedes the current schema, and the value describes a
// different relation than the OID-resolved size and comment. getTableMetadata
// must schema-qualify the COUNT identifier, and the getPgColumns comment
// subquery must schema-qualify its regclass lookup (issue #945).
//
// The pool is pinned to a single connection so that the session-scoped temp
// table is deterministically visible to the metadata queries.
func TestPostgres_TempTableShadow_TableMetadata(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	if src.Options == nil {
		src.Options = options.Options{}
	}
	src.Options[driver.OptConnMaxOpen.Key()] = 1
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("shadow")
	_, err := db.ExecContext(th.Context, `CREATE TABLE `+tbl+` (id INT PRIMARY KEY)`)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	_, err = db.ExecContext(th.Context, `INSERT INTO `+tbl+` (id) VALUES (1), (2)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `COMMENT ON COLUMN `+tbl+`.id IS 'the real id'`)
	require.NoError(t, err)

	// The temp table shadows tbl on the search path for this session: it has a
	// different row count and no column comment. Its auto-named PK constraint
	// (tbl_pkey) collides with the schema table's, exercising the constraint
	// subqueries too.
	_, err = db.ExecContext(th.Context, `CREATE TEMP TABLE `+tbl+` (id INT PRIMARY KEY)`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.ExecContext(th.Context, `DROP TABLE IF EXISTS pg_temp.`+tbl) })
	_, err = db.ExecContext(th.Context,
		`INSERT INTO pg_temp.`+tbl+` (id) VALUES (1), (2), (3), (4), (5)`)
	require.NoError(t, err)

	md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, new(int64(2)), md.RowCount,
		"RowCount must come from the schema table, not the pg_temp shadow")
	idCol := md.Column("id")
	require.NotNil(t, idCol)
	require.Equal(t, "the real id", idCol.Comment,
		"column comment must come from the schema table, not the pg_temp shadow")
	require.True(t, idCol.PrimaryKey)
}

// TestPostgres_TableMetadata_NotFound pins the error classification for a
// nonexistent relation. Since #945, getTableMetadata confirms existence before
// running the row-count query, so a missing relation surfaces via the
// getMatviewMetadata fallback's canonical not-found error. That error must be
// typed driver.NotExistError, the same as a 42P01 wrapped by errw, so that the
// source-wide scan's dropped-mid-scan tolerance still recognizes it.
func TestPostgres_TableMetadata_NotFound(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)

	_, err := th.Open(src).TableMetadata(th.Context, stringz.UniqTableName("no_such"), driver.WithRowCounts)
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err),
		"a missing table must surface as driver.NotExistError")
}

// TestPostgres_ViewDefinition verifies that ViewDefinition is populated for
// views and is empty for base tables.
func TestPostgres_ViewDefinition(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("vdef_base")
	view := stringz.UniqTableName("vdef_view")

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE `+tbl+` (id INT, price NUMERIC)`)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context,
		`CREATE VIEW `+view+` AS SELECT id, price FROM `+tbl+` WHERE price > 0`)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, `DROP VIEW IF EXISTS `+view)
		th.DropTable(src, tablefq.New(tbl))
	})

	viewMd, err := th.Open(src).TableMetadata(th.Context, view, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, sqlz.TableTypeView, viewMd.TableType, "TableType should be 'view'")
	require.NotEmpty(t, viewMd.ViewDefinition, "ViewDefinition should not be empty for a view")
	require.Contains(t, viewMd.ViewDefinition, "WHERE",
		"ViewDefinition should contain 'WHERE'")

	// Base table must have empty ViewDefinition.
	tblMd, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)
	require.Empty(t, tblMd.ViewDefinition, "ViewDefinition should be empty for a base table")
}

// TestPostgres_Triggers verifies that trigger metadata is populated from the
// Postgres catalog via pg_trigger.
func TestPostgres_Triggers(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("trig_widget")
	fnName := tbl + "_fn"
	trigName := tbl + "_audit"

	_, err := db.ExecContext(th.Context, `CREATE TABLE `+tbl+` (id INT)`)
	require.NoError(t, err)
	t.Cleanup(func() {
		th.DropTable(src, tablefq.New(tbl))
		_, _ = db.ExecContext(th.Context, `DROP FUNCTION IF EXISTS `+fnName+`()`)
	})

	_, err = db.ExecContext(th.Context,
		`CREATE FUNCTION `+fnName+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END; $$`)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context,
		`CREATE TRIGGER `+trigName+` AFTER INSERT OR UPDATE ON `+tbl+
			` FOR EACH ROW EXECUTE PROCEDURE `+fnName+`()`)
	require.NoError(t, err)

	md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)
	require.NotEmpty(t, md.Triggers, "Triggers should not be empty")

	var found *metadata.Trigger
	for _, tr := range md.Triggers {
		if tr.Name == trigName {
			found = tr
			break
		}
	}
	require.NotNil(t, found, "trigger %q not found in Triggers", trigName)
	require.Equal(t, "AFTER", found.Timing)
	require.Contains(t, found.Events, "INSERT")
	require.Contains(t, found.Events, "UPDATE")
	require.NotNil(t, found.Enabled)
	require.True(t, *found.Enabled)
	require.Contains(t, found.Definition, "CREATE TRIGGER")
}

// TestPostgres_ViewInsteadOfTrigger verifies that an INSTEAD OF trigger on a
// view is returned by the per-table inspect path (Grip.TableMetadata), matching
// the behavior of source-wide inspect.
func TestPostgres_ViewInsteadOfTrigger(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	baseTbl := stringz.UniqTableName("viot_base")
	viewName := stringz.UniqTableName("viot_view")
	fnName := viewName + "_fn"
	trigName := viewName + "_trig"

	// Register base-table cleanup FIRST (LIFO: view + trigger cleaned up first).
	_, err := db.ExecContext(th.Context, `CREATE TABLE `+baseTbl+` (id INT)`)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(baseTbl)) })

	_, err = db.ExecContext(th.Context,
		`CREATE VIEW `+viewName+` AS SELECT id FROM `+baseTbl)
	require.NoError(t, err)
	// Register view cleanup SECOND (LIFO → runs before base-table cleanup).
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, `DROP VIEW IF EXISTS `+viewName)
	})

	_, err = db.ExecContext(th.Context,
		`CREATE FUNCTION `+fnName+`() RETURNS trigger LANGUAGE plpgsql AS $$`+
			` BEGIN RETURN NEW; END; $$`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, `DROP FUNCTION IF EXISTS `+fnName+`()`)
	})

	_, err = db.ExecContext(th.Context,
		`CREATE TRIGGER `+trigName+` INSTEAD OF INSERT ON `+viewName+
			` FOR EACH ROW EXECUTE PROCEDURE `+fnName+`()`)
	require.NoError(t, err)
	// Dropping the view removes its triggers; no separate trigger DROP needed.

	md, err := th.Open(src).TableMetadata(th.Context, viewName, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, sqlz.TableTypeView, md.TableType)
	require.NotEmpty(t, md.Triggers, "INSTEAD OF trigger must appear in per-table view inspect")

	var found *metadata.Trigger
	for _, tr := range md.Triggers {
		if tr.Name == trigName {
			found = tr
			break
		}
	}
	require.NotNil(t, found, "trigger %q not found in view Triggers", trigName)
	require.Equal(t, "INSTEAD OF", found.Timing)
	require.Contains(t, found.Events, "INSERT")
}

// TestPostgres_Matview verifies that materialized views (which live only in
// pg_catalog, not information_schema) are surfaced by sq inspect via both the
// per-table and source-wide metadata paths, with real columns, view
// definition, row count, and indexes.
func TestPostgres_Matview(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("mv_base")
	mv := stringz.UniqTableName("mv_view")
	ix := stringz.UniqTableName("mv_idx")

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE `+tbl+` (id INT, label TEXT, code VARCHAR(16), rating public.mpaa_rating,
			year public.year)`)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context,
		`INSERT INTO `+tbl+` (id, label) VALUES (1, 'alpha'), (2, 'beta'), (3, 'gamma')`)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context,
		`CREATE MATERIALIZED VIEW `+mv+` AS SELECT id, label, code, rating, year FROM `+tbl+` WHERE id > 0`)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context,
		`CREATE INDEX `+ix+` ON `+mv+` (id)`)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, `DROP MATERIALIZED VIEW IF EXISTS `+mv)
		th.DropTable(src, tablefq.New(tbl))
	})

	// Per-table path.
	mvMd, err := th.Open(src).TableMetadata(th.Context, mv, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, sqlz.TableTypeMaterializedView, mvMd.TableType,
		"TableType should be materialized_view")
	require.Equal(t, "MATERIALIZED VIEW", mvMd.DBTableType)
	require.NotEmpty(t, mvMd.Columns, "matview columns must be populated")
	require.NotNil(t, mvMd.Column("id"))
	require.NotNil(t, mvMd.Column("label"))
	require.NotEmpty(t, mvMd.ViewDefinition, "ViewDefinition should not be empty")
	require.Contains(t, mvMd.ViewDefinition, "label",
		"ViewDefinition should contain a recognizable column fragment")
	require.NotNil(t, pgIndexByName(mvMd.Indexes, ix),
		"index %q should appear in matview indexes", ix)
	require.Equal(t, new(int64(3)), mvMd.RowCount, "RowCount should match inserted rows")
	requirePgMatviewTypeFields(t, mvMd)

	// Source-wide path.
	srcMd, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)

	var mvFromSrc *metadata.Table
	for _, tm := range srcMd.Tables {
		if tm.Name == mv {
			mvFromSrc = tm
			break
		}
	}
	require.NotNil(t, mvFromSrc, "matview %q should be present in SourceMetadata", mv)
	require.Equal(t, sqlz.TableTypeMaterializedView, mvFromSrc.TableType)
	require.NotEmpty(t, mvFromSrc.Columns, "matview columns must be populated in source-wide path")
	require.NotNil(t, pgIndexByName(mvFromSrc.Indexes, ix),
		"index %q should be attached in source-wide path", ix)
	requirePgMatviewTypeFields(t, mvFromSrc)
}

// requirePgMatviewTypeFields checks the type fields of the columns of
// TestPostgres_Matview's matview, which come from pg_attribute rather than
// information_schema, but follow the same rules (#1365).
func requirePgMatviewTypeFields(t *testing.T, mv *metadata.Table) {
	t.Helper()
	l := int64(16)
	want := map[string]metadata.Column{
		"id":    {BaseType: "integer", ColumnType: "integer", Kind: kind.Int},
		"label": {BaseType: "text", ColumnType: "text", Kind: kind.Text},
		"code": {
			BaseType: "character varying", ColumnType: "character varying(16)",
			TypeParams: &sqlz.TypeParams{Length: &l}, Kind: kind.Text,
		},
		"rating": {BaseType: "mpaa_rating", TypeSchema: "public", ColumnType: "public.mpaa_rating", Kind: kind.Unknown},
		"year": {
			BaseType: "year", TypeSchema: "public", ColumnType: "public.year",
			UnderlyingType: &sqlz.TypeInfo{BaseType: "integer", ColumnType: "integer"}, Kind: kind.Int,
		},
	}
	require.Len(t, mv.Columns, len(want))
	for _, col := range mv.Columns {
		w, ok := want[col.Name]
		require.True(t, ok, col.Name)
		require.Equal(t, w.BaseType, col.BaseType, col.Name)
		require.Equal(t, w.TypeSchema, col.TypeSchema, col.Name)
		require.Equal(t, w.ColumnType, col.ColumnType, col.Name)
		require.Equal(t, w.TypeParams, col.TypeParams, col.Name)
		require.Equal(t, w.UnderlyingType, col.UnderlyingType, col.Name)
		require.Equal(t, w.Kind, col.Kind, col.Name)
	}
}

// TestPostgres_EmptySearchPath_Restored checks that the settings the column
// queries run with (an empty search_path, and pg_dump's date and interval
// styles) stay in their transaction: the session's settings are the same
// afterward, whether the transaction commits, rolls back or panics. It runs
// on one connection, so the check is on the same session, which uses
// nondefault date and interval styles.
func TestPostgres_EmptySearchPath_Restored(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	db := th.OpenDB(th.Source(sakila.Pg))
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() {
		// Close waits for an open transaction, which a failed check below can
		// leave, so don't let it hang the test run. The session's styles
		// needn't be reset: the pool is this test's, and closes with it.
		done := make(chan struct{})
		go func() {
			_ = conn.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("closing the connection blocked: a transaction is still open")
		}
	})
	_, err = conn.ExecContext(th.Context, "SET DateStyle = 'German'; SET IntervalStyle = 'sql_standard'")
	require.NoError(t, err)

	// settings returns the session's search_path, DateStyle, IntervalStyle
	// and application_name. The callbacks that fail set application_name
	// with a plain SET, which a commit keeps and a rollback undoes.
	settings := func(q sqlz.Queryer) ([4]string, error) {
		var s [4]string
		err := q.QueryRowContext(th.Context, "SELECT current_setting('search_path'), "+
			"current_setting('DateStyle'), current_setting('IntervalStyle'), "+
			"current_setting('application_name')").Scan(&s[0], &s[1], &s[2], &s[3])
		return s, err
	}
	const setAppName = "SET application_name = 'sq_test_in_tx'"
	searchPath := func(q sqlz.Queryer) (string, error) {
		s, err := settings(q)
		return s[0], err
	}
	before, err := settings(conn)
	require.NoError(t, err)
	require.NotEmpty(t, before[0])
	require.Equal(t, [4]string{before[0], "German, DMY", "sql_standard", before[3]}, before)
	require.NotEqual(t, "sq_test_in_tx", before[3])

	// The values are read in the transaction, and checked after it ends: a
	// failed require in it would leave the transaction open.
	var inTx, enum, builtin, date, interval string
	err = postgres.WithEmptySearchPath(th.Context, conn, func(tx *sql.Tx) error {
		var err error
		if inTx, err = searchPath(tx); err != nil {
			return err
		}
		return tx.QueryRowContext(th.Context,
			"SELECT format_type('public.mpaa_rating'::regtype, -1), format_type('int4'::regtype, -1), "+
				"'2024-02-07'::date::text, '7.123 seconds'::interval::text").
			Scan(&enum, &builtin, &date, &interval)
	})
	require.NoError(t, err)
	require.Empty(t, inTx)
	// A type outside pg_catalog is schema-qualified, and a built-in type
	// isn't.
	require.Equal(t, "public.mpaa_rating", enum)
	require.Equal(t, "integer", builtin)
	// Dates and intervals print in pg_dump's styles, not the session's.
	require.Equal(t, "2024-02-07", date)
	require.Equal(t, "00:00:07.123", interval)
	after, err := settings(conn)
	require.NoError(t, err)
	require.Equal(t, before, after)

	wantErr := errz.New("fail inside the transaction")
	err = postgres.WithEmptySearchPath(th.Context, conn, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(th.Context, setAppName); err != nil {
			return err
		}
		return wantErr
	})
	require.ErrorIs(t, err, wantErr)
	after, err = settings(conn)
	require.NoError(t, err)
	require.Equal(t, before, after)

	// A panic in fn rolls the transaction back too. If the transaction were
	// left open, the next query would run in it and see its settings; if it
	// were committed, application_name would keep its new value.
	func() {
		defer func() { require.Equal(t, "panic inside the transaction", recover()) }()
		_ = postgres.WithEmptySearchPath(th.Context, conn, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(th.Context, setAppName); err != nil {
				return err
			}
			panic("panic inside the transaction")
		})
	}()
	after, err = settings(conn)
	require.NoError(t, err)
	require.Equal(t, before, after)
}
