package libsq_test

import (
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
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
				drivertype.Databricks: "SELECT CAST(sum(`actor_id`) AS DECIMAL(38, 6)) AS `sum(.actor_id)` FROM `actor`",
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
				drivertype.Databricks: "SELECT CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment`",
				drivertype.Oracle:     `SELECT CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT"`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "sum(.amount)"),
				assertSinkColDecimal(0, "67416.51", driverMap{
					// SQLite (and so rqlite) computes the sum in float; the
					// value drifts.
					drivertype.SQLite: "67416.51000000001",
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
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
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
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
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

// skipWithoutMySQLRowNumWindow skips cases that require window functions when
// the test source is an older MySQL or MariaDB server.
func skipWithoutMySQLRowNumWindow(_ queryTestCase, th *testh.Helper, qc *libsq.QueryContext) {
	th.T.Helper()
	src := qc.Collection.Active()
	if src.Type != drivertype.MySQL {
		return
	}
	minVersion := "v8.0.2"
	if src.Handle == sakila.Maria {
		minVersion = "v10.2.0"
	}
	if !th.DBSemverAtLeast(src.Handle, minVersion) {
		th.T.Skipf("rownum() window functions require server version %s or later", minVersion)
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
				// Servers without window functions use a randomly named session variable.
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
			// The order_by names the alias of a result column. A window
			// doesn't see the result columns' aliases, so it sorts on the
			// column that the alias selects.
			name:    "alias_orderby",
			in:      `@sakila | .actor | .actor_id:id, rownum():rn | order_by(.id-) | .[0:3]`,
			wantSQL: `SELECT "actor_id" AS "id", (row_number() OVER (ORDER BY "actor_id" DESC)) AS "rn" FROM "actor" ORDER BY "id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor_id` AS `id`, CAST(row_number() OVER (ORDER BY `actor_id` DESC) AS SIGNED) AS `rn` FROM `actor` ORDER BY `id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor_id` AS `id`, (row_number() OVER (ORDER BY `actor_id` DESC)) AS `rn` FROM `actor` ORDER BY `id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor_id" AS "id", (row_number() OVER (ORDER BY "actor_id" DESC)) AS "rn" FROM "actor" ORDER BY "id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR_ID" AS "ID", (row_number() OVER (ORDER BY "ACTOR_ID" DESC)) AS "RN" FROM "ACTOR" ORDER BY "ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			beforeRun:    skipWithoutMySQLRowNumWindow,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "198"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// The order_by names a constant alone. A window leaves a constant
			// out, since an integer there is a column's position, and falls
			// back to its default ordering.
			name:    "constant_alias_orderby",
			in:      `@sakila | .actor | 1:g, rownum():rn | order_by(.g) | .[0:3]`,
			wantSQL: `SELECT 1 AS "g", (row_number() OVER (ORDER BY 1)) AS "rn" FROM "actor" ORDER BY "g" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT 1 AS `g`, (row_number() OVER (ORDER BY 1)) AS `rn` FROM `actor` ORDER BY `g` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1 AS "g", (row_number() OVER (ORDER BY (SELECT NULL))) AS "rn" FROM "actor" ORDER BY "g" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1 AS "G", (row_number() OVER (ORDER BY 1)) AS "RN" FROM "ACTOR" ORDER BY "G" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "1"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// As above, for the alias of a computed column: the window sorts
			// on its expression. See #1653.
			name:    "computed_alias_orderby",
			in:      `@sakila | .actor | 1000-.actor_id:k, rownum():rn | order_by(.k) | .[0:3]`,
			wantSQL: `SELECT 1000-"actor_id" AS "k", (row_number() OVER (ORDER BY (1000-"actor_id"))) AS "rn" FROM "actor" ORDER BY "k" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`actor_id` AS `k`, CAST(row_number() OVER (ORDER BY (1000-`actor_id`)) AS SIGNED) AS `rn` FROM `actor` ORDER BY `k` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT 1000-`actor_id` AS `k`, (row_number() OVER (ORDER BY (1000-`actor_id`))) AS `rn` FROM `actor` ORDER BY `k` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1000-"actor_id" AS "k", (row_number() OVER (ORDER BY (1000-"actor_id"))) AS "rn" FROM "actor" ORDER BY "k" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"ACTOR_ID" AS "K", (row_number() OVER (ORDER BY (1000-"ACTOR_ID"))) AS "RN" FROM "ACTOR" ORDER BY "K" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			beforeRun:    skipWithoutMySQLRowNumWindow,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "800"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "802"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// As above, with the order_by before the projection.
			name: "computed_alias_orderby_before",
			in:   `@sakila | .actor | order_by(.k) | 1000-.actor_id:k, rownum():rn | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			beforeRun:    skipWithoutMySQLRowNumWindow,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "800"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "802"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			name:         "own_alias_orderby",
			in:           `@sakila | .actor | rownum():rn, .actor_id | order_by(.rn-) | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			beforeRun:    skipWithoutMySQLRowNumWindow,
			wantSQL:      "SELECT CAST(row_number() OVER () AS SIGNED) AS `rn`, `actor_id` FROM `actor` ORDER BY `rn` DESC LIMIT 3 OFFSET 0",
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellInt(0, 0, 200), assertSinkCellInt(1, 0, 199), assertSinkCellInt(2, 0, 198),
			},
		},
		{
			name:         "own_alias_orderby_with_input_key",
			in:           `@sakila | .actor | rownum():rn, .actor_id | order_by(.rn, .actor_id-) | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			beforeRun:    skipWithoutMySQLRowNumWindow,
			wantSQL:      "SELECT CAST(row_number() OVER (ORDER BY `actor_id` DESC) AS SIGNED) AS `rn`, `actor_id` FROM `actor` ORDER BY `rn`, `actor_id` DESC LIMIT 3 OFFSET 0",
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellInt(0, 0, 1), assertSinkCellInt(0, 1, 200),
				assertSinkCellInt(2, 0, 3), assertSinkCellInt(2, 1, 198),
			},
		},
		{
			name:         "own_alias_orderby_case_fold",
			in:           `@sakila | .actor | rownum():RN, .actor_id | order_by(.rn) | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellInt(0, 0, 1), assertSinkCellInt(2, 0, 3),
			},
		},
		{
			name:         "signed_arithmetic",
			in:           `@sakila | .actor | rownum()-2 | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			beforeRun:    skipWithoutMySQLRowNumWindow,
			wantSQL:      "SELECT CAST(row_number() OVER () AS SIGNED)-2 AS `rownum()-2` FROM `actor` LIMIT 3 OFFSET 0",
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellInt(0, 0, -1), assertSinkCellInt(2, 0, 1),
			},
		},
		{
			name:         "direct_where",
			in:           `@sakila | .actor | where(rownum() <= 3) | .actor_id`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 3,
		},
		{
			name:         "where_and_projection",
			in:           `@sakila | .actor | where(rownum() <= 3) | rownum():rn, .actor_id | order_by(.actor_id-)`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			beforeRun:    skipWithoutMySQLRowNumWindow,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellInt(0, 0, 1), assertSinkCellInt(0, 1, 200),
				assertSinkCellInt(1, 0, 2), assertSinkCellInt(1, 1, 199),
				assertSinkCellInt(2, 0, 3), assertSinkCellInt(2, 1, 198),
			},
		},
		{
			name:            "join_predicate",
			in:              `@sakila | .actor | join(.film_actor, .actor.actor_id == rownum()) | .actor.actor_id`,
			onlyFor:         []drivertype.Type{drivertype.MySQL},
			wantErrContains: "rownum() cannot be used in a join predicate",
		},
		{
			name:         "direct_having",
			in:           `@sakila | .actor | .actor_id | group_by(.actor_id) | having(rownum() <= 3)`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 3,
		},
		{
			name:         "having_alias",
			in:           `@sakila | .actor | .first_name, (rownum()+0):rn | group_by(.first_name) | having(.rn > 0) | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 3,
		},
		{
			name:         "direct_group_by",
			in:           `@sakila | .actor | group_by(rownum()) | count:n | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 1)},
		},
		{
			name:         "aggregate_argument",
			in:           `@sakila | .actor | sum(rownum()):n`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "20100")},
		},
		{
			name:         "proprietary_aggregate_argument",
			in:           `@sakila | .actor | where(.actor_id <= 3) | _group_concat(rownum()):rn`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1,2,3")},
		},
		{
			name:         "proprietary_bit_xor_argument",
			in:           `@sakila | .actor | _bit_xor(rownum()):x`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200")},
		},
		{
			name:         "grouped_orderby_aggregate_with_rownum",
			in:           `@sakila | .payment | .staff_id, sum(rownum()*0+1):n, rownum():rn | group_by(.staff_id) | order_by(.n-, .staff_id-)`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "8057"), assertSinkCellString(0, 2, "1"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "7992"), assertSinkCellString(1, 2, "2"),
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

func TestSLQ2SQL_mysqlRowNumSelectModes(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			th.Source(handle)
			coll := th.NewCollection(handle)
			_, err := coll.SetActive(handle, false)
			require.NoError(t, err)
			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			skipWithoutMySQLRowNumWindow(queryTestCase{}, th, qc)

			for _, tc := range []struct {
				name, query       string
				windows, counters int
			}{
				{
					name:     "one_select",
					query:    `.actor | where(rownum() <= 3) | rownum():rn, .actor_id | order_by(.actor_id-)`,
					counters: 2,
				},
				{
					name:     "window_outside_counter",
					query:    `.actor | where(rownum() <= 10) | .[5:8] | rownum():rn, .actor_id`,
					windows:  1,
					counters: 1,
				},
				{
					name:     "counter_outside_window",
					query:    `.actor | rownum():rn, .actor_id | .[5:8] | where(rownum() <= 3)`,
					windows:  1,
					counters: 1,
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					got, err := libsq.SLQ2SQL(th.Context, qc, handle+" | "+tc.query)
					require.NoError(t, err)
					require.Equal(t, tc.windows, strings.Count(got.SQL, "row_number() OVER ("), got.SQL)
					require.Equal(t, tc.counters, strings.Count(got.SQL, ":="), got.SQL)
				})
			}
		})
	}
}
