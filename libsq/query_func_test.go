package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
)

const infoSchema = "information_schema"

// TestQuery_func tests miscellaneous functions that aren't
// tested elsewhere.
//
//nolint:exhaustive
func TestQuery_func(t *testing.T) {
	testCases := []queryTestCase{
		{
			name:    "max",
			in:      `@sakila | .actor | max(.actor_id)`,
			wantSQL: `SELECT max("actor_id") AS "max(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT max(`actor_id`) AS `max(.actor_id)` FROM `actor`",
				drivertype.ClickHouse: "SELECT max(`actor_id`) AS `max(.actor_id)` FROM `actor`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "max(.actor_id)"),
				assertSinkColInt(0, 200),
			},
		},
		{
			name:    "min",
			in:      `@sakila | .actor | min(.actor_id)`,
			wantSQL: `SELECT min("actor_id") AS "min(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT min(`actor_id`) AS `min(.actor_id)` FROM `actor`",
				drivertype.ClickHouse: "SELECT min(`actor_id`) AS `min(.actor_id)` FROM `actor`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "min(.actor_id)"),
				assertSinkColInt(0, 1),
			},
		},
		{
			name:    "avg",
			in:      `@sakila | .actor | avg(.actor_id)`,
			wantSQL: `SELECT avg("actor_id") AS "avg(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.Pg:         `SELECT CAST(avg("actor_id") AS DOUBLE PRECISION) AS "avg(.actor_id)" FROM "actor"`,
				drivertype.MySQL:      "SELECT CAST(avg(`actor_id`) AS DOUBLE) AS `avg(.actor_id)` FROM `actor`",
				drivertype.MSSQL:      `SELECT avg(CAST("actor_id" AS FLOAT)) AS "avg(.actor_id)" FROM "actor"`,
				drivertype.ClickHouse: "SELECT avg(`actor_id`) AS `avg(.actor_id)` FROM `actor`",
				drivertype.Oracle:     `SELECT CAST(avg("ACTOR_ID") AS BINARY_DOUBLE) AS "AVG(.ACTOR_ID)" FROM "ACTOR"`,
			},
			// mysql's override above is only correct on MySQL >= 8.0.17; below
			// that, avg() renders as "(avg(...) + 0e0)" (see render.go). Skip
			// the exact-SQL assertion on old MySQL rather than assert stale SQL.
			mysqlAvgVersionSQL: true,
			wantRecCount:       1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "avg(.actor_id)"),
				assertSinkColValue(0, float64(100.5)),
			},
		},
		{
			name:    "count_unique",
			in:      `@sakila | .actor | count_unique(.first_name)`,
			wantSQL: `SELECT count(DISTINCT "first_name") AS "count_unique(.first_name)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(DISTINCT `first_name`) AS `count_unique(.first_name)` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(DISTINCT `first_name`) AS `count_unique(.first_name)` FROM `actor`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "count_unique(.first_name)"),
				assertSinkColInt(0, 128),
			},
		},
		{
			// sum() over an integer column. Harmonized to decimal across all
			// drivers (issue #839): an exact integer sum is surfaced as a
			// decimal, not as int64/float64. The default sum("actor_id") form
			// covers SQLite (kind pinned at the driver layer) and DuckDB (native
			// decimal); the others cast to a decimal type.
			name:    "sum",
			in:      `@sakila | .actor | sum(.actor_id)`,
			wantSQL: `SELECT sum("actor_id") AS "sum(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.Pg:         `SELECT CAST(sum("actor_id") AS NUMERIC) AS "sum(.actor_id)" FROM "actor"`,
				drivertype.MySQL:      "SELECT CAST(sum(`actor_id`) AS DECIMAL(65, 30)) AS `sum(.actor_id)` FROM `actor`",
				drivertype.MSSQL:      `SELECT sum(CAST("actor_id" AS DECIMAL(38, 6))) AS "sum(.actor_id)" FROM "actor"`,
				drivertype.ClickHouse: "SELECT CAST(sum(`actor_id`) AS Nullable(Decimal(38, 6))) AS `sum(.actor_id)` FROM `actor`",
				drivertype.Oracle:     `SELECT CAST(sum("ACTOR_ID") AS NUMBER(38, 6)) AS "SUM(.ACTOR_ID)" FROM "ACTOR"`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "sum(.actor_id)"),
				assertSinkColDecimal(0, "20100", nil),
			},
		},
		{
			// sum() over a decimal column. Harmonized to decimal across all
			// drivers (issue #839). SQLite (and rqlite) compute the sum in
			// floating point internally, so they surface a drifted value
			// (67416.51000000001); the type choice unifies the kind but cannot
			// correct a value the engine already computed in float.
			name:    "sum_decimal",
			in:      `@sakila | .payment | sum(.amount)`,
			wantSQL: `SELECT sum("amount") AS "sum(.amount)" FROM "payment"`,
			override: driverMap{
				drivertype.Pg:         `SELECT CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment"`,
				drivertype.MySQL:      "SELECT CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment`",
				drivertype.MSSQL:      `SELECT sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment"`,
				drivertype.ClickHouse: "SELECT CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment`",
				drivertype.Oracle:     `SELECT CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT"`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "sum(.amount)"),
				assertSinkColDecimal(0, "67416.51", driverMap{
					// SQLite/rqlite compute the sum in float; the value drifts.
					drivertype.SQLite: "67416.51000000001",
					drivertype.Rqlite: "67416.51000000001",
				}),
			},
		},
		{
			// sum() over an empty result set must still surface as kind.Decimal
			// and not crash on the forced-decimal SQLite/rqlite scan path (where
			// the NULL scans into *decimal.NullDecimal) or on ClickHouse (whose
			// non-nullable Decimal cast is wrapped in Nullable for this reason).
			// The value is not asserted: most drivers return NULL for an empty
			// sum, but ClickHouse returns 0. See issue #839.
			name:         "sum_null",
			in:           `@sakila | .payment | where(.payment_id < 0) | sum(.amount)`,
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColKind(0, kind.Decimal),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

func TestQuery_func_schema(t *testing.T) {
	testCases := []queryTestCase{
		{
			name:         "sqlserver-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT SCHEMA_NAME() AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "dbo"),
			},
		},
		{
			name: "sqlserver-alt-no-change",
			// SQL Server doesn't support changing the schema on a per-connection
			// basis. So we expect the default schema to be returned.
			in: `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = infoSchema
			},
			wantSQL:      `SELECT SCHEMA_NAME() AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "dbo"),
			},
		},
		{
			name:         "postgres-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT current_schema() AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "public"),
			},
		},
		{
			name: "postgres-alt",
			in:   `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = infoSchema
			},
			wantSQL:      `SELECT current_schema() AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, infoSchema),
			},
		},
		{
			name:         "mysql-default",
			in:           `@sakila | schema()`,
			wantSQL:      "SELECT DATABASE() AS `schema()`",
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name: "mysql-alt",
			in:   `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = infoSchema
			},
			wantSQL:      "SELECT DATABASE() AS `schema()`",
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, infoSchema),
			},
		},
		{
			name:         "sqlite-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT (SELECT name FROM pragma_database_list ORDER BY seq limit 1) AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.SQLite},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "main"),
			},
		},
		{
			name:         "clickhouse-default",
			in:           `@sakila | schema()`,
			wantSQL:      "SELECT currentDatabase() AS `schema()`",
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name:         "oracle-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') AS "schema()" FROM DUAL`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

func TestQuery_func_catalog(t *testing.T) {
	testCases := []queryTestCase{
		{
			name:         "sqlserver-default",
			in:           `@sakila | catalog()`,
			wantSQL:      `SELECT DB_NAME() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name: "sqlserver-alt",
			in:   `@sakila | catalog()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Catalog = "model"
			},
			wantSQL:      `SELECT DB_NAME() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "model"),
			},
		},
		{
			name:         "postgres-default",
			in:           `@sakila | catalog()`,
			wantSQL:      `SELECT current_database() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name: "postgres-alt",
			in:   `@sakila | catalog()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Catalog = "postgres"
			},
			wantSQL:      `SELECT current_database() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "postgres"),
			},
		},
		{
			name:         "mysql",
			in:           `@sakila | catalog()`,
			wantSQL:      "SELECT (SELECT CATALOG_NAME FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = DATABASE() LIMIT 1) AS `catalog()`", //nolint:lll
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "def"),
			},
		},
		{
			name: "sqlite",
			in:   `@sakila | catalog()`,
			// SQLite doesn't support catalogs, so we (somewhat arbitrarily)
			// return the string "default". This behavior may change
			// upon feedback.
			wantSQL:      `SELECT (SELECT 'default') AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.SQLite},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "default"),
			},
		},
		{
			name:         "clickhouse",
			in:           `@sakila | catalog()`,
			wantSQL:      "SELECT currentDatabase() AS `catalog()`",
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name:         "oracle",
			in:           `@sakila | catalog()`,
			wantSQL:      `SELECT SYS_CONTEXT('USERENV', 'DB_NAME') AS "catalog()" FROM DUAL`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "SAKILA"),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:lll,exhaustive
func TestQuery_func_rownum(t *testing.T) {
	testCases := []queryTestCase{
		{
			name:    "plain",
			in:      `@sakila | .actor | rownum()`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY 1)) AS "rownum()" FROM "actor"`,
			override: driverMap{
				drivertype.MSSQL: `SELECT (row_number() OVER (ORDER BY (SELECT NULL))) AS "rownum()" FROM "actor"`,
				// We don't test the MySQL override because it uses a randomly generated variable value. E.g.
				//  SELECT (@row_number_dw5ch2ss:=@row_number_dw5ch2ss + 1) AS `rownum()` FROM `actor`
				drivertype.MySQL:      ``,
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY 1)) AS `rownum()` FROM `actor`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "rownum()"),
				assertSinkCellValue(0, 0, int64(1)),
				assertSinkCellValue(199, 0, int64(200)),
			},
		},
		{
			name:    "plus_1",
			in:      `@sakila | .actor | rownum() + 1`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY 1))+1 AS "rownum()+1" FROM "actor"`,
			override: driverMap{
				drivertype.MSSQL:      `SELECT (row_number() OVER (ORDER BY (SELECT NULL)))+1 AS "rownum()+1" FROM "actor"`,
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY 1))+1 AS `rownum()+1` FROM `actor`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "rownum()+1"),
				// rownum() as a direct result column is pinned to int (see the
				// "plain" case, which asserts int64). Here rownum() is inside an
				// arithmetic expression, which the pin does not reach, so on Oracle
				// the result surfaces as decimal; assertSinkCellInt accounts for that.
				assertSinkCellInt(0, 0, 2),
				assertSinkCellInt(199, 0, 201),
			},
		},
		{
			name:    "minus_1_alias",
			in:      `@sakila | .actor | (rownum()-1):zero_index`,
			wantSQL: `SELECT ((row_number() OVER (ORDER BY 1))-1) AS "zero_index" FROM "actor"`,
			override: driverMap{
				drivertype.MSSQL:      `SELECT ((row_number() OVER (ORDER BY (SELECT NULL)))-1) AS "zero_index" FROM "actor"`,
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT ((row_number() OVER (ORDER BY 1))-1) AS `zero_index` FROM `actor`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "zero_index"),
				assertSinkCellInt(0, 0, 0),
				assertSinkCellInt(199, 0, 199),
			},
		},
		{
			name:    "column_orderby",
			in:      `@sakila | .actor | rownum(), .actor_id | order_by(.actor_id)`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY "actor_id")) AS "rownum()", "actor_id" FROM "actor" ORDER BY "actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY `actor_id`)) AS `rownum()`, `actor_id` FROM `actor` ORDER BY `actor_id`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "rownum()"),
				assertSinkCellValue(0, 0, int64(1)),
				assertSinkCellValue(199, 0, int64(200)),
			},
		},
		{
			name:    "double_invocation",
			in:      `@sakila | .actor | rownum():index1, .actor_id, rownum():index2 | order_by(.actor_id)`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY "actor_id")) AS "index1", "actor_id", (row_number() OVER (ORDER BY "actor_id")) AS "index2" FROM "actor" ORDER BY "actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY `actor_id`)) AS `index1`, `actor_id`, (row_number() OVER (ORDER BY `actor_id`)) AS `index2` FROM `actor` ORDER BY `actor_id`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "index1"),
				assertSinkColName(2, "index2"),
				assertSinkCellValue(0, 0, int64(1)),
				assertSinkCellValue(0, 2, int64(1)),
				assertSinkCellValue(199, 0, int64(200)),
				assertSinkCellValue(199, 2, int64(200)),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
