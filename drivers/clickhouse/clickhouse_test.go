// Package clickhouse_test contains external tests for the ClickHouse driver.
//
// This file (clickhouse_test.go) contains the main driver integration tests,
// including dialect configuration tests and DDL operation tests. Tests that
// require a live ClickHouse instance use tu.SkipShort to skip in short mode.
//
// Test categories:
//   - Dialect tests: Verify SQL dialect configuration (placeholders, quoting)
//   - DDL tests: Verify table creation, column types, copying
//   - Smoke test: Basic connectivity verification
package clickhouse_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/clickhouse"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDialectPlaceholders verifies that the ClickHouse dialect uses positional
// ? placeholders (like MySQL) rather than numbered placeholders (like PostgreSQL's
// $1, $2). This is a unit test that doesn't require a live database.
func TestDialectPlaceholders(t *testing.T) {
	p := &clickhouse.Provider{}
	drvr, err := p.DriverFor(clickhouse.Type)
	require.NoError(t, err)
	sqlDrvr := drvr.(driver.SQLDriver)
	dlct := sqlDrvr.Dialect()

	// ClickHouse should use ? placeholders
	// Test single column, single row
	require.Equal(t, "(?)", dlct.Placeholders(1, 1))

	// Test multiple columns, single row
	require.Equal(t, "(?, ?, ?)", dlct.Placeholders(3, 1))

	// Test single column, multiple rows
	require.Equal(t, "(?), (?), (?)", dlct.Placeholders(1, 3))

	// Test multiple columns, multiple rows
	require.Equal(t, "(?, ?), (?, ?)", dlct.Placeholders(2, 2))
}

// TestDialectEnquote verifies that the ClickHouse dialect uses backtick quoting
// for identifiers (like MySQL) rather than double quotes (like PostgreSQL).
// Example: table_name becomes `table_name`.
//
// This is a unit test that doesn't require a live database.
func TestDialectEnquote(t *testing.T) {
	p := &clickhouse.Provider{}
	drvr, err := p.DriverFor(clickhouse.Type)
	require.NoError(t, err)
	sqlDrvr := drvr.(driver.SQLDriver)
	dlct := sqlDrvr.Dialect()

	testCases := []struct {
		input string
		want  string
	}{
		{"simple", "`simple`"},
		{"table_name", "`table_name`"},
		{"column", "`column`"},
		{"CamelCase", "`CamelCase`"},
		{"with space", "`with space`"},
		{"a`b", "`a``b`"},
		// ClickHouse reads backslash escapes inside a quoted identifier, so a
		// literal backslash must be doubled. See issue #1487.
		{`path\name`, "`path\\\\name`"},
		{`c\\d`, "`c\\\\\\\\d`"},
		// A trailing backslash must not escape the closing backtick.
		{`a\`, "`a\\\\`"},
		{"a\\`b", "`a\\\\``b`"},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			got := dlct.Enquote(tc.input)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestQuotedIdentifierBackslash verifies that a table and column whose names
// contain a backslash round-trip through SLQ. The SLQ quoted selector decodes
// `\\` to one backslash, and the ClickHouse dialect must then double it again,
// because ClickHouse reads backslash escapes inside a backtick-quoted
// identifier: unescaped, `path\name` would name "path<newline>ame". See issue
// #1487.
func TestQuotedIdentifierBackslash(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
	enquote := drvr.Dialect().Enquote

	tblName := stringz.UniqTableName(t.Name()) + `_path\name`
	colName := `col\name`
	tblDef := schema.NewTable(tblName, []string{colName}, []kind.Kind{kind.Int})
	require.NoError(t, drvr.CreateTable(th.Context, db, tblDef))
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

	_ = th.ExecSQL(src, "INSERT INTO "+enquote(tblName)+" VALUES (7)")

	query := src.Handle + "." + stringz.EncodeStringLiteral(tblName) +
		" | ." + stringz.EncodeStringLiteral(colName)
	sink, err := th.QuerySLQ(query, nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Equal(t, colName, sink.RecMeta[0].Name())
	require.EqualValues(t, 7, stringz.Val(sink.Recs[0][0]))
}

// TestSmoke is a basic smoke test for ClickHouse connectivity. It verifies
// that the driver can connect to ClickHouse and execute a simple query.
//
// This test requires a live ClickHouse instance and is skipped in short mode.
// It queries the ClickHouse version using SELECT version() to verify the
// connection works end-to-end.
func TestSmoke(t *testing.T) {
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.CH)

	// Query ClickHouse version to verify connectivity
	sink, err := th.QuerySQL(src, nil, "SELECT version()")
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	t.Logf("ClickHouse version: %v", sink.Recs[0][0])
}

// TestStableRead_StoredOrder verifies, against ClickHouse, the columns that the
// dialect's StableRead.StoredOrder returns for a table's engine: a table of each
// engine has them, and ordered by them, its rows come back in the order the
// table stores them, part by part (sq#1598).
//
// Each table gets twelve rows, each in its own part, in order of id. The name
// of the tenth part sorts as text before that of the second, so the rows
// wouldn't come back in this order if ordered by part name. If ClickHouse
// merges parts during the test, a merged part holds its rows in the same
// order.
func TestStableRead_StoredOrder(t *testing.T) {
	tu.SkipShort(t, true)

	engines := map[string]string{
		"MergeTree":                    "MergeTree ORDER BY tuple()",
		"ReplacingMergeTree":           "ReplacingMergeTree ORDER BY id",
		"SummingMergeTree":             "SummingMergeTree ORDER BY id",
		"AggregatingMergeTree":         "AggregatingMergeTree ORDER BY id",
		"CollapsingMergeTree":          "CollapsingMergeTree(sign) ORDER BY id",
		"VersionedCollapsingMergeTree": "VersionedCollapsingMergeTree(sign, ver) ORDER BY id",
	}

	th, src, drvr, _, _ := testh.NewWith(t, sakila.CH)
	storedOrder := drvr.Dialect().StableRead.StoredOrder
	require.NotNil(t, storedOrder)

	for engine, engineClause := range engines {
		t.Run(engine, func(t *testing.T) {
			cols := storedOrder(engine)
			require.NotEmpty(t, cols)

			tbl := stringz.UniqTableName("sq1598_stored")
			th.ExecSQL(src, "CREATE TABLE `"+tbl+"` (id UInt32, sign Int8, ver UInt8) ENGINE = "+engineClause)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

			const rows = 12
			want := make([]int64, rows)
			for i := range rows {
				want[i] = int64(i + 1)
				th.ExecSQL(src, fmt.Sprintf("INSERT INTO `%s` VALUES (%d, 1, 1)", tbl, i+1))
			}

			sink, err := th.QuerySQL(src, nil, "SELECT id FROM `"+tbl+"` ORDER BY "+strings.Join(cols, ", "))
			require.NoError(t, err)
			got := make([]int64, len(sink.Recs))
			for i, rec := range sink.Recs {
				got[i] = rec[0].(int64)
			}
			require.Equal(t, want, got)
		})
	}
}

// TestDriver_CreateTable tests the CreateTable DDL operation. It verifies that:
//
//  1. Tables can be created with the specified columns and types
//  2. The table uses MergeTree engine (ClickHouse requirement)
//  3. Data can be inserted and queried back from the created table
//
// This test requires a live ClickHouse instance and is skipped in short mode.
// The created table is automatically cleaned up after the test.
func TestDriver_CreateTable(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)

	tblName := stringz.UniqTableName(t.Name())
	colNames := []string{"col_id", "col_name", "col_value"}
	colKinds := []kind.Kind{kind.Int, kind.Text, kind.Float}

	tblDef := schema.NewTable(tblName, colNames, colKinds)

	err := drvr.CreateTable(th.Context, db, tblDef)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

	// Insert a row
	insertStmt := "INSERT INTO " + stringz.BacktickQuote(tblName) + " (col_id, col_name, col_value) VALUES (?, ?, ?)"
	_ = th.ExecSQL(src, insertStmt, 1, "test", 3.14)
	// Note: ClickHouse driver may return 0 for affected rows on INSERT

	// Query back
	sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+stringz.BacktickQuote(tblName))
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	require.Equal(t, len(colNames), len(sink.RecMeta))
}

// TestDriver_TableColumnTypes tests the TableColumnTypes method, which retrieves
// sql.ColumnType information for a table's columns without executing a full query.
//
// This is used by PrepareInsertStmt and other methods that need to know column
// types before inserting data. The test verifies that:
//
//  1. Column types can be retrieved for a newly created table
//  2. The number of columns matches the table definition
//  3. Column names are correctly reported
//
// This test requires a live ClickHouse instance and is skipped in short mode.
func TestDriver_TableColumnTypes(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)

	tblName := stringz.UniqTableName(t.Name())
	colNames, colKinds := fixt.ColNamePerKind(false, false, false)

	tblDef := schema.NewTable(tblName, colNames, colKinds)
	err := drvr.CreateTable(th.Context, db, tblDef)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

	colTypes, err := drvr.TableColumnTypes(th.Context, db, tblName, nil)
	require.NoError(t, err)
	require.Equal(t, len(colNames), len(colTypes))

	// Verify each column has correct name
	for i, colType := range colTypes {
		require.Equal(t, colNames[i], colType.Name())
	}
}

// TestDriver_AlterTableColumnKinds tests the AlterTableColumnKinds DDL
// operation, which changes the types of specified columns in an existing table.
//
// The test verifies that:
//
//  1. A column type can be changed from String to Int64
//  2. The system.columns table reflects the new type
//  3. Mismatched column/kind counts return an error
//
// This test requires a live ClickHouse instance and is skipped in short mode.
func TestDriver_AlterTableColumnKinds(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)

	tblName := stringz.UniqTableName(t.Name())
	colNames := []string{"id", "val"}
	colKinds := []kind.Kind{kind.Int, kind.Text}

	tblDef := schema.NewTable(tblName, colNames, colKinds)
	err := drvr.CreateTable(th.Context, db, tblDef)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

	// Change "val" from Text (String) to Int (Int64).
	err = drvr.AlterTableColumnKinds(th.Context, db, tblName,
		[]string{"val"}, []kind.Kind{kind.Int})
	require.NoError(t, err)

	// Verify the column type changed in system.columns.
	sink, err := th.QuerySQL(src, nil,
		"SELECT type FROM system.columns WHERE table = '"+tblName+"' AND name = 'val'")
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	require.Equal(t, "Nullable(Int64)", sink.Recs[0][0])

	// Verify mismatched column/kind counts return an error.
	err = drvr.AlterTableColumnKinds(th.Context, db, tblName,
		[]string{"val"}, []kind.Kind{kind.Int, kind.Text})
	require.Error(t, err)
	require.Contains(t, err.Error(), "mismatched count")
}

// TestDriver_PrepareUpdateStmt tests ClickHouse-specific mutation behavior
// for UPDATE operations. ClickHouse mutations (ALTER TABLE UPDATE) are
// asynchronous by default; the driver appends "SETTINGS mutations_sync = 1"
// to force synchronous execution. RowsAffected() is not supported for
// mutations, so the driver returns dialect.RowsAffectedUnsupported (-1).
//
// This test requires a live ClickHouse instance and is skipped in short mode.
// Each subtest copies sakila.TblActor (200 rows) to a disposable table.
func TestDriver_PrepareUpdateStmt(t *testing.T) {
	tu.SkipShort(t, true)

	t.Run("multi_row", func(t *testing.T) {
		// Update multiple rows: WHERE actor_id <= 5 matches 5 rows.
		// ClickHouse RowsAffected() returns 0 for mutations.
		th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
		tblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

		destCols := []string{"first_name", "last_name"}
		whereClause := "actor_id <= 5"
		wantFirst := "UpdatedFirst"
		wantLast := "UpdatedLast"
		args := []any{wantFirst, wantLast}

		stmtExecer, err := drvr.PrepareUpdateStmt(th.Context, db, tblName, destCols, whereClause)
		require.NoError(t, err)
		require.NoError(t, stmtExecer.Munge(args))

		affected, err := stmtExecer.Exec(th.Context, args...)
		require.NoError(t, err)
		require.Equal(t, dialect.RowsAffectedUnsupported, affected)
		require.NoError(t, stmtExecer.Close())

		// Verify all 5 matching rows were updated.
		sink, err := th.QuerySQL(src, nil,
			"SELECT "+stringz.BacktickQuote("actor_id")+", "+
				stringz.BacktickQuote("first_name")+", "+
				stringz.BacktickQuote("last_name")+
				" FROM "+stringz.BacktickQuote(tblName)+
				" WHERE actor_id <= 5 ORDER BY actor_id")
		require.NoError(t, err)
		require.Equal(t, 5, len(sink.Recs))
		for _, rec := range sink.Recs {
			require.Equal(t, wantFirst, stringz.Val(rec[1]))
			require.Equal(t, wantLast, stringz.Val(rec[2]))
		}

		// Verify rows outside the WHERE clause are unchanged.
		sink, err = th.QuerySQL(src, nil,
			"SELECT "+stringz.BacktickQuote("first_name")+
				" FROM "+stringz.BacktickQuote(tblName)+
				" WHERE actor_id = 6")
		require.NoError(t, err)
		require.Equal(t, 1, len(sink.Recs))
		require.NotEqual(t, wantFirst, stringz.Val(sink.Recs[0][0]))
	})

	t.Run("no_match", func(t *testing.T) {
		// WHERE matches no rows: actor_id = 999 does not exist
		// in the 200-row actor table. No error should be returned.
		th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
		tblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

		destCols := []string{"first_name"}
		whereClause := "actor_id = 999"
		args := []any{"ShouldNotAppear"}

		stmtExecer, err := drvr.PrepareUpdateStmt(th.Context, db, tblName, destCols, whereClause)
		require.NoError(t, err)
		require.NoError(t, stmtExecer.Munge(args))

		affected, err := stmtExecer.Exec(th.Context, args...)
		require.NoError(t, err)
		require.Equal(t, dialect.RowsAffectedUnsupported, affected)
		require.NoError(t, stmtExecer.Close())

		// Verify no rows were changed by spot-checking a few rows.
		sink, err := th.QuerySQL(src, nil,
			"SELECT "+stringz.BacktickQuote("first_name")+
				" FROM "+stringz.BacktickQuote(tblName)+
				" WHERE actor_id IN (1, 100, 200)")
		require.NoError(t, err)
		require.Equal(t, 3, len(sink.Recs))
		for _, rec := range sink.Recs {
			require.NotEqual(t, "ShouldNotAppear", stringz.Val(rec[0]))
		}
	})

	t.Run("update_all_rows", func(t *testing.T) {
		// Empty WHERE clause updates all rows. buildUpdateStmt
		// omits the WHERE clause entirely when where is "".
		// ClickHouse RowsAffected() returns 0 for mutations.
		th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
		tblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

		destCols := []string{"first_name"}
		wantFirst := "AllUpdated"
		args := []any{wantFirst}

		stmtExecer, err := drvr.PrepareUpdateStmt(th.Context, db, tblName, destCols, "")
		require.NoError(t, err)
		require.NoError(t, stmtExecer.Munge(args))

		affected, err := stmtExecer.Exec(th.Context, args...)
		require.NoError(t, err)
		require.Equal(t, dialect.RowsAffectedUnsupported, affected)
		require.NoError(t, stmtExecer.Close())

		// Verify all 200 rows have the new value.
		sink, err := th.QuerySQL(src, nil,
			"SELECT COUNT(*) FROM "+stringz.BacktickQuote(tblName)+
				" WHERE "+stringz.BacktickQuote("first_name")+" = '"+wantFirst+"'")
		require.NoError(t, err)
		require.Equal(t, 1, len(sink.Recs))
		require.Equal(t, int64(sakila.TblActorCount), stringz.Val(sink.Recs[0][0]))
	})

	t.Run("null_value", func(t *testing.T) {
		// Update a column to NULL. ClickHouse Nullable columns
		// should accept nil values via the mutation path.
		th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
		tblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

		// The source actor table has first_name as NOT NULL. CopyTable
		// correctly preserves that constraint. We need to ALTER the column
		// to Nullable for this test, since we want to verify NULL updates.
		alterQ := "ALTER TABLE " + stringz.BacktickQuote(tblName) +
			" MODIFY COLUMN " + stringz.BacktickQuote("first_name") +
			" Nullable(String)"
		_, err := db.ExecContext(th.Context, alterQ)
		require.NoError(t, err)

		destCols := []string{"first_name"}
		whereClause := "actor_id = 1"
		args := []any{nil}

		stmtExecer, err := drvr.PrepareUpdateStmt(th.Context, db, tblName, destCols, whereClause)
		require.NoError(t, err)
		require.NoError(t, stmtExecer.Munge(args))

		affected, err := stmtExecer.Exec(th.Context, args...)
		require.NoError(t, err)
		require.Equal(t, dialect.RowsAffectedUnsupported, affected)
		require.NoError(t, stmtExecer.Close())

		// Verify the column reads back as NULL.
		sink, err := th.QuerySQL(src, nil,
			"SELECT "+stringz.BacktickQuote("first_name")+
				" FROM "+stringz.BacktickQuote(tblName)+
				" WHERE actor_id = 1")
		require.NoError(t, err)
		require.Equal(t, 1, len(sink.Recs))
		require.Nil(t, stringz.Val(sink.Recs[0][0]))
	})
}

// TestDriver_CopyTable tests the CopyTable DDL operation, which creates a copy
// of an existing table with the same schema, optionally including data.
//
// The test verifies that:
//
//  1. A new table is created with the same column structure
//  2. When copyData is true, rows are copied to the destination table
//  3. The destination table is queryable after the copy
//
// Known limitation: ClickHouse's INSERT ... SELECT does not report affected row
// counts, so the returned count may be 0 even when rows are successfully copied.
// This is documented in the README's "Known Limitations" section.
//
// This test requires a live ClickHouse instance and is skipped in short mode.
func TestDriver_CopyTable(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)

	srcTblName := stringz.UniqTableName(t.Name() + "_src")
	destTblName := stringz.UniqTableName(t.Name() + "_dest")

	// Create source table with test data
	colNames := []string{"id", "name"}
	colKinds := []kind.Kind{kind.Int, kind.Text}
	tblDef := schema.NewTable(srcTblName, colNames, colKinds)

	err := drvr.CreateTable(th.Context, db, tblDef)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(srcTblName)) })

	// Insert test data
	insertStmt := "INSERT INTO " + stringz.BacktickQuote(srcTblName) + " (id, name) VALUES (?, ?)"
	_ = th.ExecSQL(src, insertStmt, 1, "Alice")
	// Note: ClickHouse driver may return 0 for affected rows on INSERT

	// Copy table with data
	_, err = drvr.CopyTable(th.Context, db, tablefq.New(srcTblName), tablefq.New(destTblName), true)
	require.NoError(t, err)
	// Note: ClickHouse driver may return 0 for copied rows count
	t.Cleanup(func() { th.DropTable(src, tablefq.New(destTblName)) })

	// Verify destination table has data
	sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+stringz.BacktickQuote(destTblName))
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
}

// TestDriver_CopyTable_TargetSchema is a regression test for
// https://github.com/neilotoole/sq/issues/652. CopyTable must create the
// destination table in toTable.Schema, not in the connection's current
// database. Previously CopyTable built the CREATE statement from the bare
// table name (dropping the schema), so the table was created in the current
// database even though the data-copy INSERT targeted <schema>.<table>: with
// copyData=true the INSERT then failed ("table doesn't exist"), and with
// copyData=false the table was silently created in the wrong database.
func TestDriver_CopyTable_TargetSchema(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
	ctx := th.Context

	otherSchema := "test_schema_" + stringz.Uniq8()
	require.NoError(t, drvr.CreateSchema(ctx, db, otherSchema))
	t.Cleanup(func() { assert.NoError(t, drvr.DropSchema(ctx, db, otherSchema)) })

	tblName := stringz.UniqTableName("actor_652")
	// Defensively drop tblName from the current database too. If the #652 fix
	// regresses (or the test fails before its assertions), CopyTable could
	// create the table in the current database, where DropSchema(otherSchema)
	// would not reap it; this avoids leaking an orphan table into sakila.
	t.Cleanup(func() { assert.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tblName), true)) })

	_, err := drvr.CopyTable(ctx, db, tablefq.New(sakila.TblActor),
		tablefq.T{Schema: otherSchema, Table: tblName}, true)
	require.NoError(t, err)

	// The table must be created in otherSchema, not the current database.
	var inOther, inCurrent int
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT count(*) FROM system.tables WHERE database = ? AND name = ?",
		otherSchema, tblName).Scan(&inOther))
	require.Equal(t, 1, inOther,
		"table should be created in target schema %q, not the current database", otherSchema)

	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT count(*) FROM system.tables WHERE database = currentDatabase() AND name = ?",
		tblName).Scan(&inCurrent))
	require.Equal(t, 0, inCurrent, "table must not be created in the current database")

	// The copied data must be queryable in the target schema.
	sink, err := th.QuerySQL(src, nil,
		"SELECT * FROM "+stringz.BacktickQuote(otherSchema)+"."+stringz.BacktickQuote(tblName))
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(sink.Recs))
}

// TestCreateTable_PKColName_SortingKey verifies that CreateTable honors
// schema.Table.PKColName as the MergeTree sorting key (#1029). ClickHouse has
// no ANSI primary key: the ORDER BY / PRIMARY KEY key defines the sort order
// without enforcing uniqueness, so PKColName maps to the sorting key and the
// PK column is created non-nullable (a nullable column cannot be a sorting
// key). This is the engine-specific counterpart to the cross-driver
// TestDriver_CreateTable_PKColName in libsq/driver.
func TestCreateTable_PKColName_SortingKey(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th, _, drvr, _, db := testh.NewWith(t, sakila.CH)
	ctx := th.Context

	tblName := stringz.UniqTableName("pk_col")
	tblDef := schema.NewTable(tblName, []string{"id", "name"}, []kind.Kind{kind.Int, kind.Text})
	tblDef.PKColName = "id"

	require.NoError(t, drvr.CreateTable(ctx, db, tblDef))
	t.Cleanup(func() { assert.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tblName), true)) })

	var sortingKey string
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT sorting_key FROM system.tables WHERE database = currentDatabase() AND name = ?",
		tblName).Scan(&sortingKey))
	require.Equal(t, "id", sortingKey, "PKColName must become the MergeTree sorting key")

	// The PK column must be non-nullable even though the col def is nullable.
	var idType string
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT type FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'id'",
		tblName).Scan(&idType))
	require.Equal(t, "Int64", idType, "the PK column must not be Nullable")
}

func TestDBSemver(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()
	th, src, _, grip, _ := testh.NewWith(t, sakila.CH)
	v, err := grip.DBSemver(th.Context)
	require.NoError(t, err)
	require.True(t, semver.IsValid(v), "want canonical semver, got %q", v)
	require.NotEqual(t, "v0.0.0", v, "want a real engine version, got degenerate %q", v)

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, v, md.DBSemver, "metadata.Source.DBSemver must match Grip.DBSemver")
}

// TestEmptyAggregation verifies that the driver can tell that a table, schema
// or catalog doesn't exist, count the rows of an empty table, and read the
// size of a database that has no tables. It does so on a source with the
// default settings, and on one with empty_result_for_aggregation_by_empty_set,
// under which an aggregate over no rows returns no row (#1799).
func TestEmptyAggregation(t *testing.T) {
	th, src, drvr, _, db := testh.NewWith(t, sakila.CH)
	ctx := th.Context

	emptyDBName := "test_empty_agg_" + stringz.Uniq8()
	require.NoError(t, drvr.CreateSchema(ctx, db, emptyDBName))
	t.Cleanup(func() { assert.NoError(t, drvr.DropSchema(ctx, db, emptyDBName)) })

	testCases := []struct {
		name    string
		setting bool
	}{
		{name: "default"},
		{name: "empty_aggregation", setting: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// newSource returns a source for database dbName. If dbName is
			// empty, it's the database of src.
			newSource := func(t *testing.T, handleSuffix, dbName string) *source.Source {
				t.Helper()
				u, err := url.Parse(src.Location.Reveal())
				require.NoError(t, err)
				q := u.Query()
				if dbName != "" {
					q.Set("database", dbName)
				}
				if tc.setting {
					q.Set("empty_result_for_aggregation_by_empty_set", "1")
				}
				u.RawQuery = q.Encode()

				tcSrc := src.Clone()
				tcSrc.Handle += "_" + tc.name + handleSuffix
				tcSrc.Location = tcSrc.Location.WithText(u.String())
				return tcSrc
			}

			tcSrc := newSource(t, "", "")
			tcDB := th.OpenDB(tcSrc)

			// Under the setting, a count of no rows returns no row.
			var n int
			err := tcDB.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM system.tables WHERE database = 'sq_no_such_database'").Scan(&n)
			if tc.setting {
				require.ErrorIs(t, err, sql.ErrNoRows, "the setting should be in effect")
			} else {
				require.NoError(t, err)
			}

			existsCases := []struct {
				name   string
				exists func(ctx context.Context, db sqlz.DB, name string) (bool, error)
				have   string
			}{
				{name: "table_exists", exists: drvr.TableExists, have: sakila.TblActor},
				{name: "schema_exists", exists: drvr.SchemaExists, have: emptyDBName},
				{name: "catalog_exists", exists: drvr.CatalogExists, have: emptyDBName},
			}
			for _, ec := range existsCases {
				t.Run(ec.name, func(t *testing.T) {
					ok, err := ec.exists(ctx, tcDB, ec.have)
					require.NoError(t, err)
					require.True(t, ok)

					ok, err = ec.exists(ctx, tcDB, "sq_no_such_name")
					require.NoError(t, err)
					require.False(t, ok)
				})
			}

			t.Run("truncate", func(t *testing.T) {
				tblName := stringz.UniqTableName("test_empty_agg")
				_, err := db.ExecContext(ctx,
					"CREATE TABLE "+tblName+" ENGINE = MergeTree ORDER BY id AS SELECT 1 AS id")
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, drvr.DropTable(ctx, db, tablefq.New(tblName), true)) })

				for _, want := range []int64{1, 0} {
					affected, err := drvr.Truncate(ctx, tcSrc, tblName, false)
					require.NoError(t, err)
					require.Equal(t, want, affected)
				}
			})

			t.Run("source_metadata", func(t *testing.T) {
				md, err := th.Open(newSource(t, "_no_tables", emptyDBName)).SourceMetadata(ctx, false, driver.MetadataOpts{})
				require.NoError(t, err)
				require.Equal(t, emptyDBName, md.Name)
				require.Empty(t, md.Tables)
				require.Nil(t, md.Size)

				md, err = th.Open(tcSrc).SourceMetadata(ctx, true, driver.MetadataOpts{})
				require.NoError(t, err)
				require.NotNil(t, md.Size)
				require.Positive(t, *md.Size)
			})
		})
	}
}
