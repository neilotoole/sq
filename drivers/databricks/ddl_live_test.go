package databricks_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/testh"
)

// execAll executes each of stmts on db.
func execAll(t *testing.T, ctx context.Context, db sqlz.DB, stmts ...string) {
	t.Helper()
	for _, stmt := range stmts {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, dbxfixture.Redact(err), stmt)
	}
}

// countRows returns the row count of tbl, from a direct count(*).
func countRows(t *testing.T, ctx context.Context, db sqlz.DB, tbl string) int64 {
	t.Helper()
	var n int64
	err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+stringz.BacktickQuote(tbl)).Scan(&n)
	require.NoError(t, dbxfixture.Redact(err))
	return n
}

// liveDDL returns the scratch grip's test helper, SQL driver, grip and DB.
func liveDDL(t *testing.T) (*testh.Helper, driver.SQLDriver, driver.Grip, sqlz.DB) {
	t.Helper()
	th, grip, db := scratchGrip(t)
	return th, grip.SQLDriver(), grip, db
}

// TestLive_CreateTable checks that CreateTable creates a column of each
// kind with the D15 type, which reads back as the kind below. Kinds without
// a native type (time, UUID, null, unknown) read back as text.
func TestLive_CreateTable(t *testing.T) {
	th, drvr, grip, db := liveDDL(t)
	ctx := th.Context

	cols := []struct {
		name     string
		knd      kind.Kind
		dbType   string
		readKind kind.Kind
	}{
		{"c_text", kind.Text, "STRING", kind.Text},
		{"c_int", kind.Int, "BIGINT", kind.Int},
		{"c_float", kind.Float, "DOUBLE", kind.Float},
		{"c_decimal", kind.Decimal, "DECIMAL", kind.Decimal},
		{"c_bool", kind.Bool, "BOOLEAN", kind.Bool},
		{"c_datetime", kind.Datetime, "TIMESTAMP_NTZ", kind.Datetime},
		{"c_date", kind.Date, "DATE", kind.Date},
		{"c_time", kind.Time, "TIME", kind.Time},
		{"c_bytes", kind.Bytes, "BINARY", kind.Bytes},
		{"c_uuid", kind.UUID, "STRING", kind.Text},
		{"c_null", kind.Null, "STRING", kind.Text},
		{"c_unknown", kind.Unknown, "STRING", kind.Text},
	}

	tblDef := &schema.Table{Name: "all_kinds", PKColName: "c_int"}
	for _, c := range cols {
		tblDef.Cols = append(tblDef.Cols, &schema.Column{
			Table: tblDef, Name: c.name, Kind: c.knd, NotNull: c.knd == kind.Int, HasDefault: true,
		})
	}
	require.NoError(t, dbxfixture.Redact(drvr.CreateTable(ctx, db, tblDef)))

	colTypes, err := drvr.TableColumnTypes(ctx, db, tblDef.Name, nil)
	require.NoError(t, dbxfixture.Redact(err))
	recMeta, _, err := drvr.RecordMeta(ctx, colTypes, nil)
	require.NoError(t, err)
	require.Len(t, recMeta, len(cols))
	for i, c := range cols {
		require.Equal(t, c.name, recMeta[i].Name())
		require.Equal(t, c.dbType, colTypes[i].DatabaseTypeName(), c.name)
		require.Equal(t, c.readKind, recMeta[i].Kind(), c.name)
	}

	md, err := grip.TableMetadata(ctx, tblDef.Name, driver.MetadataOpts{})
	require.NoError(t, dbxfixture.Redact(err))
	pk := md.PKCols()
	require.Len(t, pk, 1)
	require.Equal(t, "c_int", pk[0].Name)
	require.False(t, md.Column("c_int").Nullable)
	require.True(t, md.Column("c_text").Nullable)

	// No column defaults and no column mapping (D16, D21).
	props := showTblProperties(t, ctx, db, tblDef.Name)
	require.NotContains(t, props, "delta.columnMapping.mode")
	require.NotContains(t, props, "delta.feature.allowColumnDefaults")
}

// showTblProperties returns the table properties of tbl.
func showTblProperties(t *testing.T, ctx context.Context, db sqlz.DB, tbl string) map[string]string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "SHOW TBLPROPERTIES "+stringz.BacktickQuote(tbl))
	require.NoError(t, dbxfixture.Redact(err))
	defer func() { _ = rows.Close() }()
	props := map[string]string{}
	for rows.Next() {
		var k, v string
		require.NoError(t, rows.Scan(&k, &v))
		props[k] = v
	}
	require.NoError(t, rows.Err())
	return props
}

// cancelOnInsertDB is a sqlz.DB that cancels its context, and then executes
// the statement with the canceled context, for an INSERT statement. So the
// INSERT fails.
type cancelOnInsertDB struct {
	sqlz.DB
	cancel context.CancelFunc
}

func (db *cancelOnInsertDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.HasPrefix(query, "INSERT") {
		db.cancel()
	}
	return db.DB.ExecContext(ctx, query, args...)
}

// TestLive_CopyTable checks CopyTable with and without data, and that a
// failed copy drops the destination it created, and only that.
func TestLive_CopyTable(t *testing.T) {
	th, drvr, _, db := liveDDL(t)
	ctx := th.Context
	execAll(t, ctx, db,
		"CREATE TABLE src (id BIGINT NOT NULL, name STRING) COMMENT 'src table'",
		"INSERT INTO src VALUES (1, 'a'), (2, 'b'), (3, NULL)",
		"CREATE VIEW src_view AS SELECT * FROM src",
		"CREATE TABLE existing (x INT)",
		"INSERT INTO existing VALUES (42)",
	)

	t.Run("data", func(t *testing.T) {
		n, err := drvr.CopyTable(ctx, db, tablefq.New("src"), tablefq.New("copy_data"), true)
		require.NoError(t, dbxfixture.Redact(err))
		require.Equal(t, int64(3), n)
		require.Equal(t, int64(3), countRows(t, ctx, db, "copy_data"))
	})

	t.Run("no_data", func(t *testing.T) {
		n, err := drvr.CopyTable(ctx, db, tablefq.New("src"), tablefq.New("copy_empty"), false)
		require.NoError(t, dbxfixture.Redact(err))
		require.Zero(t, n)
		require.Zero(t, countRows(t, ctx, db, "copy_empty"))
	})

	t.Run("insert_fails", func(t *testing.T) {
		insertCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		failDB := &cancelOnInsertDB{DB: db, cancel: cancel}
		_, err := drvr.CopyTable(insertCtx, failDB, tablefq.New("src"), tablefq.New("copy_fail"), true)
		require.ErrorIs(t, err, context.Canceled)
		ok, err := drvr.TableExists(ctx, db, "copy_fail")
		require.NoError(t, dbxfixture.Redact(err))
		require.False(t, ok, "the failed copy's destination is dropped")
	})

	t.Run("insert_fails_identity", func(t *testing.T) {
		// CREATE TABLE LIKE copies the GENERATED ALWAYS AS IDENTITY column,
		// into which INSERT ... SELECT * can't write, so the server fails
		// the INSERT.
		execAll(t, ctx, db,
			"CREATE TABLE src_ident (id BIGINT GENERATED ALWAYS AS IDENTITY, name STRING)",
			"INSERT INTO src_ident (name) VALUES ('a'), ('b')",
		)
		_, err := drvr.CopyTable(ctx, db, tablefq.New("src_ident"), tablefq.New("copy_ident"), true)
		require.Error(t, err)
		require.Contains(t, dbxfixture.Redact(err).Error(), "DELTA_IDENTITY_COLUMNS_EXPLICIT_INSERT_NOT_SUPPORTED")
		ok, err := drvr.TableExists(ctx, db, "copy_ident")
		require.NoError(t, dbxfixture.Redact(err))
		require.False(t, ok, "the failed copy's destination is dropped")
	})

	t.Run("create_fails_view", func(t *testing.T) {
		// CREATE TABLE LIKE doesn't accept a view as its source.
		_, err := drvr.CopyTable(ctx, db, tablefq.New("src_view"), tablefq.New("copy_view"), true)
		require.Error(t, err)
		ok, err := drvr.TableExists(ctx, db, "copy_view")
		require.NoError(t, dbxfixture.Redact(err))
		require.False(t, ok)
	})

	t.Run("create_fails_exists", func(t *testing.T) {
		// The destination exists, so CREATE TABLE fails: CopyTable didn't
		// create it, and mustn't drop it.
		_, err := drvr.CopyTable(ctx, db, tablefq.New("src"), tablefq.New("existing"), true)
		require.Error(t, err)
		require.Equal(t, int64(1), countRows(t, ctx, db, "existing"))
	})
}

// TestLive_Truncate checks that Truncate empties the table, verified by a
// direct count(*), and that it reports the count as unsupported.
func TestLive_Truncate(t *testing.T) {
	th, drvr, grip, db := liveDDL(t)
	ctx := th.Context
	execAll(t, ctx, db,
		"CREATE TABLE trunc (x INT)",
		"INSERT INTO trunc VALUES (1), (2), (3)",
	)
	require.Equal(t, int64(3), countRows(t, ctx, db, "trunc"))

	affected, err := drvr.Truncate(ctx, grip.Source(), "trunc", true)
	require.NoError(t, dbxfixture.Redact(err))
	require.Equal(t, dialect.RowsAffectedUnsupported, affected)
	require.Zero(t, countRows(t, ctx, db, "trunc"))
}

// TestLive_SchemaCreateDrop checks CreateSchema, and that DropSchema drops
// a schema that holds a table.
func TestLive_SchemaCreateDrop(t *testing.T) {
	th, drvr, _, db := liveDDL(t)
	ctx := th.Context
	name := stringz.UniqTableName("sq_schema")
	t.Cleanup(func() {
		_, err := db.ExecContext(context.WithoutCancel(ctx), "DROP SCHEMA IF EXISTS "+stringz.BacktickQuote(name)+" CASCADE")
		require.NoError(t, dbxfixture.Redact(err))
	})

	require.NoError(t, dbxfixture.Redact(drvr.CreateSchema(ctx, db, name)))
	ok, err := drvr.SchemaExists(ctx, db, name)
	require.NoError(t, dbxfixture.Redact(err))
	require.True(t, ok)

	execAll(t, ctx, db, "CREATE TABLE "+stringz.BacktickQuote(name)+".t (x INT)")

	require.NoError(t, dbxfixture.Redact(drvr.DropSchema(ctx, db, name)))
	ok, err = drvr.SchemaExists(ctx, db, name)
	require.NoError(t, dbxfixture.Redact(err))
	require.False(t, ok)
}

// TestLive_AlterTable checks rename table, add column and drop table, and
// that rename column returns the server's error on a table sq created,
// which doesn't have column mapping (D16).
func TestLive_AlterTable(t *testing.T) {
	th, drvr, _, db := liveDDL(t)
	ctx := th.Context

	tblDef := schema.NewTable("alt", []string{"a", "b"}, []kind.Kind{kind.Int, kind.Text})
	require.NoError(t, dbxfixture.Redact(drvr.CreateTable(ctx, db, tblDef)))

	require.NoError(t, dbxfixture.Redact(drvr.AlterTableRename(ctx, db, "alt", "alt2")))
	ok, err := drvr.TableExists(ctx, db, "alt")
	require.NoError(t, dbxfixture.Redact(err))
	require.False(t, ok)
	ok, err = drvr.TableExists(ctx, db, "alt2")
	require.NoError(t, dbxfixture.Redact(err))
	require.True(t, ok)

	require.NoError(t, dbxfixture.Redact(drvr.AlterTableAddColumn(ctx, db, "alt2", "c", kind.Float)))
	colTypes, err := drvr.TableColumnTypes(ctx, db, "alt2", nil)
	require.NoError(t, dbxfixture.Redact(err))
	require.Len(t, colTypes, 3)
	require.Equal(t, "c", colTypes[2].Name())
	require.Equal(t, "DOUBLE", colTypes[2].DatabaseTypeName())

	err = drvr.AlterTableRenameColumn(ctx, db, "alt2", "a", "a2")
	require.Error(t, err)
	require.Contains(t, dbxfixture.Redact(err).Error(), "DELTA_UNSUPPORTED_RENAME_COLUMN")

	require.NoError(t, dbxfixture.Redact(drvr.DropTable(ctx, db, tablefq.New("alt2"), false)))
	ok, err = drvr.TableExists(ctx, db, "alt2")
	require.NoError(t, dbxfixture.Redact(err))
	require.False(t, ok)
	require.NoError(t, dbxfixture.Redact(drvr.DropTable(ctx, db, tablefq.New("alt2"), true)))
	err = drvr.DropTable(ctx, db, tablefq.New("alt2"), false)
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", dbxfixture.Redact(err))
}

// TestLive_BatchSize checks that a 25,001-row, 4-column insert through the
// driver's batch inserter writes every row, and that the batch size is the
// probed 10,000 placeholders.
func TestLive_BatchSize(t *testing.T) {
	th, grip, db := scratchGrip(t)
	drvr := grip.SQLDriver()
	require.Equal(t, 10000, drvr.Dialect().MaxBatchValues)

	execAll(t, th.Context, db, "CREATE TABLE bs (id BIGINT, a STRING, b DECIMAL(10,2), c BOOLEAN)")
	conn, err := db.(*sql.DB).Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	const numRows = 25001
	bi, err := drvr.NewBatchInsert(th.Context, "batch size", conn, conn, grip.Source(), "bs",
		[]string{"id", "a", "b", "c"})
	require.NoError(t, dbxfixture.Redact(err))
	for i := range numRows {
		rec := []any{int64(i), "row", "1.50", i%2 == 0}
		require.NoError(t, bi.Munge(rec))
		bi.RecordCh <- rec
	}
	close(bi.RecordCh)
	require.NoError(t, dbxfixture.Redact(<-bi.ErrCh))
	require.Equal(t, int64(numRows), bi.Written())
	require.Equal(t, int64(numRows), countRows(t, th.Context, db, "bs"))
}

// TestLive_BatchParamBytes checks that an insert whose values exceed the
// server's cap on a statement's combined parameter size, if sent as one
// count-based batch (10,000 rows of 1 KB), is split by size and writes
// every row.
func TestLive_BatchParamBytes(t *testing.T) {
	th, grip, db := scratchGrip(t)
	drvr := grip.SQLDriver()

	execAll(t, th.Context, db, "CREATE TABLE pb (s STRING)")
	conn, err := db.(*sql.DB).Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	const numRows = 10000
	val := strings.Repeat("x", 1024)
	bi, err := drvr.NewBatchInsert(th.Context, "param bytes", conn, conn, grip.Source(), "pb", []string{"s"})
	require.NoError(t, dbxfixture.Redact(err))
	for range numRows {
		rec := []any{val}
		require.NoError(t, bi.Munge(rec))
		bi.RecordCh <- rec
	}
	close(bi.RecordCh)
	require.NoError(t, dbxfixture.Redact(<-bi.ErrCh))
	require.Equal(t, int64(numRows), bi.Written())
	require.Equal(t, int64(numRows), countRows(t, th.Context, db, "pb"))
}

// TestLive_BatchParamBytesOversizeRow checks that a row whose own value
// exceeds the server's cap on a statement's parameter size fails before
// submission, with an error that doesn't hold the value, and writes
// nothing.
func TestLive_BatchParamBytesOversizeRow(t *testing.T) {
	th, grip, db := scratchGrip(t)
	drvr := grip.SQLDriver()

	execAll(t, th.Context, db, "CREATE TABLE pbo (s STRING)")
	conn, err := db.(*sql.DB).Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	const marker = "OVERSIZE_MARKER"
	val := marker + strings.Repeat("x", 2<<20)
	bi, err := drvr.NewBatchInsert(th.Context, "oversize", conn, conn, grip.Source(), "pbo", []string{"s"})
	require.NoError(t, dbxfixture.Redact(err))
	rec := []any{val}
	require.NoError(t, bi.Munge(rec))
	bi.RecordCh <- rec
	close(bi.RecordCh)

	err = <-bi.ErrCh
	require.Error(t, err)
	require.Equal(t, "row 1 exceeds the server's parameter size limit", err.Error())
	require.NotContains(t, err.Error(), marker)
	require.Zero(t, bi.Written())
	require.Zero(t, bi.Unconfirmed())
	require.Zero(t, countRows(t, th.Context, db, "pbo"))
}
