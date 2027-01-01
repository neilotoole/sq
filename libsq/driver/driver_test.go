package driver_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestDriver_DropTable(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, handle)

			tblName := stringz.UniqTableName(sakila.TblActor)

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}

			// Copy a table that we can play with. dropAfter=true registers
			// a safety-net ifExists drop at creation time, so the table is
			// reaped even if a drop assertion below fails.
			tblName = th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.New(tblName), false)
			require.NoError(t, drvr.DropTable(th.Context, db, tablefq.New(tblName), true))

			// Copy the table again so we can drop it again
			if handle == sakila.BQ {
				// BigQuery allows only a few updates of a table every 10 seconds, and
				// creating and dropping one of the same name both count.
				tblName = stringz.UniqTableName(sakila.TblActor)
			}
			tblName = th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.New(tblName), false)

			// test with ifExists = false
			require.NoError(t, drvr.DropTable(th.Context, db, tablefq.New(tblName), false))

			// Check that we get the expected behavior when the table doesn't exist
			notTable := tablefq.New(stringz.UniqSuffix("not_a_table"))
			require.NoError(t, drvr.DropTable(th.Context, db, notTable, true),
				"should be no error when ifExists is true")
			require.Error(t, drvr.DropTable(th.Context, db, notTable, false),
				"error expected when ifExists is false")
		})
	}
}

func TestDriver_TableExists(t *testing.T) {
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			th, _, drvr, _, db := testh.NewWith(t, handle)

			tblName := sakila.TblActor
			exists, err := drvr.TableExists(th.Context, db, tblName)
			require.NoError(t, err)
			require.True(t, exists)

			tblName = stringz.UniqTableName("no_exist")
			exists, err = drvr.TableExists(th.Context, db, tblName)
			require.NoError(t, err)
			require.False(t, exists)
		})
	}
}

// TestDriver_TableExists_MultipleSchemas is a regression test for
// https://github.com/neilotoole/sq/issues/484. TableExists must scope its
// lookup to the connection's current schema. Previously the MySQL and Postgres
// drivers queried information_schema.tables filtered only by table name (no
// schema predicate) and compared COUNT(*) == 1, so a table whose name also
// existed in another schema produced the wrong result:
//
//   - Same-named table in two schemas: COUNT(*) == 2, so the "== 1" check
//     reported the table as missing, and --insert tried (and failed) to CREATE
//     an already-existing table ("Table 'x' already exists").
//   - Same-named table only in another schema: COUNT(*) == 1 reported the table
//     as present, so --insert skipped CREATE and the subsequent INSERT failed
//     because the table was absent from the current schema.
func TestDriver_TableExists_MultipleSchemas(t *testing.T) {
	// Only MySQL and Postgres were affected by #484. The other drivers were
	// already schema-scoped (or single-schema, for SQLite, whose unqualified
	// sqlite_master never sees attached schemas) and serve here as contract
	// guards against future regressions; ClickHouse, included since its
	// CopyTable was fixed to honor the target schema (#652), also guards that.
	// Oracle is omitted because its CreateSchema is unsupported.
	testCases := []struct {
		handle        string
		defaultSchema string
	}{
		{sakila.SL3, "main"},
		{sakila.Duck, "main"},
		{sakila.Pg, "public"},
		{sakila.My, "sakila"},
		{sakila.Maria, "sakila"},
		{sakila.MS, "dbo"},
		{sakila.CH, "sakila"},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			th, _, drvr, _, db := testh.NewWith(t, tc.handle)
			ctx := th.Context

			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, conn.Close()) })

			gotSchema, err := drvr.CurrentSchema(ctx, conn)
			require.NoError(t, err)
			require.Equal(t, tc.defaultSchema, gotSchema)

			// otherSchema holds a same-named table that must NOT be mistaken
			// for one in the current schema.
			otherSchema := "test_schema_" + stringz.Uniq8()
			require.NoError(t, drvr.CreateSchema(ctx, conn, otherSchema))
			t.Cleanup(func() { assert.NoError(t, drvr.DropSchema(ctx, conn, otherSchema)) })

			tblName := stringz.UniqTableName("actor_484")
			srcTblFQ := tablefq.New(sakila.TblActor)

			// Create the table in otherSchema only.
			_, err = drvr.CopyTable(ctx, conn, srcTblFQ, tablefq.T{Schema: otherSchema, Table: tblName}, false)
			require.NoError(t, err)

			// TableExists checks the current schema, where the table does not
			// yet exist, so it must report false even though the name exists in
			// otherSchema.
			exists, err := drvr.TableExists(ctx, conn, tblName)
			require.NoError(t, err)
			require.False(t, exists,
				"table %q exists only in schema %q, not in current schema %q",
				tblName, otherSchema, tc.defaultSchema)

			// Now create the table in the current schema too, so the name
			// exists in two schemas at once.
			currentTblFQ := tablefq.New(tblName)
			t.Cleanup(func() { assert.NoError(t, drvr.DropTable(ctx, conn, currentTblFQ, true)) })
			_, err = drvr.CopyTable(ctx, conn, srcTblFQ, currentTblFQ, false)
			require.NoError(t, err)

			// TableExists must now report true: the table is present in the
			// current schema, even though the same name also exists in
			// otherSchema.
			exists, err = drvr.TableExists(ctx, conn, tblName)
			require.NoError(t, err)
			require.True(t, exists,
				"table %q exists in current schema %q (and also in %q)",
				tblName, tc.defaultSchema, otherSchema)
		})
	}
}

func TestDriver_CopyTable(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, handle)
			require.Equal(t, int64(sakila.TblActorCount), th.RowCount(src, sakila.TblActor),
				"fromTable should have ActorCount rows beforehand")

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}

			// Each block scopes its own toTable so that t.Cleanup's closure
			// captures the correct name even if a later block reassigns. The
			// cleanup is registered immediately after the name is generated
			// so a failed assertion below still triggers DropTable — earlier
			// versions registered cleanup via `defer` after the assertions,
			// which left orphan tables (e.g. ACTOR__XXXXXX) in Oracle when
			// any intermediate assertion failed.
			{
				toTable := stringz.UniqTableName(sakila.TblActor)
				t.Cleanup(func() { th.DropTable(src, tablefq.New(toTable)) })

				// Test 1: CopyTable with copyData = true
				// This should copy the table structure AND all data from the source table.
				copied, err := drvr.CopyTable(th.Context, db, tablefq.New(sakila.TblActor), tablefq.New(toTable), true)
				require.NoError(t, err)

				// Handle dialect.RowsAffectedUnsupported: Some drivers (e.g., ClickHouse)
				// cannot report row counts for INSERT ... SELECT operations due to
				// database protocol limitations. In that case, CopyTable returns -1
				// (dialect.RowsAffectedUnsupported) instead of the actual count.
				//
				// When this happens, we skip the assertion on the return value but still
				// verify the data was actually copied by checking the destination table's
				// row count directly. This ensures the test validates correctness even
				// when the driver can't report the count.
				if copied != dialect.RowsAffectedUnsupported {
					require.Equal(t, int64(sakila.TblActorCount), copied)
				} else {
					t.Logf("Driver does not support reporting rows affected; verifying via row count")
				}
				require.Equal(t, int64(sakila.TblActorCount), th.RowCount(src, toTable))
			}

			{
				toTable := stringz.UniqTableName(sakila.TblActor)
				t.Cleanup(func() { th.DropTable(src, tablefq.New(toTable)) })

				// Test 2: CopyTable with copyData = false
				// This should copy only the table structure (schema), not the data.
				// The returned count should always be 0 since no data is copied.
				// Note: dialect.RowsAffectedUnsupported should NOT be returned here
				// because when copyData=false, the driver knows exactly 0 rows were copied.
				copied, err := drvr.CopyTable(th.Context, db, tablefq.New(sakila.TblActor), tablefq.New(toTable), false)
				require.NoError(t, err)
				require.Equal(t, int64(0), copied)
				require.Equal(t, int64(0), th.RowCount(src, toTable))
			}
		})
	}
}

// TestDriver_CreateTable_Minimal tests the minimal functionality
// of SQLDriver.CreateTable impls.
func TestDriver_CreateTable_Minimal(t *testing.T) {
	t.Parallel()

	testCases := sakila.SQLAll()
	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, handle)

			// Skip ClickHouse: this test verifies that kind.Kind values roundtrip
			// exactly through CreateTable -> TableColumnTypes -> RecordMeta.
			// Based on our current understanding, ClickHouse has type limitations
			// that prevent exact roundtrips:
			//   - kind.Time -> DateTime -> kind.Datetime (no time-only type)
			//   - kind.Bytes -> String -> kind.Text (binary stored as String)
			// See drivers/clickhouse/README.md "Known Limitations" for details.
			// This understanding may be incomplete or incorrect.
			tu.SkipIf(t, drvr.DriverMetadata().Type == drivertype.ClickHouse,
				"ClickHouse: kind.Time and kind.Bytes don't roundtrip exactly (see README Known Limitations)")

			// Skip Oracle: kind.Date and kind.Time don't roundtrip exactly.
			// Oracle's DATE type stores down to seconds (it's effectively a small
			// datetime), so kind.Date round-trips back as kind.Datetime. Oracle
			// has no time-only type, so kind.Time is stored as TIMESTAMP and
			// also reads back as kind.Datetime. See drivers/oracle/render.go
			// for the type mapping.
			tu.SkipIf(t, drvr.DriverMetadata().Type == drivertype.Oracle,
				"Oracle: kind.Date and kind.Time don't roundtrip exactly (see drivers/oracle/render.go)")

			tblName := stringz.UniqTableName(t.Name())
			colNames, colKinds := fixt.ColNamePerKind(drvr.Dialect().IntBool, false, false)
			tblDef := schema.NewTable(tblName, colNames, colKinds)

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}
			err := drvr.CreateTable(th.Context, db, tblDef)
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

			colTypes, err := drvr.TableColumnTypes(th.Context, db, tblName, colNames)
			require.NoError(t, err)
			require.Equal(t, len(colNames), len(colTypes))

			recMeta, _, err := drvr.RecordMeta(th.Context, colTypes, nil)
			require.NoError(t, err)

			gotNames := recMeta.Names()
			// Oracle returns identifiers in their stored case (upper for
			// unquoted), so column-name comparisons are case-insensitive.
			if drvr.DriverMetadata().Type == drivertype.Oracle {
				require.Len(t, gotNames, len(colNames))
				for i := range gotNames {
					require.True(t, strings.EqualFold(colNames[i], gotNames[i]),
						"col name got %q want ~%q", gotNames[i], colNames[i])
				}
			} else {
				require.Equal(t, colNames, gotNames)
			}

			require.Equal(t, colKinds, recMeta.Kinds())
		})
	}
}

// TestDriver_QuotedIdentifier is a cross-driver regression test for issue
// #1027: a table or column name containing the dialect's own quote char (e.g.
// we"ird, or a backtick for MySQL) must be escaped when the write-path builders
// interpolate it into SQL. It exercises the CreateTable builder, the metadata
// scan path, and the UPDATE builder in one pass. The builders previously
// interpolated names raw, so an embedded quote built malformed SQL. This is
// user-reachable via ingestion, where column names come from file headers (a
// header like weird"col is untrusted input). Mirrors
// TestPostgres_QuotedTableName_Metadata (#1025).
func TestDriver_QuotedIdentifier(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, grip, db := testh.NewWith(t, handle)

			// ClickHouse already escapes identifiers (issue #1027), and its
			// MergeTree DDL imposes ORDER BY / nullability constraints unrelated
			// to escaping, so it is skipped here to keep the test focused.
			tu.SkipIf(t, drvr.DriverMetadata().Type == drivertype.ClickHouse,
				"ClickHouse: already escapes; MergeTree DDL constraints are out of scope")

			// Oracle forbids a double-quote char in an identifier outright
			// (ORA-25716), even when escaped, so its own delimiter can never
			// appear in a name, so there is nothing to escape-test. Oracle's
			// write-path builders still route through enquoteOracle for hygiene.
			tu.SkipIf(t, drvr.DriverMetadata().Type == drivertype.Oracle,
				"Oracle: ORA-25716 forbids a double-quote char in identifiers")

			// BigQuery accepts no backtick in the name of a table or a column, and
			// has no escape for one. CreateTable replaces it in a column's name.
			// See TestEnquote and TestDDL_InvalidName in drivers/bigquery.
			tu.SkipIf(t, drvr.DriverMetadata().Type == drivertype.BigQuery,
				"BigQuery: an identifier can't have a backtick")

			// The "weird" char is the dialect's own identifier delimiter (the
			// first rune Enquote emits): the exact char that must be doubled,
			// a double-quote for most dialects, a backtick for MySQL.
			delim := []rune(drvr.Dialect().Enquote(""))[0]
			weird := "we" + string(delim) + "ird"

			// An int PK column comes first (some engines order/constrain the
			// first column); the delimiter appears in both a column name and
			// the table name. On MySQL, the PK also exercises index-name
			// escaping (the UNIQUE KEY name embeds the table name).
			tblName := stringz.UniqTableName(weird + "_tbl")
			colNames := []string{"id", weird}
			colKinds := []kind.Kind{kind.Int, kind.Text}
			tblDef := schema.NewTable(tblName, colNames, colKinds)
			tblDef.PKColName = "id"

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}
			err := drvr.CreateTable(th.Context, db, tblDef)
			require.NoError(t, err, "CreateTable must escape the delimiter in %q", weird)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

			// The scan path must also load metadata for the quoted name
			// (SQL Server's sp_spaceused was raw-interpolated).
			md, err := grip.TableMetadata(th.Context, tblName, driver.WithRowCounts)
			require.NoError(t, err, "TableMetadata must load for a quoted table name")
			require.Equal(t, tblName, md.Name)
			require.Len(t, md.Columns, len(colNames))

			// The PK must materialize (#1029) so that constraint metadata is
			// exercised for the quoted table name: postgres getPgConstraints
			// initially shipped without coverage (#1026) because no PK ever
			// existed here.
			idCol := md.Column("id")
			require.NotNil(t, idCol)
			require.True(t, idCol.PrimaryKey,
				"CreateTable must honor PKColName so constraint metadata is exercised")

			// Exercise the UPDATE write-path builder (buildUpdateStmt) with the
			// quoted column: insert a row, then update the weird column by id.
			th.Insert(src, tblName, colNames, []any{int64(1), "before"})
			execer, err := drvr.PrepareUpdateStmt(th.Context, db, tblName, []string{weird}, "id = ?")
			require.NoError(t, err, "PrepareUpdateStmt must escape the quoted column %q", weird)
			require.NoError(t, execer.Munge([]any{"after"}))
			_, err = execer.Exec(th.Context, "after", int64(1))
			require.NoError(t, err, "UPDATE must escape the quoted column %q", weird)
		})
	}
}

// TestDriver_CreateTable_PKColName verifies that SQLDriver.CreateTable honors
// schema.Table.PKColName on every SQL engine (#1029). Before that fix the
// postgres, sqlserver, oracle and clickhouse builders silently ignored the
// field, so the same schema.Table input yielded a primary key on half the
// engines and none on the others.
//
// ClickHouse has no ANSI primary key: PKColName maps to the MergeTree sorting
// key (ORDER BY), which does not enforce uniqueness, and the driver
// deliberately reports Column.PrimaryKey as false. The metadata assertion is
// therefore skipped for ClickHouse here; TestCreateTable_PKColName_SortingKey
// in drivers/clickhouse asserts the sorting key directly.
func TestDriver_CreateTable_PKColName(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, grip, db := testh.NewWith(t, handle)

			tblName := stringz.UniqTableName("pk_col")
			tblDef := schema.NewTable(tblName,
				[]string{"id", "name"}, []kind.Kind{kind.Int, kind.Text})
			tblDef.PKColName = "id"

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}
			err := drvr.CreateTable(th.Context, db, tblDef)
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

			// A PK column is implicitly NOT NULL, so a row with a non-null id
			// must insert cleanly on every engine.
			th.Insert(src, tblName, []string{"id", "name"}, []any{int64(1), "a"})

			if drvr.DriverMetadata().Type == drivertype.ClickHouse {
				return // see comment above
			}

			// enquoteOracle uppercases identifiers, and Oracle reports names
			// in their stored case.
			pkColName := "id"
			if drvr.DriverMetadata().Type == drivertype.Oracle {
				pkColName = "ID"
			}

			md, err := grip.TableMetadata(th.Context, tblName, driver.WithRowCounts)
			require.NoError(t, err)
			idCol := md.Column(pkColName)
			require.NotNil(t, idCol)
			require.True(t, idCol.PrimaryKey, "CreateTable must honor PKColName")
			pkCols := md.PKCols()
			require.Len(t, pkCols, 1)
			require.Equal(t, pkColName, pkCols[0].Name)
		})
	}
}

func TestDriver_TableColumnTypes(t *testing.T) { //nolint:tparallel
	testCases := sakila.SQLAll()
	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			tu.SkipShort(t, !sakila.IsSQLEmbedded(handle))
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, handle)

			// Oracle returns identifier names in their stored case (upper for
			// unquoted), so column-name comparisons are case-insensitive.
			isOracle := drvr.DriverMetadata().Type == drivertype.Oracle
			eqName := func(want, got string) {
				t.Helper()
				if isOracle {
					require.True(t, strings.EqualFold(want, got),
						"col name got %q want ~%q", got, want)
				} else {
					require.Equal(t, want, got)
				}
			}

			checkColumnTypes := func(tblName string) {
				t.Helper()
				// Note nil colNames, should still get all columns
				// as if the query was (SELECT * FROM actualTblName)
				colTypes, err := drvr.TableColumnTypes(th.Context, db, tblName, nil)
				require.NoError(t, err)
				require.Equal(t, len(sakila.TblActorCols()), len(colTypes))
				for i := range colTypes {
					eqName(sakila.TblActorCols()[i], colTypes[i].Name())
				}

				// Try again, but requesting specific col names
				wantColNames := []string{sakila.TblActorCols()[0], sakila.TblActorCols()[2]}
				colTypes, err = drvr.TableColumnTypes(th.Context, db, tblName, wantColNames)
				require.NoError(t, err)
				require.Equal(t, len(wantColNames), len(colTypes))
				for i := range colTypes {
					eqName(wantColNames[i], colTypes[i].Name())
				}
			}

			// Run the test both with and without data in the target table.
			// Some driver implementations of rows.ColumnTypes behave
			// differently depending upon whether the query returns rows
			// or not.
			for _, copyData := range []bool{false, true} {
				checkColumnTypes(th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, copyData))
			}
		})
	}
}

func TestSQLDriver_PrepareUpdateStmt(t *testing.T) { //nolint:tparallel
	testCases := sakila.SQLAll()
	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			tu.SkipShort(t, !sakila.IsSQLEmbedded(handle))
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, handle)

			tblName := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			const (
				actorID     int64  = 1
				whereClause string = "actor_id = ?"
			)
			var (
				destCols = []string{"first_name", "last_name"}
				wantVals = []any{"Kubla", "Khan"}
				args     = append(wantVals, actorID)
			)

			stmtExecer, err := drvr.PrepareUpdateStmt(th.Context, db, tblName, destCols, whereClause)
			require.NoError(t, err)
			gotNames := stmtExecer.DestMeta().Names()
			// Oracle returns identifier names in their stored case (upper for
			// unquoted), so column-name comparisons are case-insensitive.
			if drvr.DriverMetadata().Type == drivertype.Oracle {
				require.Len(t, gotNames, len(destCols))
				for i := range gotNames {
					require.True(t, strings.EqualFold(destCols[i], gotNames[i]),
						"col name got %q want ~%q", gotNames[i], destCols[i])
				}
			} else {
				require.Equal(t, destCols, gotNames)
			}
			require.NoError(t, stmtExecer.Munge(wantVals))

			affected, err := stmtExecer.Exec(th.Context, args...)
			require.NoError(t, err)
			if drvr.DriverMetadata().Type == drivertype.ClickHouse {
				// ClickHouse mutations (ALTER TABLE UPDATE) are asynchronous
				// by default and do not report rows affected: RowsAffected()
				// always returns 0 regardless of how many rows were actually
				// modified. The driver's PrepareUpdateStmt appends
				// "SETTINGS mutations_sync = 1" to force synchronous execution
				// (so the data is updated before the SELECT below), but
				// RowsAffected() still returns 0. The driver returns
				// dialect.RowsAffectedUnsupported (-1) to signal "unknown".
				// See https://github.com/ClickHouse/clickhouse-go/issues/1203
				assert.Equal(t, dialect.RowsAffectedUnsupported, affected)
			} else {
				assert.Equal(t, int64(1), affected)
			}

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+tblName+" WHERE actor_id = 1")

			require.NoError(t, err)
			require.Equal(t, 1, len(sink.Recs))
			require.Equal(t, actorID, stringz.Val(sink.Recs[0][0]))
			require.Equal(t, wantVals[0], stringz.Val(sink.Recs[0][1]))
			require.Equal(t, wantVals[1], stringz.Val(sink.Recs[0][2]))
		})
	}
}

func TestDriver_Ping(t *testing.T) {
	testCases := sakila.AllHandles()
	testCases = append(testCases, sakila.CSVActor, sakila.CSVActorHTTP, sakila.ParquetActor)

	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			tu.SkipShort(t, handle == sakila.XLSX)

			th := testh.New(t)
			src := th.Source(handle)
			drvr := th.DriverFor(src)
			err := drvr.Ping(th.Context, src, driver.ModeReadWrite)
			require.NoError(t, err)
		})
	}
}

func TestDriver_Open(t *testing.T) {
	t.Parallel()
	testCases := sakila.AllHandles()
	testCases = append(testCases, sakila.CSVActor, sakila.CSVActorHTTP, sakila.ParquetActor)

	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			tu.SkipShort(t, handle == sakila.XLSX)
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			drvr := th.DriverFor(src)
			grip, err := drvr.Open(th.Context, src, driver.ModeReadWrite)
			require.NoError(t, err)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			require.NoError(t, db.PingContext(th.Context))
			require.NoError(t, grip.Close())
		})
	}
}

// coreDrivers is a slice of the core driver types.
var coreDrivers = []drivertype.Type{
	drivertype.Pg,
	drivertype.MSSQL,
	drivertype.SQLite,
	drivertype.MySQL,
	drivertype.ClickHouse,
	drivertype.Oracle,
	drivertype.DuckDB,
	drivertype.Rqlite,
	drivertype.Databricks,
	drivertype.Cassandra,
	drivertype.BigQuery,
	drivertype.CSV,
	drivertype.TSV,
	drivertype.JSON,
	drivertype.JSONA,
	drivertype.JSONL,
	drivertype.XLSX,
	drivertype.Parquet,
}

// sqlDrivers is a slice of the SQL driver types.
var sqlDrivers = []drivertype.Type{
	drivertype.Pg,
	drivertype.MSSQL,
	drivertype.SQLite,
	drivertype.MySQL,
	drivertype.ClickHouse,
	drivertype.Oracle,
	drivertype.DuckDB,
	drivertype.Rqlite,
	drivertype.Databricks,
	drivertype.Cassandra,
	drivertype.BigQuery,
}

// docDrivers is a slice of the doc driver types.
var docDrivers = []drivertype.Type{
	drivertype.CSV,
	drivertype.TSV,
	drivertype.JSON,
	drivertype.JSONA,
	drivertype.JSONL,
	drivertype.XLSX,
	drivertype.Parquet,
}

func TestRegistry_DriversMetadata_All(t *testing.T) {
	t.Parallel()

	reg := testh.New(t).Registry()
	metas := reg.DriversMetadata()
	require.Equal(t, len(metas), len(reg.Drivers()))

	m := make(map[drivertype.Type]driver.Metadata, len(metas))
	for i := range metas {
		m[metas[i].Type] = metas[i]
	}

	for _, typ := range coreDrivers {
		md, ok := m[typ]
		require.True(t, ok)
		require.Equal(t, typ, md.Type)
	}
}

func TestRegistry_DriversMetadata_SQL(t *testing.T) {
	t.Parallel()

	for _, typ := range sqlDrivers {
		t.Run(typ.String(), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			reg := th.Registry()

			drvr, err := reg.DriverFor(typ)
			require.NoError(t, err)

			meta := drvr.DriverMetadata()
			require.Equal(t, typ, meta.Type)
			require.True(t, meta.IsSQL)
			require.False(t, meta.Monotable, "can't be monotable and SQL")

			sqlDrvr, ok := drvr.(driver.SQLDriver)
			require.True(t, ok)

			dialect := sqlDrvr.Dialect()
			require.Equal(t, typ, dialect.Type)
			require.NotNil(t, dialect.Placeholders)
		})
	}
}

func TestRegistry_DriversMetadata_Doc(t *testing.T) {
	t.Parallel()

	for _, typ := range docDrivers {
		t.Run(typ.String(), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			reg := th.Registry()

			drvr, err := reg.DriverFor(typ)
			require.NoError(t, err)

			_, ok := drvr.(driver.SQLDriver)
			require.False(t, ok)

			meta := drvr.DriverMetadata()
			require.Equal(t, typ, meta.Type)
			require.False(t, meta.IsSQL)
		})
	}
}

func TestGrip_TableMetadata(t *testing.T) { //nolint:tparallel
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, _, _, grip, _ := testh.NewWith(t, handle)

			tblMeta, err := grip.TableMetadata(th.Context, sakila.TblActor, driver.WithRowCounts)
			require.NoError(t, err)
			// Oracle preserves the database's stored case (upper for unquoted
			// identifiers); other engines fold to lower.
			require.True(t, strings.EqualFold(sakila.TblActor, tblMeta.Name),
				"table name got %q want ~%q", tblMeta.Name, sakila.TblActor)
			require.Equal(t, wantActorRowCount(handle), tblMeta.RowCount)
			requirePositionsFrom1(t, tblMeta)
		})
	}
}

func TestGrip_SourceMetadata(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, _, _, grip, _ := testh.NewWith(t, handle)

			md, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			require.True(t, strings.EqualFold(sakila.TblActor, md.Tables[0].Name),
				"first table name got %q want ~%q", md.Tables[0].Name, sakila.TblActor)
			require.Equal(t, wantActorRowCount(handle), md.Tables[0].RowCount)
			requirePositionsFrom1(t, md.Tables[0])
		})
	}
}

// wantActorRowCount returns the row count that the metadata of handle's actor
// table should have. It's unknown for Cassandra, which would have to read the
// whole table to count its rows.
func wantActorRowCount(handle string) int64 {
	if handle == sakila.Cass {
		return -1
	}
	return sakila.TblActorCount
}

// requirePositionsFrom1 requires that tbl's column positions count from 1, as
// they do on every driver (gh1570).
func requirePositionsFrom1(t *testing.T, tbl *metadata.Table) {
	t.Helper()
	require.NotEmpty(t, tbl.Columns)
	for i, col := range tbl.Columns {
		require.Equal(t, int64(i+1), col.Position, "column %q", col.Name)
	}
}

// TestSQLDriver_ListTableNames_ArgSchemaEmpty tests [driver.SQLDriver.ListTableNames]
// with an empty schema arg.
func TestSQLDriver_ListTableNames_ArgSchemaEmpty(t *testing.T) { //nolint:tparallel
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, _, drvr, _, db := testh.NewWith(t, handle)

			// Oracle returns identifiers in their stored case (upper for
			// unquoted), so use case-folded name comparisons.
			contains := func(haystack []string, needle string) bool {
				for _, s := range haystack {
					if strings.EqualFold(s, needle) {
						return true
					}
				}
				return false
			}

			got, err := drvr.ListTableNames(th.Context, db, "", false, false)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.True(t, len(got) == 0)

			got, err = drvr.ListTableNames(th.Context, db, "", true, false)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.True(t, contains(got, sakila.TblActor), "%v should contain ~%q", got, sakila.TblActor)
			require.False(t, contains(got, sakila.ViewFilmList), "%v should not contain ~%q", got, sakila.ViewFilmList)

			got, err = drvr.ListTableNames(th.Context, db, "", false, true)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.False(t, contains(got, sakila.TblActor), "%v should not contain ~%q", got, sakila.TblActor)
			// Cassandra has no views like Sakila's.
			hasViews := handle != sakila.Cass
			require.Equal(t, hasViews, contains(got, sakila.ViewFilmList), "%v: want ~%q", got, sakila.ViewFilmList)

			got, err = drvr.ListTableNames(th.Context, db, "", true, true)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.True(t, contains(got, sakila.TblActor), "%v should contain ~%q", got, sakila.TblActor)
			require.Equal(t, hasViews, contains(got, sakila.ViewFilmList), "%v: want ~%q", got, sakila.ViewFilmList)

			gotCopy := append([]string(nil), got...)
			slices.Sort(gotCopy)
			require.Equal(t, got, gotCopy, "expected results to be sorted")
		})
	}
}

// TestSQLDriver_ListTableNames_ArgSchemaNotEmpty tests
// [driver.SQLDriver.ListTableNames] with a non-empty schema arg.
func TestSQLDriver_ListTableNames_ArgSchemaNotEmpty(t *testing.T) { //nolint:tparallel
	testCases := []struct {
		handle     string
		schema     string
		wantTables int
		wantViews  int
	}{
		{handle: sakila.Pg, schema: "public", wantTables: 16, wantViews: 7},
		{handle: sakila.MS, schema: "dbo", wantTables: 16, wantViews: 7},
		{handle: sakila.SL3, schema: "main", wantTables: 16, wantViews: 7},
		{handle: sakila.My, schema: "sakila", wantTables: 16, wantViews: 7},
		{handle: sakila.Maria, schema: "sakila", wantTables: 16, wantViews: 7},
		// Oracle schemas are users; schema lookup is owner-scoped and case-insensitive.
		// The SAKILA Oracle image is now at the full 16 tables + 7 views (film_text
		// included as a plain table); see sakiladb/oracle schema notes.
		{handle: sakila.Ora, schema: "SAKILA", wantTables: 16, wantViews: 7},
		{handle: sakila.DBX, schema: "sakila", wantTables: 16, wantViews: 7},
		{handle: sakila.BQ, schema: bqDataset, wantTables: 16, wantViews: 7},
		{handle: sakila.Cass, schema: "sakila", wantTables: 16, wantViews: 0},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			t.Parallel()

			th, _, drvr, _, db := testh.NewWith(t, tc.handle)
			tc.schema = resolveHosted(th, tc.schema)

			got, err := drvr.ListTableNames(th.Context, db, tc.schema, false, false)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.True(t, len(got) == 0)

			wantTables := tc.wantTables
			if tc.handle == sakila.Ora {
				// Oracle's "tables" list includes materialized views
				// (ALL_MVIEWS). Count only the permanent ones: the Oracle
				// metadata tests create transient materialized views in this
				// schema, and one dropped between this query and the
				// ListTableNames call below would leave len(got) short of
				// wantTables (gh1452).
				rows, err := db.QueryContext(th.Context,
					`SELECT mview_name FROM all_mviews WHERE owner = :1`,
					strings.ToUpper(tc.schema))
				require.NoError(t, err)
				for rows.Next() {
					var name string
					require.NoError(t, rows.Scan(&name))
					if !stringz.HasUniqTableNameSuffix(name) {
						wantTables++
					}
				}
				require.NoError(t, rows.Err())
				require.NoError(t, rows.Close())
			}

			// The table-inclusive assertions use a lower bound, not an exact
			// count. go test runs package binaries in parallel, and tests in
			// other packages (e.g. cli's TestCmdSQL_ExecMode) transiently
			// create scratch tables in these shared sakila schemas, which would
			// make an exact table count flaky. A missing expected table still
			// fails (len < wantTables).
			got, err = drvr.ListTableNames(th.Context, db, tc.schema, true, false)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.GreaterOrEqual(t, len(got), wantTables)

			// Views are counted exactly, but transient views must be excluded
			// first. TestMySQL_ViewDefinition, and its Postgres and ClickHouse
			// counterparts, create a view named by stringz.UniqTableName in
			// these same shared schemas, and the Oracle metadata tests create
			// upper-cased forms of such names. Those tests live in other
			// packages, so their binaries run concurrently with this one and
			// the view can be live when this count runs: an unfiltered count
			// intermittently saw 8 views instead of 7 (gh1160). Filtering keeps
			// the assertion exact, so a missing or extra permanent view is
			// still caught.
			got, err = drvr.ListTableNames(th.Context, db, tc.schema, false, true)
			require.NoError(t, err)
			require.NotNil(t, got)
			gotViews := slices.DeleteFunc(slices.Clone(got), stringz.HasUniqTableNameSuffix)
			require.Len(t, gotViews, tc.wantViews,
				"expected exactly %d permanent views; got %v (unfiltered: %v)",
				tc.wantViews, gotViews, got)

			got, err = drvr.ListTableNames(th.Context, db, tc.schema, true, true)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.GreaterOrEqual(t, len(got), wantTables+tc.wantViews)

			gotCopy := append([]string(nil), got...)
			slices.Sort(gotCopy)
			require.Equal(t, got, gotCopy, "expected results to be sorted")
		})
	}
}

// TestGrip_SourceMetadata_concurrent tests the behavior of the
// drivers when SourceMetadata is invoked concurrently.
func TestGrip_SourceMetadata_concurrent(t *testing.T) { //nolint:tparallel
	const concurrency = 5

	handles := sakila.SQLAll()
	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, _, _, grip, _ := testh.NewWith(t, handle)
			g, gCtx := errgroup.WithContext(th.Context)
			for range concurrency {
				g.Go(func() error {
					md, err := grip.SourceMetadata(gCtx, false, driver.WithRowCounts)
					require.NoError(t, err)
					require.NotNil(t, md)
					// Oracle returns identifiers in their stored case (upper for
					// unquoted), so look up the table case-insensitively.
					var found bool
					for _, tbl := range md.Tables {
						if strings.EqualFold(tbl.Name, sakila.TblActor) {
							found = true
							require.Equal(t, wantActorRowCount(handle), tbl.RowCount)
							break
						}
					}
					require.True(t, found, "table %q not in metadata", sakila.TblActor)
					return nil
				})
			}

			require.NoError(t, g.Wait())
		})
	}
}

func TestSQLDriver_AlterTableAddColumn(t *testing.T) {
	testCases := sakila.SQLAll()

	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			th, src, drvr, grip, db := testh.NewWith(t, handle)

			const wantCol, wantKind = "col_int", kind.Int

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}

			// Make a copy of the table to play with
			tbl := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			wantCols := append(sakila.TblActorCols(), wantCol)
			wantKinds := append(sakila.TblActorColKinds(), wantKind)

			err := drvr.AlterTableAddColumn(th.Context, db, tbl, wantCol, wantKind)
			require.NoError(t, err)

			// requireColNames requires that got is wantCols. Oracle returns
			// identifier names in their stored case (upper for unquoted), so
			// the comparison is case-insensitive there.
			requireColNames := func(got []string) {
				t.Helper()
				if drvr.DriverMetadata().Type != drivertype.Oracle {
					require.Equal(t, wantCols, got)
					return
				}
				require.Len(t, got, len(wantCols))
				for i := range got {
					require.True(t, strings.EqualFold(wantCols[i], got[i]),
						"col name got %q want ~%q", got[i], wantCols[i])
				}
			}

			// The table's columns, in order, with no others, from its
			// metadata. It's not read with "SELECT *": under concurrent
			// writes, the rqlite server can expand "*" to the columns from
			// before the ALTER. See #1594.
			md, err := grip.TableMetadata(th.Context, tbl, driver.WithRowCounts)
			require.NoError(t, err)
			mdCols := make([]string, len(md.Columns))
			for i, col := range md.Columns {
				mdCols[i] = col.Name
			}
			requireColNames(mdCols)

			// The new column's kind, as the driver reads it from a query.
			sink, err := th.QuerySQL(src, nil, "SELECT "+strings.Join(wantCols, ", ")+" FROM "+tbl)
			require.NoError(t, err)
			requireColNames(sink.RecMeta.Names())
			require.Equal(t, wantKinds, sink.RecMeta.Kinds())
		})
	}
}

func TestSQLDriver_AlterTableRename(t *testing.T) {
	testCases := sakila.SQLAll()

	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			th, src, drvr, grip, db := testh.NewWith(t, handle)

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}

			// Make a copy of the table to play with. dropAfter=true registers
			// an ifExists drop for the original name, which is a no-op after
			// the rename succeeds.
			tbl := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			// Register the drop of the new name before the rename: if an
			// assertion below fails, the renamed table must still be reaped
			// from the shared container.
			newName := stringz.UniqSuffix("actor_copy_")
			t.Cleanup(func() { th.DropTable(src, tablefq.New(newName)) })
			if handle == sakila.BQ {
				// BigQuery can't rename a table that has a primary key: see
				// TestLive_AlterAndDrop in drivers/bigquery.
				th.ExecSQL(src, "ALTER TABLE "+tbl+" DROP PRIMARY KEY")
			}
			err := drvr.AlterTableRename(th.Context, db, tbl, newName)
			require.NoError(t, err)

			md, err := grip.TableMetadata(th.Context, newName, driver.WithRowCounts)
			require.NoError(t, err)
			// Oracle returns the database's stored case (upper for unquoted).
			require.True(t, strings.EqualFold(newName, md.Name),
				"renamed-table name got %q want ~%q", md.Name, newName)
			sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+newName)
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))
		})
	}
}

func TestSQLDriver_AlterTableRenameColumn(t *testing.T) {
	testCases := sakila.SQLAll()

	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			th, src, drvr, grip, db := testh.NewWith(t, handle)

			newName := "given_name"

			th.SkipNoTableDDL(src)
			if handle == sakila.DBX {
				th.DBXWritable() // The test writes below, directly or via th.CopyTable.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The test writes below, directly or via th.CopyTable.
			}

			// Make a copy of the table to play with
			tbl := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			if drvr.DriverMetadata().Type == drivertype.Databricks {
				// Databricks renames a column only on a table with column
				// mapping, which the Sakila fixture's actor (and so its copy)
				// doesn't have, and sq doesn't enable it: the error is the
				// server's. Then the test enables column mapping itself, so
				// the rename below runs on a table that allows it.
				err := drvr.AlterTableRenameColumn(th.Context, db, tbl, "first_name", newName)
				require.Error(t, err)
				require.Contains(t, err.Error(), "DELTA_UNSUPPORTED_RENAME_COLUMN")
				th.ExecSQL(src, "ALTER TABLE "+drvr.Dialect().Enquote(tbl)+
					" SET TBLPROPERTIES ('delta.columnMapping.mode' = 'name')")
			}

			err := drvr.AlterTableRenameColumn(th.Context, db, tbl, "first_name", newName)
			require.NoError(t, err)

			md, err := grip.TableMetadata(th.Context, tbl, driver.WithRowCounts)
			require.NoError(t, err)
			// Oracle stores unquoted identifiers as upper; look up under that.
			lookupName := newName
			if drvr.DriverMetadata().Type == drivertype.Oracle {
				lookupName = strings.ToUpper(newName)
			}
			require.NotNil(t, md.Column(lookupName), "%s column not found in %v", lookupName, md.Columns)
			sink, err := th.QuerySQL(src, nil, fmt.Sprintf("SELECT %s FROM %s", newName, tbl))
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))
		})
	}
}

func TestSQLDriver_CurrentCatalog(t *testing.T) {
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			th, _, drvr, _, db := testh.NewWith(t, handle)
			if !drvr.Dialect().Catalog {
				t.Skipf("driver {%s} does not support catalogs", drvr.DriverMetadata().Type)
				return
			}

			currentCatalog, err := drvr.CurrentCatalog(th.Context, db)
			require.NoError(t, err)
			require.NotEmpty(t, currentCatalog)

			gotCatalogs, err := drvr.ListCatalogs(th.Context, db)
			require.NoError(t, err)
			require.Equal(t, currentCatalog, gotCatalogs[0])
		})
	}
}

func TestSQLDriver_CurrentSchemaCatalog(t *testing.T) {
	testCases := []struct {
		handle      string
		wantSchema  string
		wantCatalog string
	}{
		{sakila.SL3, "main", "default"},
		{sakila.Pg, "public", "sakila"},
		{sakila.My, "sakila", "def"},
		{sakila.Maria, "sakila", "def"},
		{sakila.MS, "dbo", "sakila"},
		{sakila.CH, "sakila", "sakila"},
		// Oracle: schema is the connected user; the catalog is DB_NAME
		// (the PDB name in multitenant deployments).
		{sakila.Ora, "SAKILA", "SAKILA"},
		{sakila.DBX, "sakila", dbxCatalog},
		{sakila.BQ, bqDataset, bqProject},
		{sakila.Cass, "sakila", "sakila"}, // The catalog is the name of the cluster.
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			th, _, drvr, grip, db := testh.NewWith(t, tc.handle)
			tc.wantSchema = resolveHosted(th, tc.wantSchema)
			tc.wantCatalog = resolveHosted(th, tc.wantCatalog)

			gotSchema, err := drvr.CurrentSchema(th.Context, db)
			require.NoError(t, err)
			if drvr.DriverMetadata().Type == drivertype.Oracle {
				require.True(t, strings.EqualFold(tc.wantSchema, gotSchema),
					"schema got %q want ~%q", gotSchema, tc.wantSchema)
			} else {
				require.Equal(t, tc.wantSchema, gotSchema)
			}

			md, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotNil(t, md)
			require.Equal(t, gotSchema, md.Schema)
			require.Equal(t, tc.wantCatalog, md.Catalog)

			gotSchemas, err := drvr.ListSchemas(th.Context, db)
			require.NoError(t, err)
			if drvr.DriverMetadata().Type == drivertype.Oracle {
				require.True(t, slices.ContainsFunc(gotSchemas, func(s string) bool {
					return strings.EqualFold(s, gotSchema)
				}), "schemas should contain %q, got %v", gotSchema, gotSchemas)
			} else {
				require.Contains(t, gotSchemas, gotSchema)
			}

			if drvr.Dialect().Catalog {
				gotCatalog, err := drvr.CurrentCatalog(th.Context, db)
				require.NoError(t, err)
				require.Equal(t, tc.wantCatalog, gotCatalog)
				gotCatalogs, err := drvr.ListCatalogs(th.Context, db)
				require.NoError(t, err)
				require.Contains(t, gotCatalogs, gotCatalog)
			}
		})
	}
}

// TestSQLDriver_SourceMetadata_FieldCoverage asserts that each SQL driver
// populates the source-level [metadata.Source] fields its real users see
// in `sq inspect`. The expectation matrix per handle pins the current
// per-driver behavior so any future driver change that drops a field
// (or starts populating one) will be caught here.
//
//nolint:tparallel
func TestSQLDriver_SourceMetadata_FieldCoverage(t *testing.T) {
	// wantPKIndex pins whether the driver surfaces the PK-backing
	// index as a [metadata.Index] entry. DuckDB's duckdb_indexes()
	// doesn't expose the implicit PK index, so it leaves the PK
	// information on Column.PrimaryKey only.
	testCases := []struct {
		handle      string
		wantUser    bool // SQLite has no auth; SQL Server doesn't populate it.
		wantSize    bool // every SAKILA DB has data, so size > 0 is expected.
		wantFKs     bool // FK metadata. ClickHouse has no FK support.
		wantPKIndex bool // PK-backing index surfaced as a [metadata.Index] entry.
	}{
		{handle: sakila.SL3, wantUser: false, wantSize: true, wantFKs: true, wantPKIndex: true},
		{handle: sakila.Pg, wantUser: true, wantSize: true, wantFKs: true, wantPKIndex: true},
		{handle: sakila.My, wantUser: true, wantSize: true, wantFKs: true, wantPKIndex: true},
		{handle: sakila.Maria, wantUser: true, wantSize: true, wantFKs: true, wantPKIndex: true},
		{handle: sakila.MS, wantUser: false, wantSize: true, wantFKs: true, wantPKIndex: true},
		{handle: sakila.CH, wantUser: true, wantSize: true, wantFKs: false, wantPKIndex: false},
		{handle: sakila.Ora, wantUser: true, wantSize: true, wantFKs: true, wantPKIndex: true},
		{handle: sakila.RQ, wantUser: false, wantSize: false, wantFKs: true, wantPKIndex: false},
		// DuckDB leaves the PK information on Column.PrimaryKey.
		{handle: sakila.Duck, wantUser: false, wantSize: true, wantFKs: true, wantPKIndex: false},
		// Databricks has no indexes: its PK and FK are informational
		// constraints. It reports no size: information_schema has none, and
		// a DESCRIBE DETAIL per table would add a statement per table to
		// inspect.
		{handle: sakila.DBX, wantUser: true, wantSize: false, wantFKs: true, wantPKIndex: false},
		// Cassandra finds a row by its primary key without an index, and has no
		// foreign keys. It doesn't report the size of a table on every node.
		{handle: sakila.Cass, wantUser: true, wantSize: false, wantFKs: false, wantPKIndex: false},
		// BigQuery has no server properties and no indexes: its keys are
		// informational constraints. sq reports neither the login's user nor the
		// size of the dataset, only that of each table.
		{handle: sakila.BQ, wantUser: false, wantSize: false, wantFKs: true, wantPKIndex: false},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			t.Parallel()

			th, _, _, grip, _ := testh.NewWith(t, tc.handle)
			md, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotNil(t, md)

			// Always-populated fields.
			require.NotEmpty(t, md.Handle, "Handle")
			require.NotEmpty(t, md.Location.Reveal(), "Location")
			require.NotEmpty(t, md.Driver, "Driver")
			require.NotEmpty(t, md.DBDriver, "DBDriver")
			require.NotEmpty(t, md.Name, "Name")
			require.NotEmpty(t, md.FQName, "FQName")
			require.NotEmpty(t, md.Schema, "Schema")
			require.NotEmpty(t, md.Catalog, "Catalog")
			require.NotEmpty(t, md.DBProduct, "DBProduct")
			if slices.Contains(sakila.Versionless(), tc.handle) {
				require.Empty(t, md.DBVersion, "DBVersion")
				require.Empty(t, md.DBSemver, "DBSemver")
			} else {
				require.NotEmpty(t, md.DBVersion, "DBVersion")
			}
			require.NotEmpty(t, md.Tables, "Tables")
			require.Positive(t, md.TableCount, "TableCount")
			// SAKILA includes views on every supported driver except where the
			// upstream image omits them; assert non-zero where applicable.
			if tc.handle != sakila.Cass {
				require.NotZero(t, md.ViewCount, "ViewCount")
			}

			if tc.wantUser {
				require.NotEmpty(t, md.User, "User")
			}
			if tc.wantSize {
				require.NotNil(t, md.Size, "Size")
				require.Positive(t, *md.Size, "Size")
			}
			require.Empty(t, md.DBProperties, "DBProperties is loaded by inspect")
			wantSemver := md.DBSemver
			if tc.handle == sakila.RQ {
				require.NotNil(t, md.DBDialect)
				require.Equal(t, "SQLite", md.DBDialect.Name)
				require.NotEmpty(t, md.DBDialect.Semver)
				wantSemver = md.DBDialect.Semver
			} else {
				require.Nil(t, md.DBDialect)
			}
			if wantSemver != "" {
				gotSemver, semverErr := grip.DBSemver(th.Context)
				require.NoError(t, semverErr)
				require.Equal(t, wantSemver, gotSemver)
			}

			// Per-table invariants. Every table/view returned from
			// SourceMetadata should carry the always-populated fields below
			// regardless of driver — these are the columns users see in
			// `sq inspect` and rely on for cross-source operations.
			for _, tbl := range md.Tables {
				require.NotEmpty(t, tbl.Name, "Table.Name on %s", tc.handle)
				if testh.IsScratchTableName(tbl.Name) {
					// Another test may drop its scratch table during inspect.
					continue
				}
				require.NotEmpty(t, tbl.FQName, "Table.FQName on %s.%s", tc.handle, tbl.Name)
				require.NotEmpty(t, tbl.TableType, "Table.TableType on %s.%s", tc.handle, tbl.Name)
				require.NotEmpty(t, tbl.DBTableType, "Table.DBTableType on %s.%s", tc.handle, tbl.Name)
				require.NotNil(t, tbl.Columns, "Table.Columns on %s.%s", tc.handle, tbl.Name)
			}

			if tc.wantPKIndex {
				// Most SAKILA drivers create a PK-backing index that
				// surfaces in duckdb-style catalog views as a regular
				// Index entry. Verify Table.Indexes includes it.
				// DuckDB intentionally doesn't expose PK-backing indexes
				// in duckdb_indexes(), so this assertion is gated.
				language := findTable(md.Tables, "language")
				require.NotNil(t, language, "language table missing from %s", tc.handle)
				require.NotEmpty(t, language.Indexes,
					"language.Indexes should be populated on %s", tc.handle)
				var langPK *metadata.Index
				for _, idx := range language.Indexes {
					if idx.Primary {
						langPK = idx
						break
					}
				}
				require.NotNil(t, langPK,
					"language should have a Primary index on %s", tc.handle)
				require.True(t, langPK.Unique, "PK index must be unique on %s", tc.handle)
				require.Equal(t, []string{"language_id"}, lowerAll(langPK.Columns),
					"language PK index covers language_id on %s", tc.handle)
			}

			if tc.wantFKs {
				// sakila.film.language_id references sakila.language.language_id
				// across every supported SQL source, making it the canonical
				// FK-coverage smoke check.
				film := findTable(md.Tables, sakila.TblFilm)
				require.NotNil(t, film, "film table missing from %s metadata", tc.handle)
				langFK := findOutgoingFK(film, "language_id")
				require.NotNil(t, langFK, "film.language_id outgoing FK missing on %s", tc.handle)
				require.Equal(t, "language", strings.ToLower(langFK.RefTable),
					"film.language_id should reference language on %s", tc.handle)
				require.Equal(t, []string{"language_id"},
					lowerAll(langFK.RefColumns),
					"film.language_id ref columns on %s", tc.handle)

				// Incoming back-reference on language.
				language := findTable(md.Tables, "language")
				require.NotNil(t, language, "language table missing from %s metadata", tc.handle)
				require.NotEmpty(t, language.FK.Incoming,
					"language.FK.Incoming should include the film FK on %s", tc.handle)
			}
		})
	}
}

// findTable returns the table whose Name matches name (case-insensitive,
// since Oracle reports identifiers in upper case while other drivers
// preserve case). Returns nil if no match.
func findTable(tables []*metadata.Table, name string) *metadata.Table {
	want := strings.ToLower(name)
	for _, tbl := range tables {
		if strings.ToLower(tbl.Name) == want {
			return tbl
		}
	}
	return nil
}

// findOutgoingFK returns the first single-column outgoing FK on tbl
// whose referencing column matches colName (case-insensitive), or nil.
func findOutgoingFK(tbl *metadata.Table, colName string) *metadata.ForeignKey {
	if tbl.FK == nil {
		return nil
	}
	want := strings.ToLower(colName)
	for _, fk := range tbl.FK.Outgoing {
		if len(fk.Columns) == 1 && strings.ToLower(fk.Columns[0]) == want {
			return fk
		}
	}
	return nil
}

// lowerAll returns a copy of ss with every element lower-cased. Used to
// normalize identifier casing across drivers (Oracle returns upper case).
func lowerAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.ToLower(s)
	}
	return out
}

func TestSQLDriver_SchemaExists(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		handle string
		schema string
		wantOK bool
	}{
		{handle: sakila.SL3, schema: "main", wantOK: true},
		{handle: sakila.SL3, schema: "", wantOK: false},
		{handle: sakila.SL3, schema: "not_exist", wantOK: false},
		{handle: sakila.Pg, schema: "public", wantOK: true},
		{handle: sakila.Pg, schema: "information_schema", wantOK: true},
		{handle: sakila.Pg, schema: "not_exist", wantOK: false},
		{handle: sakila.Pg, schema: "", wantOK: false},
		{handle: sakila.My, schema: "sakila", wantOK: true},
		{handle: sakila.My, schema: "", wantOK: false},
		{handle: sakila.My, schema: "not_exist", wantOK: false},
		{handle: sakila.Maria, schema: "sakila", wantOK: true},
		{handle: sakila.Maria, schema: "", wantOK: false},
		{handle: sakila.Maria, schema: "not_exist", wantOK: false},
		{handle: sakila.MS, schema: "dbo", wantOK: true},
		{handle: sakila.MS, schema: "sys", wantOK: true},
		{handle: sakila.MS, schema: "INFORMATION_SCHEMA", wantOK: true},
		{handle: sakila.MS, schema: "", wantOK: false},
		{handle: sakila.MS, schema: "not_exist", wantOK: false},
		{handle: sakila.CH, schema: "sakila", wantOK: true},
		{handle: sakila.CH, schema: "", wantOK: false},
		{handle: sakila.CH, schema: "not_exist", wantOK: false},
		{handle: sakila.Ora, schema: "sakila", wantOK: true},
		{handle: sakila.Ora, schema: "", wantOK: false},
		{handle: sakila.Ora, schema: "not_exist", wantOK: false},
		{handle: sakila.Cass, schema: "sakila", wantOK: true},
		{handle: sakila.Cass, schema: "system_views", wantOK: true},
		{handle: sakila.Cass, schema: "", wantOK: false},
		{handle: sakila.Cass, schema: "not_exist", wantOK: false},
		{handle: sakila.DBX, schema: "sakila", wantOK: true},
		{handle: sakila.DBX, schema: "information_schema", wantOK: true},
		{handle: sakila.DBX, schema: "", wantOK: false},
		{handle: sakila.DBX, schema: "not_exist", wantOK: false},
		{handle: sakila.BQ, schema: bqDataset, wantOK: true},
		{handle: sakila.BQ, schema: "", wantOK: false},
		{handle: sakila.BQ, schema: "not_exist", wantOK: false},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.handle, tc.schema, tc.wantOK), func(t *testing.T) {
			t.Parallel()

			th, _, drvr, _, db := testh.NewWith(t, tc.handle)
			ok, err := drvr.SchemaExists(th.Context, db, resolveHosted(th, tc.schema))
			require.NoError(t, err)
			require.Equal(t, tc.wantOK, ok)
		})
	}
}

func TestSQLDriver_CatalogExists(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		handle  string
		catalog string
		wantOK  bool
		wantErr bool
	}{
		{handle: sakila.SL3, catalog: "default", wantOK: true},
		{handle: sakila.SL3, catalog: "not_exist", wantOK: false},
		{handle: sakila.SL3, catalog: "", wantOK: false},
		{handle: sakila.RQ, catalog: "default", wantOK: true},
		{handle: sakila.RQ, catalog: "not_exist", wantOK: false},
		{handle: sakila.RQ, catalog: "", wantOK: false},
		{handle: sakila.Pg, catalog: "sakila", wantOK: true},
		{handle: sakila.Pg, catalog: "postgres", wantOK: true},
		{handle: sakila.Pg, catalog: "not_exist", wantOK: false},
		{handle: sakila.Pg, catalog: "", wantOK: false},
		{handle: sakila.My, catalog: "def", wantOK: true},
		{handle: sakila.My, catalog: "not_exist", wantOK: false},
		{handle: sakila.My, catalog: "", wantOK: false},
		{handle: sakila.Maria, catalog: "def", wantOK: true},
		{handle: sakila.Maria, catalog: "not_exist", wantOK: false},
		{handle: sakila.Maria, catalog: "", wantOK: false},
		{handle: sakila.MS, catalog: "sakila", wantOK: true},
		{handle: sakila.MS, catalog: "model", wantOK: true},
		{handle: sakila.MS, catalog: "not_exist", wantOK: false},
		{handle: sakila.MS, catalog: "", wantOK: false},
		{handle: sakila.CH, catalog: "sakila", wantOK: true},
		{handle: sakila.CH, catalog: "system", wantOK: true},
		{handle: sakila.CH, catalog: "not_exist", wantOK: false},
		{handle: sakila.CH, catalog: "", wantOK: false},
		{handle: sakila.Ora, catalog: "SAKILA", wantOK: true},
		{handle: sakila.Ora, catalog: "sakila", wantOK: true},
		{handle: sakila.Ora, catalog: "not_exist", wantOK: false},
		{handle: sakila.Ora, catalog: "", wantOK: false},
		{handle: sakila.DBX, catalog: dbxCatalog, wantOK: true},
		{handle: sakila.DBX, catalog: "not_exist", wantOK: false},
		{handle: sakila.DBX, catalog: "", wantOK: false},
		{handle: sakila.BQ, catalog: bqProject, wantOK: true},
		{handle: sakila.BQ, catalog: "not_exist", wantOK: false},
		{handle: sakila.BQ, catalog: "", wantOK: false},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.handle, tc.catalog, tc.wantOK), func(t *testing.T) {
			t.Parallel()

			th, _, drvr, _, db := testh.NewWith(t, tc.handle)
			tc.catalog = resolveHosted(th, tc.catalog)

			ok, err := drvr.CatalogExists(th.Context, db, tc.catalog)
			require.Equal(t, tc.wantOK, ok)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDriverCreateDropSchema(t *testing.T) {
	testCases := []struct {
		handle        string
		defaultSchema string
	}{
		{sakila.SL3, "main"},
		{sakila.Pg, "public"},
		{sakila.My, "sakila"},
		{sakila.Maria, "sakila"},
		{sakila.MS, "dbo"},
		// Note: ClickHouse is tested separately in
		// drivers/clickhouse because CopyTable returns
		// dialect.RowsAffectedUnsupported (-1) instead of
		// the actual row count.
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			th, src, drvr, _, db := testh.NewWith(t, tc.handle)
			ctx := th.Context

			conn, err := db.Conn(th.Context)
			require.NoError(t, err)
			t.Cleanup(func() {
				assert.NoError(t, conn.Close())
			})

			gotSchema1, err := drvr.CurrentSchema(ctx, conn)
			require.NoError(t, err)
			require.Equal(t, tc.defaultSchema, gotSchema1)

			newSchema := "test_schema_" + stringz.Uniq8()

			err = drvr.CreateSchema(ctx, conn, newSchema)
			require.NoError(t, err)

			t.Cleanup(func() {
				err = drvr.DropSchema(ctx, conn, newSchema)
				assert.NoError(t, err)
			})

			schemaNames, err := drvr.ListSchemas(ctx, conn)
			require.NoError(t, err)
			require.Contains(t, schemaNames, tc.defaultSchema)
			require.Contains(t, schemaNames, newSchema)

			destTblFQ := tablefq.T{Schema: newSchema, Table: stringz.UniqTableName("actor2")}
			srcTblFQ := tablefq.New(sakila.TblActor)
			copied, err := drvr.CopyTable(ctx, conn, srcTblFQ, destTblFQ, true)
			require.NoError(t, err)
			require.Equal(t, int64(sakila.TblActorCount), copied)

			q := fmt.Sprintf("SELECT * FROM %s.%s", destTblFQ.Schema, destTblFQ.Table)
			sink, err := th.QuerySQL(src, conn, q)
			require.NoError(t, err)
			require.Equal(t, int64(sakila.TblActorCount), int64(len(sink.Recs)))

			// Do a second copy for good measure. We want to verify that CopyTable works
			// even on the non-default schema (this could probably be its own test).
			destTblFQ2 := tablefq.T{Schema: newSchema, Table: stringz.UniqSuffix("actor3_")}
			copied, err = drvr.CopyTable(ctx, conn, destTblFQ, destTblFQ2, true)
			require.NoError(t, err)
			require.Equal(t, int64(sakila.TblActorCount), copied)

			q = fmt.Sprintf("SELECT * FROM %s.%s", destTblFQ2.Schema, destTblFQ2.Table)
			sink, err = th.QuerySQL(src, conn, q)
			require.NoError(t, err)
			require.Equal(t, int64(sakila.TblActorCount), int64(len(sink.Recs)))
		})
	}
}

// TestDriverCreateDropSchema_Numeric tests creating and dropping schemas
// with numeric and numeric-prefixed names. This validates that the grammar
// changes in PR #515 (issue #470) work correctly across all SQL drivers.
// See: https://github.com/neilotoole/sq/issues/470
func TestDriverCreateDropSchema_Numeric(t *testing.T) {
	// Test cases for numeric and numeric-prefixed schema names.
	// These names require proper quoting in SQL generation.
	numericSchemas := []struct {
		name   string // test name
		schema string // schema name to create
	}{
		{"pure_zero", "0"},
		{"pure_numeric", "12345"},
		{"numeric_prefixed", "123abc"},
		{"numeric_with_underscore", "456_test"},
		{"numeric_long", "9876543210"},
		{"numeric_mixed", "0a1b2c"},
		// Test leading zeros (issue #470)
		{"leading_zeros_short", "007"},
		{"leading_zeros_long", "00123"},
		{"leading_zeros_many", "000000"},
	}

	// Drivers that support schema creation.
	driverCases := []struct {
		handle        string
		defaultSchema string
	}{
		{sakila.Pg, "public"},
		{sakila.My, "sakila"},
		{sakila.Maria, "sakila"},
		{sakila.MS, "dbo"},
		// Note: SQLite doesn't support CREATE SCHEMA in the traditional sense.
	}

	for _, dc := range driverCases {
		t.Run(dc.handle, func(t *testing.T) {
			th, src, drvr, _, db := testh.NewWith(t, dc.handle)
			ctx := th.Context

			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() {
				assert.NoError(t, conn.Close())
			})

			for _, nc := range numericSchemas {
				t.Run(nc.name, func(t *testing.T) {
					// Make schema name unique to avoid conflicts.
					schemaName := nc.schema + "_" + stringz.Uniq8()

					// Create the numeric schema.
					err := drvr.CreateSchema(ctx, conn, schemaName)
					require.NoError(t, err, "CreateSchema(%q) should succeed", schemaName)

					t.Cleanup(func() {
						dropErr := drvr.DropSchema(ctx, conn, schemaName)
						assert.NoError(t, dropErr, "DropSchema(%q) cleanup should succeed", schemaName)
					})

					// Verify schema exists.
					exists, err := drvr.SchemaExists(ctx, conn, schemaName)
					require.NoError(t, err, "SchemaExists(%q) should not error", schemaName)
					require.True(t, exists, "SchemaExists(%q) should return true", schemaName)

					// Verify schema appears in list.
					schemaNames, err := drvr.ListSchemas(ctx, conn)
					require.NoError(t, err, "ListSchemas should not error")
					require.Contains(t, schemaNames, schemaName,
						"ListSchemas should contain %q", schemaName)

					// Copy a table into the numeric schema.
					destTblFQ := tablefq.T{Schema: schemaName, Table: stringz.UniqTableName("actor")}
					srcTblFQ := tablefq.New(sakila.TblActor)
					copied, err := drvr.CopyTable(ctx, conn, srcTblFQ, destTblFQ, true)
					require.NoError(t, err, "CopyTable to numeric schema should succeed")
					require.Equal(t, int64(sakila.TblActorCount), copied,
						"CopyTable should copy all rows")

					// Query the table in the numeric schema.
					// The schema name must be properly quoted in the SQL.
					q := fmt.Sprintf("SELECT * FROM %s.%s",
						drvr.Dialect().Enquote(destTblFQ.Schema),
						drvr.Dialect().Enquote(destTblFQ.Table))
					sink, err := th.QuerySQL(src, conn, q)
					require.NoError(t, err, "Query in numeric schema should succeed")
					require.Equal(t, int64(sakila.TblActorCount), int64(len(sink.Recs)),
						"Query should return all rows")
				})
			}
		})
	}
}

func TestSQLDriver_ErrWrap_IsErrNotExist(t *testing.T) {
	for _, h := range sakila.SQLAll() {
		t.Run(h, func(t *testing.T) {
			th, _, _, _, _ := testh.NewWith(t, h)
			_, err := th.QuerySLQ(h+".does_not_exist", nil)
			require.Error(t, err)
			require.True(t, errz.Has[*driver.NotExistError](err))
		})
	}
}

// TestSQLDriver_TableMetadata_NotExist verifies that, on every SQL driver,
// reading the metadata of a table that doesn't exist fails with a
// driver.NotExistError. Its Name is set only by drivers whose lookup matches
// names at least as broadly as the engine resolves them: DuckDB's lookup is
// exact but DuckDB ignores case, and Oracle's upper-cases the name, so those
// leave it empty, as does MySQL, whose error isn't parsed. See #1568.
func TestSQLDriver_TableMetadata_NotExist(t *testing.T) {
	const tbl = "does_not_exist"
	wantName := map[string]string{
		sakila.SL3: tbl,
		sakila.RQ:  tbl,
		sakila.Pg:  tbl,
		sakila.MS:  tbl,
		sakila.CH:  tbl,

		sakila.Cass: tbl,
	}

	for _, h := range sakila.SQLAll() {
		t.Run(h, func(t *testing.T) {
			th := testh.New(t)
			grip := th.Open(th.Source(h))
			for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
				_, err := grip.TableMetadata(th.Context, tbl, counts)
				require.Error(t, err)
				nfe, ok := errz.As[*driver.NotExistError](err)
				require.True(t, ok, "want driver.NotExistError, got: %v", err)
				require.Equal(t, wantName[h], nfe.Name)
			}
		})
	}

	// DuckDB resolves "ACTOR" to the existing table actor, even though its
	// catalog lookup is exact: the lookup's not-found isn't a NotExistError,
	// because a query finds the table.
	t.Run("duckdb_case", func(t *testing.T) {
		th := testh.New(t)
		grip := th.Open(th.Source(sakila.Duck))
		for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
			_, err := grip.TableMetadata(th.Context, "ACTOR", counts)
			require.Error(t, err)
			require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
		}
	})

	// A not-found lookup is confirmed by querying the table as a query
	// against the source does, with the overrides. With each override below, a
	// missing table is a NotExistError: one that names the current schema, in
	// any case, or a schema that doesn't exist, or a catalog override alone.
	// ClickHouse and Oracle don't open a source whose schema doesn't exist.
	// On DuckDB, an override that makes the table's two-part name ambiguous is
	// an exception, tested in the DuckDB driver.
	for _, h := range []string{sakila.Duck, sakila.CH, sakila.Ora, sakila.MS} {
		t.Run(h+"_schema_override", func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(h)

			// Open read-only: Windows doesn't allow a DuckDB file to be
			// opened read-write more than once.
			open := func(src *source.Source) driver.Grip {
				grip, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
				require.NoError(t, err)
				return grip
			}

			grip := open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			current, err := grip.SQLDriver().CurrentSchema(th.Context, db)
			require.NoError(t, err)

			overrides := []string{
				current,
				strings.ToLower(current),
				strings.ToUpper(current),
				"sq_no_such_schema",
			}
			for i, override := range overrides {
				src2 := src.Clone()
				src2.Handle = src.Handle + "_override_" + strconv.Itoa(i)
				src2.Schema = override
				th.Add(src2)

				exists, err := grip.SQLDriver().SchemaExists(th.Context, db, override)
				require.NoError(t, err)
				if !exists && (h == sakila.CH || h == sakila.Ora) {
					// These apply the override to the connection, as MySQL
					// does, so the source can't be opened. See #1744.
					_, err = th.Grips().Open(th.Context, src2, driver.ModeReadOnly)
					require.Error(t, err)
					continue
				}

				_, err = open(src2).TableMetadata(th.Context, tbl, driver.WithRowCounts)
				require.Error(t, err)
				require.True(t, errz.Has[*driver.NotExistError](err),
					"override %q, current %q: %v", override, current, err)
			}

			// A catalog override without a schema override. A query names
			// the table as catalog.table on a driver with catalogs that
			// stays in the source's database, and leaves the catalog out on
			// a driver without catalogs or one that connects to the catalog.
			catalog := current
			if grip.SQLDriver().Dialect().Catalog {
				catalog, err = grip.SQLDriver().CurrentCatalog(th.Context, db)
				require.NoError(t, err)
			}
			src2 := src.Clone()
			src2.Handle = src.Handle + "_catalog_only"
			src2.Catalog = catalog
			th.Add(src2)
			_, err = open(src2).TableMetadata(th.Context, tbl, driver.WithRowCounts)
			require.True(t, errz.Has[*driver.NotExistError](err), "catalog %q: %v", catalog, err)
		})
	}
}

// A table in the login's schema must not hide a miss in the selected schema.
func TestSQLDriver_TableMetadata_SchemaOverrideMissing(t *testing.T) {
	for _, tc := range []struct{ handle, schema string }{
		{sakila.Ora, "SYSTEM"},
		{sakila.MS, "sys"},
	} {
		t.Run(tc.handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(tc.handle).Clone()
			src.Handle += "_other"
			src.Schema = tc.schema
			th.Add(src)

			_, err := th.QuerySLQ(src.Handle+".actor", nil)
			require.True(t, errz.Has[*driver.NotExistError](err), "query: %v", err)
			_, err = th.Open(src).TableMetadata(th.Context, sakila.TblActor, driver.WithRowCounts)
			require.True(t, errz.Has[*driver.NotExistError](err), "metadata: %v", err)
		})
	}
}

// TestSQLDriver_TableMetadata_QueryableNotInCatalog verifies that, on DuckDB,
// SQL Server and Oracle, reading the metadata of something that a query can
// read, but that the driver's metadata lookup doesn't find, isn't a
// driver.NotExistError. Otherwise sq diff would treat it as an absent table.
// Such objects include synonyms on SQL Server and Oracle, and DuckDB's
// internal views. See #1568.
func TestSQLDriver_TableMetadata_QueryableNotInCatalog(t *testing.T) {
	for _, h := range []string{sakila.MS, sakila.Ora} {
		t.Run(h+"_synonym", func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(h)
			syn := stringz.UniqTableName("synonym")
			th.ExecSQL(src, "CREATE SYNONYM "+syn+" FOR "+sakila.TblActor)
			t.Cleanup(func() { th.ExecSQL(src, "DROP SYNONYM "+syn) })

			sink, err := th.QuerySLQ(src.Handle+"."+syn+" | count", nil)
			require.NoError(t, err)
			require.EqualValues(t, sakila.TblActorCount, sink.Recs[0][0])

			_, err = th.Open(src).TableMetadata(th.Context, syn, driver.WithRowCounts)
			require.Error(t, err)
			require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
		})
	}

	testCases := []struct {
		handle string
		tbl    string
	}{
		// DUAL is one of Oracle's public synonyms.
		{sakila.Ora, "dual"},
		// duckdb_tables is one of DuckDB's internal views.
		{sakila.Duck, "duckdb_tables"},
	}
	for _, tc := range testCases {
		t.Run(tc.handle+"_"+tc.tbl, func(t *testing.T) {
			th := testh.New(t)
			grip, err := th.Grips().Open(th.Context, th.Source(tc.handle), driver.ModeReadOnly)
			require.NoError(t, err)
			_, err = grip.TableMetadata(th.Context, tc.tbl, driver.WithRowCounts)
			require.Error(t, err)
			require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
		})
	}
}

// TestSQLDriver_TableMetadata_NotARelation verifies that, on Oracle, a name
// that resolves to something a query can't read as a table, such as the
// public synonym JOB for a type, is a driver.NotExistError: there's no table
// of that name. See #1568.
func TestSQLDriver_TableMetadata_NotARelation(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Ora)
	_, err := th.Open(src).TableMetadata(th.Context, "job", driver.WithRowCounts)
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)

	// A query fails as not found too, so sq diff --data agrees.
	_, err = th.QuerySLQ(src.Handle+".job", nil)
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
}

// TestSQLDriver_TableMetadata_SchemaOverrideFound verifies that, on
// ClickHouse, TableMetadata searches the source's database override, as a
// query against the source does. The override names the system database,
// which every ClickHouse server has.
func TestSQLDriver_TableMetadata_SchemaOverrideFound(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH).Clone()
	src.Handle += "_system"
	src.Schema = "system"
	th.Add(src)

	md, err := th.Open(src).TableMetadata(th.Context, "one", driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, "system.one", md.FQName)
}

// Unqualified DUAL resolves through a public synonym. The table itself
// belongs to SYS, which the schema override selects.
func TestSQLDriver_TableMetadata_OracleOwner(t *testing.T) {
	for _, tc := range []struct{ schema, table, column string }{
		{"sys", "dual", "DUMMY"},
		{"", "actor", "ACTOR_ID"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Ora).Clone()
			src.Handle += "_owner"
			src.Schema = tc.schema
			src.Catalog = "SYSTEM" // SLQ ignores catalogs on Oracle (#1770).
			th.Add(src)

			md, err := th.Open(src).TableMetadata(th.Context, tc.table, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotNil(t, md.Column(tc.column))
			sink, err := th.QuerySLQ(src.Handle+"."+tc.table+" | count", nil)
			require.NoError(t, err)
			require.EqualValues(t, md.RowCount, sink.Recs[0][0])
		})
	}
}

// TestGrip_QualifyTable checks the name that a query uses for a table, given the
// source's overrides. The overrides name the source's own schema and catalog, so
// that every engine can open it, and a query can find the table.
func TestGrip_QualifyTable(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, handle)
			schma, err := drvr.CurrentSchema(th.Context, db)
			require.NoError(t, err)

			// A database without catalogs must ignore the override.
			dia, catalog := drvr.Dialect(), "fake_catalog"
			if dia.Catalog {
				catalog, err = drvr.CurrentCatalog(th.Context, db)
				require.NoError(t, err)
			}
			wantCatalog := catalog
			if !dia.Catalog {
				wantCatalog = ""
			}
			tbl := sakila.TblActor
			catalogOnly := tablefq.New(tbl)
			if src.Type() == drivertype.DuckDB {
				// It isn't connected to the catalog, and could take CATALOG.TABLE to
				// be SCHEMA.TABLE.
				catalogOnly = tablefq.T{Catalog: catalog, Schema: "main", Table: tbl}
			}

			for _, tc := range []struct {
				name, catalog, schema string
				want                  tablefq.T
			}{
				{name: "none", want: tablefq.New(tbl)},
				{name: "schema", schema: schma, want: tablefq.T{Schema: schma, Table: tbl}},
				{name: "catalog", catalog: catalog, want: catalogOnly},
				{
					name: "both", catalog: catalog, schema: schma,
					want: tablefq.T{Catalog: wantCatalog, Schema: schma, Table: tbl},
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					src := src.Clone()
					src.Handle += "_" + tc.name
					src.Catalog, src.Schema = tc.catalog, tc.schema
					th.Add(src)
					grip := th.Open(src)
					require.Equal(t, tc.want, grip.QualifyTable(tbl))

					// The arg isn't parsed.
					require.Equal(t, "main.actor", grip.QualifyTable("main.actor").Table)
				})
			}
		})
	}
}

// TestDefaultQualifyTable covers the drivers whose databases need a server.
func TestDefaultQualifyTable(t *testing.T) {
	for _, tc := range []struct {
		catalog, schema string
		hasCatalogs     bool
		want            tablefq.T
	}{
		{want: tablefq.T{Table: "t"}},
		{schema: "s", want: tablefq.T{Schema: "s", Table: "t"}},
		{catalog: "c", want: tablefq.T{Table: "t"}},
		{catalog: "c", schema: "s", want: tablefq.T{Schema: "s", Table: "t"}},
		{hasCatalogs: true, want: tablefq.T{Table: "t"}},
		{hasCatalogs: true, schema: "s", want: tablefq.T{Schema: "s", Table: "t"}},
		// The name c.t would be read as SCHEMA.TABLE.
		{hasCatalogs: true, catalog: "c", want: tablefq.T{Table: "t"}},
		{hasCatalogs: true, catalog: "c", schema: "s", want: tablefq.T{Catalog: "c", Schema: "s", Table: "t"}},
	} {
		src := &source.Source{Catalog: tc.catalog, Schema: tc.schema}
		require.Equal(t, tc.want, driver.DefaultQualifyTable(src, dialect.Dialect{Catalog: tc.hasCatalogs}, "t"))
	}
}

// TestConfirmNotExist_catalogUnsupported verifies that ConfirmNotExist
// leaves the source's catalog out of the table name on a driver whose SQL
// can't qualify a name with a catalog, as a query against the source does.
// See #1748.
func TestConfirmNotExist_catalogUnsupported(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3).Clone()
	src.Catalog = "fake_catalog"
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	lookupErr := driver.NewNotExistError(errz.New("not found"), sakila.TblActor)
	err = driver.ConfirmNotExist(th.Context, grip.SQLDriver(), db, grip.QualifyTable(sakila.TblActor), lookupErr)
	require.Error(t, err)
	require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
	require.Contains(t, err.Error(), "can be queried")
}

// TestConfirmNotExist_catalogConnect verifies that, on Postgres and SQL
// Server, which connect to the source's catalog override, ConfirmNotExist
// leaves a catalog with no schema out of the table name, as a query against
// the source does. Otherwise it would name the table catalog.table, which
// those databases read as schema.table. See #1840.
func TestConfirmNotExist_catalogConnect(t *testing.T) {
	for _, h := range []string{sakila.Pg, sakila.MS} {
		t.Run(h, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(h).Clone()
			db, err := th.Open(src).DB(th.Context)
			require.NoError(t, err)
			catalog, err := th.SQLDriverFor(src).CurrentCatalog(th.Context, db)
			require.NoError(t, err)

			src.Handle += "_catalog_only"
			src.Catalog = catalog
			th.Add(src)
			grip := th.Open(src)
			db, err = grip.DB(th.Context)
			require.NoError(t, err)

			lookupErr := driver.NewNotExistError(errz.New("not found"), sakila.TblActor)
			err = driver.ConfirmNotExist(th.Context, grip.SQLDriver(), db, grip.QualifyTable(sakila.TblActor), lookupErr)
			require.Error(t, err)
			require.False(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
			require.Contains(t, err.Error(), "can be queried")
		})
	}
}

// TestSQLDriver_TableMetadata_CatalogIgnored verifies that, on ClickHouse,
// whose SQL can't qualify a table name with a catalog, TableMetadata and a
// query agree that a table outside the source's database doesn't exist, when
// the source's catalog names that database. See #1748.
func TestSQLDriver_TableMetadata_CatalogIgnored(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH).Clone()
	src.Handle += "_catalog"
	src.Catalog = "system"
	th.Add(src)

	// "one" is in ClickHouse's system database, not the sakila database.
	_, err := th.Open(src).TableMetadata(th.Context, "one", driver.WithRowCounts)
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)

	_, err = th.QuerySLQ(src.Handle+".one", nil)
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
}

func TestMungeColNames(t *testing.T) {
	testCases := []struct {
		in   []string
		want []string
	}{
		{[]string{"a", "b", "c"}, []string{"a", "b", "c"}},
		{[]string{"a", "b", "a", "d"}, []string{"a", "b", "a_1", "d"}},
		{[]string{"a", "b", "a", "b", "d", "a"}, []string{"a", "b", "a_1", "b_1", "d", "a_2"}},
		// Case-insensitive duplicate detection: cross-source joins with
		// Oracle (UPPERCASE) on one side and another driver (lowercase)
		// on the other produce mixed-case column names. The munged form
		// preserves the original case but the disambiguation suffix is
		// applied as if names were case-folded.
		{[]string{"A", "a"}, []string{"A", "a_1"}},
		{[]string{"ID", "id", "Id"}, []string{"ID", "id_1", "Id_2"}},
		{
			[]string{"STORE_ID", "ADDRESS_ID", "address_id", "last_update", "LAST_UPDATE"},
			[]string{"STORE_ID", "ADDRESS_ID", "address_id_1", "last_update", "LAST_UPDATE_1"},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			ctx := options.NewContext(context.Background(), options.Options{})
			got, err := driver.MungeResultColNames(ctx, tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestEmptyDataError(t *testing.T) {
	var err error
	require.False(t, errz.Has[driver.EmptyDataError](err))
	require.False(t, errz.Has[driver.EmptyDataError](errz.New("huzzah")))

	var ede1 driver.EmptyDataError
	require.True(t, errz.Has[driver.EmptyDataError](ede1))

	var ede2 driver.EmptyDataError
	require.True(t, errors.As(ede1, &ede2))

	err = driver.NewEmptyDataError("huzzah")
	require.True(t, errz.Has[driver.EmptyDataError](err))
	err = fmt.Errorf("wrap me: %w", err)
	require.True(t, errz.Has[driver.EmptyDataError](err))

	err = driver.NewEmptyDataError("%s doesn't exist", "me")
	require.True(t, errz.Has[driver.EmptyDataError](err))
	require.Equal(t, "me doesn't exist", err.Error())
}

func TestNotExistError(t *testing.T) {
	var err error
	require.False(t, errz.Has[*driver.NotExistError](err))

	var nee1 *driver.NotExistError
	require.True(t, errz.Has[*driver.NotExistError](nee1))

	var nee2 *driver.NotExistError
	require.True(t, errors.As(nee1, &nee2))

	err = driver.NewNotExistError(errz.New("huzzah"), "")
	require.True(t, errz.Has[*driver.NotExistError](err))
	err = fmt.Errorf("wrap me: %w", err)
	require.True(t, errz.Has[*driver.NotExistError](err))

	// Name survives wrapping.
	err = driver.NewNotExistError(errz.New("no such table: t"), "t")
	err = fmt.Errorf("wrap me: %w", errz.Wrap(err, "more context"))
	nfe, ok := errz.As[*driver.NotExistError](err)
	require.True(t, ok)
	require.Equal(t, "t", nfe.Name)
	require.Nil(t, driver.NewNotExistError(nil, "t"))
}

// TestDriver_Open_PrimesDBSemver verifies that opening a SQL source primes the
// grip's server-version cache, so that the pipeline's render-time DBSemver read
// is a cache hit rather than a fresh round-trip (issue #1013). A cancelled
// context is used for the read: a primed cache returns without touching the
// server, whereas an unprimed one would attempt a query and fail on the ctx.
// An engine without a version returns an error, also without a round-trip.
func TestDriver_Open_PrimesDBSemver(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			_, _, _, grip, _ := testh.NewWith(t, handle)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			v, err := grip.DBSemver(ctx)
			if slices.Contains(sakila.Versionless(), handle) {
				require.ErrorIs(t, err, errors.ErrUnsupported)
				require.Empty(t, v)
				return
			}
			require.NoError(t, err, "DBSemver should be served from the cache primed at open")
			require.True(t, semver.IsValid(v), "expected a canonical semver, got %q", v)
		})
	}
}

// TestRegistry_DriverMetadata_ReadOnly verifies that every registered SQL
// driver, Databricks included, is writable, and that every document driver
// is read-only: writing to a document source would change only its ingest
// cache (gh1788).
func TestRegistry_DriverMetadata_ReadOnly(t *testing.T) {
	th := testh.New(t)
	mds := th.Registry().DriversMetadata()
	require.NotEmpty(t, mds)

	var foundDBX, foundCSV bool
	for _, md := range mds {
		switch md.Type { //nolint:exhaustive
		case drivertype.Databricks:
			foundDBX = true
		case drivertype.CSV:
			foundCSV = true
		}
		require.Equal(t, !md.IsSQL, md.ReadOnly, "driver %s", md.Type)
	}
	require.True(t, foundDBX)
	require.True(t, foundCSV)
}

// Names in test case tables that stand in for those of a hosted fixture, which
// can differ per test run. See resolveHosted.
const (
	dbxCatalog = "{dbx_catalog}" // The catalog of @sakila_dbx.
	bqProject  = "{bq_project}"  // The project of @sakila_bq.
	bqDataset  = "{bq_dataset}"  // The dataset of @sakila_bq.
)

// resolveHosted returns the actual name that name stands in for, if it's one of
// dbxCatalog, bqProject and bqDataset, and otherwise name.
func resolveHosted(th *testh.Helper, name string) string {
	switch name {
	case dbxCatalog:
		return th.DBXCatalog()
	case bqProject:
		project, _ := th.BQDataset()
		return project
	case bqDataset:
		_, dataset := th.BQDataset()
		return dataset
	default:
		return name
	}
}
