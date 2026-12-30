package libsq_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// assertSinkCellString asserts that the cell at rowi, coli, formatted with
// %v, is want. It suits aggregate results whose Go type differs by driver,
// such as sum(), which is a decimal on some drivers and an int on others.
func assertSinkCellString(rowi, coli int, want string) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		require.Equal(tb, want, fmt.Sprintf("%v", sink.Recs[rowi][coli]),
			"record[%d:%d] (%s)", rowi, coli, sink.RecMeta[coli].Name())
	}
}

// TestQuery_subquery tests that SLQ segments apply in pipeline order. SQL
// applies a SELECT's clauses in a fixed order (WHERE, aggregation, DISTINCT,
// ORDER BY, LIMIT), so a segment that SQL would apply too early renders as
// a subquery. Tests that depend on which rows a range selects order them
// before the range. See #1583 and #1604.
//
//nolint:exhaustive,lll
func TestQuery_subquery(t *testing.T) {
	t.Parallel()
	// Oracle added SELECT aliases in GROUP BY and HAVING in 23ai.
	// Earlier releases must return the diagnostic for #1913.
	groupAliasMinVersion := map[drivertype.Type]string{drivertype.Oracle: "v23.0.0"}
	aliasError := func(clause, identifier string) func(*testing.T, *driver.FeatureUnavailableError) {
		return func(t *testing.T, fe *driver.FeatureUnavailableError) {
			t.Helper()
			require.Equal(t, "SELECT aliases in "+clause, fe.Feature)
			require.ErrorContains(t, fe.Err, `ORA-00904: "`+identifier+`"`)
		}
	}

	testCases := []queryTestCase{
		{
			name:    "unique-count",
			in:      `@sakila | .actor | .first_name | unique | count`,
			wantSQL: `SELECT count(*) AS "count" FROM (SELECT DISTINCT "first_name" FROM "actor") "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `actor`",
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(128))},
		},
		{
			name:         "unique-count-two-cols",
			in:           `@sakila | .actor | .first_name, .last_name | unique | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(199))},
		},
		{
			name:         "unique-count-col",
			in:           `@sakila | .actor | .first_name | unique | count(.first_name)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(128))},
		},
		{
			// The projection after unique doesn't change which rows
			// unique kept: there are 199 distinct name pairs.
			name:         "unique-project-count",
			in:           `@sakila | .actor | .first_name, .last_name | unique | .first_name | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(199))},
		},
		{
			name:         "where-unique-count",
			in:           `@sakila | .actor | where(.actor_id <= 10) | .first_name | unique | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(10))},
		},
		{
			// The ORDER BY doesn't affect the count, and SQL Server rejects
			// an ORDER BY in a subquery that has no row range, so it's
			// dropped from the subquery.
			name:    "unique-order-by-count",
			in:      `@sakila | .actor | .first_name | unique | order_by(.first_name) | count`,
			wantSQL: `SELECT count(*) AS "count" FROM (SELECT DISTINCT "first_name" FROM "actor") "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `actor`",
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(128))},
		},
		{
			name:    "range-count",
			in:      `@sakila | .actor | .[0:5] | count`,
			wantSQL: `SELECT count(*) AS "count" FROM (SELECT * FROM "actor" LIMIT 5 OFFSET 0) "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM (SELECT * FROM `actor` LIMIT 5 OFFSET 0) `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM (SELECT * FROM `actor` LIMIT 5 OFFSET 0) `actor`",
				drivertype.MSSQL:      `SELECT count(*) AS "count" FROM (SELECT * FROM "actor" ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "actor"`,
				drivertype.Oracle:     `SELECT count(*) AS "COUNT" FROM (SELECT * FROM "ACTOR" ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "ACTOR"`,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(5))},
		},
		{
			name:         "range-one-count",
			in:           `@sakila | .actor | .[0:1] | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1))},
		},
		{
			name:         "range-sum",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | sum(.actor_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "15")},
		},
		{
			// A table-qualified selector after the subquery still refers to
			// the table: the subquery is aliased with the table's name.
			name:         "range-count-qualified",
			in:           `@sakila | .actor | .[0:5] | count(.actor.first_name)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(5))},
		},
		{
			name:         "range-sum-table-alias",
			in:           `@sakila | .actor:a | order_by(.actor_id) | .[0:5] | sum(.a.actor_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "15")},
		},
		{
			// A selector of a joined table that's inside the subquery refers
			// to the subquery's column. The join's columns are projected:
			// MySQL and SQL Server reject the duplicate column names of
			// "SELECT *" in a subquery.
			name:         "join-range-count-qualified",
			in:           `@sakila | .actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_actor.film_id | .[0:5] | count(.film_actor.film_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(5))},
		},
		{
			// Actors 1 to 5 have 117 film_actor rows.
			name:         "range-join-count",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | join(.film_actor, .actor_id) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(117))},
		},
		{
			name:         "range-where",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | where(.actor_id > 3)`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(4)), assertSinkCellValue(1, 0, int64(5))},
		},
		{
			name:         "range-where-count",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | where(.actor_id > 3) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(2))},
		},
		{
			// The ordering applies to the three rows that the range selects.
			// SLQ allows only one order_by, so the range has no ordering, and
			// which three rows it selects is up to the database.
			name:    "range-order-by",
			in:      `@sakila | .actor | .[0:3] | order_by(.actor_id-)`,
			wantSQL: `SELECT * FROM (SELECT * FROM "actor" LIMIT 3 OFFSET 0) "actor" ORDER BY "actor"."actor_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT * FROM `actor` LIMIT 3 OFFSET 0) `actor` ORDER BY `actor`.`actor_id` DESC",
				drivertype.ClickHouse: "SELECT * FROM (SELECT * FROM `actor` LIMIT 3 OFFSET 0) `actor` ORDER BY `actor`.`actor_id` DESC",
				drivertype.MSSQL:      `SELECT * FROM (SELECT * FROM "actor" ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "actor" ORDER BY "actor"."actor_id" DESC`,
				drivertype.Oracle:     `SELECT * FROM (SELECT * FROM "ACTOR" ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "ACTOR" ORDER BY "ACTOR"."ACTOR_ID" DESC`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{func(tb testing.TB, sink *testh.RecordSink) {
				tb.Helper()
				for i := 1; i < len(sink.Recs); i++ {
					require.Greater(tb, fmt.Sprintf("%010v", sink.Recs[i-1][0]),
						fmt.Sprintf("%010v", sink.Recs[i][0]), "actor_id not descending")
				}
			}},
		},
		{
			// ADAM, ADAM, AL, ALAN, ALBERT: four distinct names.
			name:         "range-unique-count",
			in:           `@sakila | .actor | .first_name | order_by(.first_name) | .[0:5] | unique | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(4))},
		},
		{
			// A projection after a row range selects the same rows: no
			// subquery.
			name:    "range-project-no-subquery",
			in:      `@sakila | .actor | order_by(.actor_id) | .[0:3] | .first_name`,
			wantSQL: `SELECT "first_name" FROM "actor" ORDER BY "actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name` FROM `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `first_name` FROM `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "first_name" FROM "actor" ORDER BY "actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "FIRST_NAME" FROM "ACTOR" ORDER BY "ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
		},
		{
			// group_by and having modify the projection before them, so the
			// grouping happens before the row range: 395 customers paid more
			// than 100 in total.
			name:         "project-range-group-by-having",
			in:           `@sakila | .payment | .customer_id, sum(.amount) | .[0:20000] | group_by(.customer_id) | having(sum(.amount) > 100) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(395))},
		},
		{
			// Payments 1 to 10 all belong to customer 1.
			name:         "range-group-by",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:10] | .customer_id, count | group_by(.customer_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1)), assertSinkCellValue(0, 1, int64(10))},
		},
		{
			// No segment applies out of SQL's order: no subquery.
			name:    "group-by-order-by-range-no-subquery",
			in:      `@sakila | .payment | .customer_id, count | group_by(.customer_id) | order_by(.customer_id) | .[0:2]`,
			wantSQL: `SELECT "customer_id", count(*) AS "count" FROM "payment" GROUP BY "customer_id" ORDER BY "customer_id" LIMIT 2 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer_id`, count(*) AS `count` FROM `payment` GROUP BY `customer_id` ORDER BY `customer_id` LIMIT 2 OFFSET 0",
				drivertype.ClickHouse: "SELECT `customer_id`, count(*) AS `count` FROM `payment` GROUP BY `customer_id` ORDER BY `customer_id` LIMIT 2 OFFSET 0",
				drivertype.MSSQL:      `SELECT "customer_id", count(*) AS "count" FROM "payment" GROUP BY "customer_id" ORDER BY "customer_id" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", count(*) AS "COUNT" FROM "PAYMENT" GROUP BY "CUSTOMER_ID" ORDER BY "CUSTOMER_ID" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY`,
			},
			wantRecCount: 2,
		},
		{
			// The unique after count applies to the single row of the count.
			name:         "range-count-unique",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | count | unique`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(5))},
		},
		{
			// No unique or row range precedes the count: no subquery.
			name:    "count-unique-no-subquery",
			in:      `@sakila | .actor | count | unique`,
			wantSQL: `SELECT DISTINCT count(*) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT count(*) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT DISTINCT count(*) AS `count` FROM `actor`",
				drivertype.Oracle:     `SELECT DISTINCT count(*) AS "COUNT" FROM "ACTOR"`,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(200))},
		},
		{
			// Without a projection before it, group_by applies at its
			// position: to the ten rows of the range, all customer 1's.
			name:         "range-group-by-no-projection",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:10] | group_by(.customer_id) | .customer_id`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1))},
		},
		{
			// group_by modifies the projection after it: no subquery.
			name:    "order-by-group-by-project-range-no-subquery",
			in:      `@sakila | .payment | order_by(.customer_id) | group_by(.customer_id) | .customer_id, count | .[0:3]`,
			wantSQL: `SELECT "customer_id", count(*) AS "count" FROM "payment" GROUP BY "customer_id" ORDER BY "customer_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer_id`, count(*) AS `count` FROM `payment` GROUP BY `customer_id` ORDER BY `customer_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `customer_id`, count(*) AS `count` FROM `payment` GROUP BY `customer_id` ORDER BY `customer_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "customer_id", count(*) AS "count" FROM "payment" GROUP BY "customer_id" ORDER BY "customer_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", count(*) AS "COUNT" FROM "PAYMENT" GROUP BY "CUSTOMER_ID" ORDER BY "CUSTOMER_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1)), assertSinkCellValue(0, 1, int64(32))},
		},
		{
			// The aggregate reads the three selected rows (#1614).
			name:         "range-proprietary-aggregate",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | _group_concat(.first_name)`,
			wantSQL:      `SELECT group_concat("first_name") AS "group_concat(.first_name)" FROM (SELECT * FROM "actor" ORDER BY "actor_id" LIMIT 3 OFFSET 0) "actor"`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "PENELOPE,NICK,ED")},
		},
		{
			// A scalar wrapper must not hide an aggregate. Check the length
			// because the aggregate's input order can vary across engines.
			name:         "range-proprietary-aggregate-nested",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | _length(_GROUP_CONCAT(.first_name)):n`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite, drivertype.MySQL, drivertype.DuckDB},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "16")},
		},
		{
			// Without OVER these calls are aggregates on both engines.
			name:         "range-proprietary-first-last",
			in:           `@sakila | .actor | order_by(.actor_id) | .[1:2] | _first_value(.actor_id):a, _last_value(.actor_id):b`,
			onlyFor:      []drivertype.Type{drivertype.ClickHouse, drivertype.Databricks},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "2")},
		},
		{
			name:         "range-proprietary-aggregate-offset",
			in:           `@sakila | .actor | order_by(.actor_id) | .[1:3] | _length(_string_agg(.first_name, ",")):n`,
			onlyFor:      []drivertype.Type{drivertype.Pg, drivertype.DuckDB},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "7")},
		},
		{
			// A scalar projection after the range can stay in the same SELECT.
			name:         "range-proprietary-scalars",
			in:           `@sakila | .actor | order_by(.actor_id) | .[1:3] | _lower(.first_name):s, _strftime("%Y", .last_update):y`,
			wantSQL:      `SELECT lower("first_name") AS "s", strftime('%Y', "last_update") AS "y" FROM "actor" ORDER BY "actor_id" LIMIT 2 OFFSET 1`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "nick"), assertSinkCellString(1, 0, "ed")},
		},
		{
			name:         "range-proprietary-max-scalar",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | _max(.actor_id, 2):v`,
			wantSQL:      `SELECT max("actor_id", 2) AS "v" FROM "actor" ORDER BY "actor_id" LIMIT 3 OFFSET 0`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(2, 0, "3")},
		},
		{
			name:         "range-proprietary-max-aggregate",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | _max(.actor_id):v`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "3")},
		},
		{
			// A proprietary function is a scalar here: no subquery, and the
			// ordering applies.
			name:         "order-by-proprietary-range-no-subquery",
			in:           `@sakila | .actor | order_by(.actor_id-) | .actor_id, _lower(.first_name) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(200)), assertSinkCellValue(2, 0, int64(198))},
		},
		{
			// The outer query keeps the subquery's ordering.
			name:         "range-where-keeps-order",
			in:           `@sakila | .actor | order_by(.actor_id-) | .[0:5] | where(.actor_id > 197)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(200)), assertSinkCellValue(2, 0, int64(198))},
		},
		{
			// The ordering moves out of the subquery, which has no row range,
			// to the outer query, where the range applies.
			name:         "unique-order-by-project-range-keeps-order",
			in:           `@sakila | .actor | .first_name, .last_name | unique | order_by(.first_name) | .first_name | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "ADAM"), assertSinkCellValue(2, 0, "AL")},
		},
		{
			// The where's .count is the subquery's column, not the outer
			// count alias: ClickHouse would otherwise resolve the alias.
			name:         "range-where-count-alias",
			in:           `@sakila | .payment | .customer_id, count | group_by(.customer_id) | order_by(.customer_id) | .[0:600] | where(.count > 35) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(24))},
		},
		{
			// The subquery's count keeps its int kind (Oracle pins it).
			name:         "range-unique-keeps-kind",
			in:           `@sakila | .payment | .customer_id, count | group_by(.customer_id) | order_by(.customer_id) | .[0:2] | unique`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 1, int64(32))},
		},
		{
			// Only the outer query can see aid. The inner row numbers are
			// unspecified because the subquery has no order_by. See #1667.
			name: "rownum-unique-outer-alias",
			in:   `@sakila | .actor | rownum():rn, .actor_id | unique | .rn, .actor_id:aid | order_by(.aid-) | .[0:3]`,
			override: driverMap{
				// SQLite accepts an unknown quoted column as a string literal.
				drivertype.SQLite: `SELECT "rn", "actor_id" AS "aid" FROM (SELECT DISTINCT (row_number() OVER (ORDER BY 1)) AS "rn", "actor_id" FROM "actor") "actor" ORDER BY "aid" DESC LIMIT 3 OFFSET 0`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 1, "200"), assertSinkCellString(1, 1, "199"), assertSinkCellString(2, 1, "198"),
			},
		},
		{
			// The outer order_by sorts the five rows after the range. Check
			// the window in SQL since any five actors can be selected. See #1667.
			name:    "rownum-range-outer-order",
			in:      `@sakila | .actor | rownum():rn, .actor_id | .[0:5] | order_by(.actor_id-)`,
			wantSQL: `SELECT * FROM (SELECT (row_number() OVER (ORDER BY 1)) AS "rn", "actor_id" FROM "actor" LIMIT 5 OFFSET 0) "actor" ORDER BY "actor"."actor_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "", // The session variable has a random name.
				drivertype.ClickHouse: "SELECT * FROM (SELECT (row_number() OVER (ORDER BY 1)) AS `rn`, `actor_id` FROM `actor` LIMIT 5 OFFSET 0) `actor` ORDER BY `actor`.`actor_id` DESC",
				drivertype.MSSQL:      `SELECT * FROM (SELECT (row_number() OVER (ORDER BY (SELECT NULL))) AS "rn", "actor_id" FROM "actor" ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "actor" ORDER BY "actor"."actor_id" DESC`,
				drivertype.Oracle:     `SELECT * FROM (SELECT (row_number() OVER (ORDER BY 1)) AS "RN", "ACTOR_ID" FROM "ACTOR" ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "ACTOR" ORDER BY "ACTOR"."ACTOR_ID" DESC`,
			},
			wantRecCount: 5,
		},
		{
			// With its own order_by, the subquery numbers rows by the column
			// behind the alias. This guards the inner window, which #1667 left
			// unchanged. MySQL uses a session variable instead (#1652).
			name: "rownum-range-inner-order",
			in:   `@sakila | .actor | rownum():rn, .actor_id:id | order_by(.id-) | .[0:5] | where(.id > 197)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle, drivertype.Databricks,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "200"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "198"),
			},
		},
		{
			// rownum() numbers the rows that the range selects.
			name:         "range-rownum",
			in:           `@sakila | .actor | order_by(.actor_id) | .[2:5] | rownum(), .actor_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{func(tb testing.TB, sink *testh.RecordSink) {
				tb.Helper()
				var got []string
				for _, rec := range sink.Recs {
					got = append(got, fmt.Sprintf("%v:%v", rec[0], rec[1]))
				}
				require.ElementsMatch(tb, []string{"1:3", "2:4", "3:5"}, got)
			}},
		},
		{
			// A selector of the join's left table refers to the subquery's
			// column. The subquery selects all columns of the join, so this
			// runs only where duplicate column names are allowed.
			name: "join-range-where-left-table",
			in:   `@sakila | .film | join(.language, .language_id) | order_by(.film.film_id) | .[0:3] | where(.film.film_id > 1) | .film.title`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 2,
		},
		{
			// A selector of a table other than the join's left table can't be
			// resolved when the subquery selects all columns of the join:
			// .b.actor_id would read a.actor_id.
			name:            "join-range-non-left-table-ambiguous",
			in:              `@sakila | .actor:a | join(.actor:b, .a.actor_id == .b.actor_id + 1) | order_by(.a.actor_id) | .[0:5] | sum(.b.actor_id)`,
			wantErrContains: "{.b.actor_id} is ambiguous",
		},
		{
			// Only actor_info has a first_name column. The subquery alias l
			// must not make it available under the language table's alias.
			name:            "join-range-column-missing-from-left-table",
			in:              `@sakila | .language:l | join(.actor_info:i, .l.language_id == .i.actor_id) | order_by(.l.language_id) | .[0:3] | count(.l.first_name)`,
			wantErrContains: "resolve column {.l.first_name} in the subquery's left table",
		},
		{
			// A selector maps to the subquery's projected column, here
			// aliased.
			name:         "join-project-range-where-alias",
			in:           `@sakila | .actor | join(.film_actor, .actor_id) | order_by(.actor.actor_id) | .actor.actor_id:aid, .film_actor.film_id | .[0:3] | where(.film_actor.film_id > 0) | .actor.actor_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, int64(1)),
				assertSinkCellValue(1, 0, int64(1)),
				assertSinkCellValue(2, 0, int64(1)),
			},
		},
		{
			// A table that the outer query joins keeps its name: .actor is
			// the joined table, not the subquery aliased as a.
			name:         "range-self-join",
			in:           `@sakila | .actor:a | order_by(.a.actor_id) | .[0:5] | join(.actor, .a.actor_id == .actor.actor_id + 1) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(4))},
		},
		{
			// The subquery doesn't select the order_by column, so the outer
			// query can't sort on it.
			name:         "order-key-not-selected",
			in:           `@sakila | .actor | .first_name | order_by(.actor_id-) | .[0:5] | where(.first_name > "A")`,
			wantRecCount: 5,
		},
		{
			// group_by refers to the projection's alias, not a subquery
			// column. It groups by the alias's expression, since SQL Server
			// doesn't allow GROUP BY on an alias.
			name:         "range-group-by-alias",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | .actor_id + 1:x, count | group_by(.x)`,
			wantRecCount: 5,
		},
		{
			// The join shorthand's left column maps to the subquery's
			// column, aliased aid.
			name:         "project-alias-range-join-shorthand",
			in:           `@sakila | .actor | .actor_id:aid | order_by(.actor_id) | .[0:5] | join(.film_actor, .actor_id) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(117))},
		},
		{
			// .actor.actor_id is the column aliased id in the first
			// subquery, and keeps its name through the next.
			name:         "renamed-column-keeps-name",
			in:           `@sakila | .actor | .actor.actor_id:id | order_by(.actor.actor_id) | .[0:5] | where(.actor.actor_id > 2) | .actor.actor_id | unique | .actor.actor_id`,
			wantRecCount: 3,
		},
		{
			name:            "unique-column-not-selected",
			in:              `@sakila | .actor | .first_name | unique | .actor_id`,
			wantErrContains: "column {.actor_id} isn't selected by the subquery",
		},
		{
			// The group_by belongs to the aggregate projection after it, so
			// it groups the ten rows of the range: seven names.
			name:         "range-group-by-next-projection",
			in:           `@sakila | .actor | .first_name | order_by(.first_name) | .[0:10] | group_by(.first_name) | .first_name, count`,
			wantRecCount: 7,
		},
		{
			name:         "unique-alias-order-by",
			in:           `@sakila | .actor | .first_name | unique | .first_name:fn | order_by(.fn)`,
			wantRecCount: 128,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "ADAM")},
		},
		{
			// The ordering moves out of the subquery, qualified, even though
			// the outer query joins: actors 1 to 3 have 66 film_actor rows.
			name:         "range-join-keeps-order",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | join(.film_actor, .actor_id) | .actor.first_name, .film_actor.film_id`,
			wantRecCount: 66,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "PENELOPE")},
		},
		{
			// The count keeps its int kind through a SELECT DISTINCT * level.
			name:         "range-unique-project-keeps-kind",
			in:           `@sakila | .actor | .first_name, count:n | group_by(.first_name) | order_by(.first_name) | .[0:3] | unique | .n`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{func(tb testing.TB, sink *testh.RecordSink) {
				tb.Helper()
				for _, rec := range sink.Recs {
					require.IsType(tb, int64(0), rec[0])
				}
			}},
		},
		{
			// The projection after the range refers to the earlier
			// projection's count, so it reads from a subquery.
			name:         "range-project-refers-to-alias",
			in:           `@sakila | .actor | .first_name, count | group_by(.first_name) | order_by(.first_name) | .[0:5] | .first_name, .count`,
			wantRecCount: 5,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "ADAM"), assertSinkCellValue(0, 1, int64(2))},
		},
		{
			// The where after unique filters the groups, not the rows.
			name:         "unique-where-after-aggregate",
			in:           `@sakila | .payment | .staff_id, count:n | unique | group_by(.staff_id) | where(.n > 8000)`,
			wantRecCount: 1,
		},
		{
			// The group_by before the range groups the aggregate projection
			// after it: the grouping applies at the group_by.
			name:         "group-by-range-aggregate",
			in:           `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id) | .[0:3] | .customer_id, count`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1)), assertSinkCellValue(0, 1, int64(32))},
		},
		{
			// After a group_by that came after a range, a where before it
			// still applies first: customers 1 and 2 have payments over 5
			// among the first 40.
			name:         "range-where-group-by",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:40] | .customer_id, .amount | where(.amount > 5) | group_by(.customer_id) | .customer_id`,
			wantRecCount: 2,
		},
		{
			// A group_by after a range doesn't group a plain projection
			// before the range: the first ten payments are customer 1's.
			name:         "project-range-group-by",
			in:           `@sakila | .payment | .customer_id, .payment_id | order_by(.payment_id) | .[0:10] | group_by(.customer_id) | .customer_id`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1))},
		},
		{
			// In a join after a unique, .film_id doesn't name its table: it's the
			// joined table's column, and not one of the subquery's.
			name:            "unique-join-unqualified-column",
			in:              `@sakila | .actor | .actor_id, .first_name | unique | join(.film_actor, .actor_id) | where(.film_id < 3) | .first_name`,
			wantErrContains: "column {.film_id} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The subquery carries the omitted sort key into the rownum window.
			name:         "range-project-rownum",
			in:           `@sakila | .actor | order_by(.actor_id) | .[2:5] | .first_name | rownum(), .first_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "ED"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "JENNIFER"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "JOHNNY"),
			},
		},
		{
			// As above, but the subquery selects the order_by column.
			name:         "range-project-order-col-rownum",
			in:           `@sakila | .actor | order_by(.actor_id) | .[2:5] | .actor_id, .first_name | rownum():rn, .first_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "ED"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "JENNIFER"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "JOHNNY"),
			},
		},
		{
			// The where refers to the alias of the projection before it.
			name:         "unique-project-alias-where",
			in:           `@sakila | .actor | .first_name, .last_name | unique | .first_name:fn | where(.fn == "ADAM")`,
			wantRecCount: 2,
		},
		{
			name:         "project-alias-unique-where",
			in:           `@sakila | .actor | .first_name:fn | unique | where(.fn == "ADAM")`,
			wantRecCount: 1,
		},
		{
			// The subquery's two first_name columns get distinct names.
			name:         "join-duplicate-names-unique-count",
			in:           `@sakila | .actor:a | join(.actor:b, .a.last_name == .b.last_name) | .a.first_name, .b.first_name | unique | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(340))},
		},
		{
			// The subquery selects only a.actor_id: .b.actor_id isn't the
			// subquery's actor_id column.
			name:            "join-unique-other-table-column",
			in:              `@sakila | .actor:a | join(.actor:b, .a.actor_id == .b.actor_id + 1) | .a.actor_id | unique | sum(.b.actor_id)`,
			wantErrContains: "column {.b.actor_id} isn't selected by the subquery",
		},
		{
			// The joined table's first_name isn't the subquery's sum, also
			// named first_name, and doesn't take its kind.
			name:         "range-join-same-name-column-kind",
			in:           `@sakila | .payment | .customer_id, sum(.amount):first_name | group_by(.customer_id) | order_by(.customer_id) | .[0:5] | join(.actor, .payment.customer_id == .actor.actor_id) | .actor.first_name`,
			wantRecCount: 5,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "PENELOPE")},
		},
		{
			// group_by(.actor_id) groups the projection's actor_id, which is
			// 0 for every row, not the subquery's actor_id column.
			name:         "range-group-by-shadowing-alias",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | .actor_id * 0:actor_id, count | group_by(.actor_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "5")},
		},
		{
			// .first_name after the projection is the column named
			// first_name, the actor_id, not the source first_name.
			// ClickHouse resolves the projection's own .first_name to the
			// alias, as on master (#1635), so it's not run there.
			name: "unique-order-by-output-name",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:fn | unique | order_by(.first_name-) | .fn | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "THORA"), assertSinkCellValue(2, 0, "MARY")},
		},
		{
			// x and X are distinct columns, though some databases match
			// names case-insensitively.
			name:         "unique-case-duplicate-names",
			in:           `@sakila | .actor | .actor_id:x, .actor_id+1:X | unique | order_by(.x) | .x, .X | .[0:2]`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "2"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "3"),
			},
		},
		{
			// The join shorthand's left column is the subquery's, which
			// doesn't select it.
			name:            "unique-join-shorthand-column-not-selected",
			in:              `@sakila | .actor | .first_name | unique | join(.film_actor, .actor_id) | count`,
			wantErrContains: "column {.actor_id} isn't selected by the subquery",
		},
		{
			// The join after the grouping joins the grouped rows: customer 1
			// has 32 of the first 40 payments, and 32 rentals.
			name:         "range-group-by-join",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:40] | .payment.customer_id, count:n | group_by(.payment.customer_id) | join(.rental, .customer_id) | .payment.customer_id, .n`,
			wantRecCount: 59,
		},
		{
			// The count's result has no actor_id to join on.
			name:            "range-count-join",
			in:              `@sakila | .actor | order_by(.actor_id) | .[0:5] | count:n | join(.film_actor, .actor_id)`,
			wantErrContains: "column {.actor_id} isn't selected by the subquery",
		},
		{
			// The where reads the subquery's length, not the projection's
			// length alias, which follows it.
			name:           "range-where-before-shadowing-alias",
			in:             `@sakila | .film | order_by(.film_id) | .[0:10] | where(.length > 100) | .title, .length / 60:length`,
			wantRecCount:   4,
			joinEngineDiff: "division drops the fraction on SQLite, and not on DuckDB",
			sinkFns:        []SinkTestFunc{assertSinkCellValue(0, 0, "AFFAIR PREJUDICE")},
		},
		{
			// The ordering that moves out of the subquery sorts on its
			// actor_id, not the projection's actor_id alias.
			name:         "range-where-keeps-order-shadowing-alias",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | where(.actor_id > 1) | .first_name:actor_id, .last_name`,
			wantRecCount: 4,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "NICK"), assertSinkCellValue(3, 0, "JOHNNY")},
		},
		{
			// A self-join after the subquery: the subquery's alias differs
			// from the joined table's name.
			name:         "range-self-join-same-name",
			in:           `@sakila | .film | order_by(.film.film_id) | .[0:3] | join(.film:f2, .film.rating == .f2.rating) | count:n`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(582))},
		},
		{
			// The order_by sorts on first_name, which the projection renamed
			// fn: the ordering still reaches the range.
			name:         "alias-unique-order-by-source-range",
			in:           `@sakila | .actor | .first_name:fn | unique | order_by(.actor.first_name-) | .fn | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(2, 0, "WILLIAM")},
		},
		{
			// .actor.first_name is the source first_name (fn), not the
			// result column named first_name (actor_id). ClickHouse
			// resolves the first projection's .first_name to the alias, as
			// on master (#1635), so it's not run there.
			name: "unique-qualified-source-not-alias",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:fn | unique | .first_name:projected_id, .actor.first_name:source_name | order_by(.projected_id) | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1"), assertSinkCellValue(0, 1, "PENELOPE")},
		},
		{
			// The alias ACTOR_ID shadows the order_by column actor_id on
			// databases that match names case-insensitively.
			name:         "range-case-shadowing-alias",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | 1000 - .actor_id:ACTOR_ID`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "999"), assertSinkCellString(2, 0, "997")},
		},
		{
			// The subquery doesn't select b.actor_id, so the ordering doesn't
			// move to the outer query, which still runs.
			name:         "join-order-key-not-selected",
			in:           `@sakila | .actor:a | join(.actor:b, .a.actor_id == .b.actor_id + 1) | .a.actor_id | order_by(.b.actor_id-) | .[0:5] | where(.a.actor_id > 0)`,
			wantRecCount: 5,
		},
		{
			// Column names are matched exactly, as on databases where quoted
			// names are case-sensitive: see #1616.
			name:            "unique-count-case",
			in:              `@sakila | .actor | .first_name | unique | count(.FIRST_NAME)`,
			wantErrContains: "column {.FIRST_NAME} isn't selected by the subquery",
		},
		{
			// The amount inside sum() is the payment's column, not the
			// projection's amount alias: 46 customers paid more than 150.
			name:         "unique-having-alias-in-function",
			in:           `@sakila | .payment | unique | .customer_id, sum(.amount):amount | group_by(.customer_id) | having(sum(.amount) > 150)`,
			wantRecCount: 46,
		},
		{
			// The unique between the order_by and the range drops the length
			// column that the ordering sorts on.
			name:            "order-lost-before-range",
			in:              `@sakila | .film | .title, .length | unique | order_by(.length) | .title | unique | .[0:3]`,
			wantErrContains: "the ordering of {order_by(.length)} can't reach the row range {.[0:3]}",
		},
		{
			// The where doesn't refer to the projection's alias, so it stays
			// with the projection, which can still sort on length.
			name:         "unique-order-by-project-alias-where-range",
			in:           `@sakila | .film | .title, .length | unique | order_by(.length, .title) | .title:t | where(.title > "B") | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "IRON MOON"), assertSinkCellValue(2, 0, "LABYRINTH LEAGUE")},
		},
		{
			// The ordering on the count's alias reaches the output.
			name:         "unique-order-by-aggregate-alias",
			in:           `@sakila | .payment | .customer_id, count:n | group_by(.customer_id) | .[0:600] | unique | order_by(.n-, .customer_id) | .customer_id`,
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(148)), assertSinkCellValue(1, 0, int64(526))},
		},
		{
			// A second where after unique filters the distinct rows.
			name:         "where-unique-where",
			in:           `@sakila | .film | where(.length > 100) | .rating | unique | where(.rating == "PG") | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1))},
		},
		{
			// The where filters the numbered rows: rownum() numbers the
			// range's five rows before the where drops the first two.
			name:         "range-rownum-where",
			in:           `@sakila | .actor | order_by(.actor_id) | .[5:10] | rownum():rn, .actor_id | where(.actor_id > 7)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "3"), assertSinkCellString(0, 1, "8")},
		},
		{
			// 121 distinct first names sort before WALTER. MySQL's rownum() is
			// a session variable, which MySQL can evaluate in the order it
			// reads the subquery's rows, not in the query's order: see #1652.
			name: "unique-rownum-where",
			in:   `@sakila | .actor | .first_name | unique | order_by(.first_name) | rownum():rn, .first_name | where(.first_name > "W")`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 7,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "122"), assertSinkCellValue(0, 1, "WALTER")},
		},
		{
			// The second unique doesn't select payment_id, which the rows are
			// sorted on, so the query can't sort on it: rownum() still
			// numbers the rows in that order. The newest payment is staff
			// 2's. MySQL's rownum() doesn't follow the query's order: see
			// #1652.
			name: "unique-order-by-rownum-unique-where",
			in:   `@sakila | .payment | .payment_id, .staff_id | unique | order_by(.payment_id-) | rownum():rn, .staff_id | unique | where(.rn == 1)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "2")},
		},
		{
			// As above, after a unique over every column of the table. The
			// fourth newest payment is staff 1's.
			name: "unique-all-order-by-rownum-unique-where",
			in:   `@sakila | .payment | unique | order_by(.payment_id-) | rownum():rn, .staff_id | unique | where(.rn == 4)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "4"), assertSinkCellString(0, 1, "1")},
		},
		{
			// The count reads from a subquery that doesn't select the where's
			// column.
			name:            "unique-count-where",
			in:              `@sakila | .actor | .first_name | unique | count | where(.first_name == "NICK")`,
			wantErrContains: "column {.first_name} isn't selected by the subquery",
		},
		{
			// The second unique selects the order_by column, so it can sort
			// on it.
			name:         "order-by-unique-unique-range",
			in:           `@sakila | .actor | order_by(.last_name) | unique | .last_name | unique | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "AKROYD"), assertSinkCellValue(2, 0, "ASTAIRE")},
		},
		{
			name:         "unique-order-by-unique-range",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | order_by(.actor_id-) | .actor_id | unique | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200"), assertSinkCellString(2, 0, "198")},
		},
		{
			// The ordering follows actor_id through both renames.
			name:         "unique-order-by-rename-twice-range",
			in:           `@sakila | .actor | .actor_id:id | unique | order_by(.actor.actor_id-) | .id:x | where(.x > 0) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200"), assertSinkCellString(2, 0, "198")},
		},
		{
			// rownum() sorts on the id column, as the outer query does, not on
			// the actor_id alias. ClickHouse resolves the inner SELECT's
			// actor_id to the alias: see #1635.
			name: "unique-order-by-alias-shadow-range-rownum",
			in:   `@sakila | .actor | unique | order_by(.actor_id) | .actor_id:id, 1000 - .actor_id:actor_id | .[2:5] | rownum(), .id, .actor_id`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "3"), assertSinkCellString(0, 2, "997")},
		},
		{
			// A group_by before the projection groups by the staff_id column,
			// not the projection's staff_id alias.
			name:         "range-group-by-before-alias",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:100] | group_by(.staff_id) | (.staff_id * 0):staff_id, count`,
			wantRecCount: 2,
		},
		{
			// first_name is the subquery's fn column: SQL Server groups by
			// it, not by the result column's name.
			name:         "unique-group-by-renamed",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:50] | .first_name:fn, .last_name | unique | .first_name, count | group_by(.first_name)`,
			wantRecCount: 45,
		},
		{
			// The where applies before the grouping, as on master: the
			// group_by waits for the aggregate projection after it.
			name:         "range-group-by-where-aggregate",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:40] | group_by(.customer_id) | where(.amount > 3) | .customer_id, sum(.amount):amount`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "89.84"), assertSinkCellString(1, 1, "34.94")},
		},
		{
			// The subquery renames the customer's last_name, which the
			// projection selects as last_name: the where filters it, not the
			// actor's last_name.
			name:         "unique-renamed-col-where",
			in:           `@sakila | .actor | join(.customer, .first_name) | .actor.last_name, .customer.last_name | unique | .customer.last_name | where(.last_name == "DAVIS")`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "DAVIS")},
		},
		{
			// The subquery has a last_name, the actor's, and the join's projection
			// selects the customer's, under the same name: the order_by's
			// last_name could be either, though it precedes the projection.
			name:            "unique-join-order-by-before-renamed-col",
			in:              `@sakila | .actor | join(.customer, .first_name) | .actor.last_name, .customer.last_name, .actor.actor_id | unique | join(.film_actor, .actor_id) | order_by(.last_name, .film_actor.film_id) | .customer.last_name, .film_actor.film_id | .[0:3]`,
			wantErrContains: "column {.last_name} is ambiguous, in a join after unique or a row range",
		},
		{
			// No subquery column is named c, so the group_by groups by the
			// projection's c alias, as on master.
			name:         "unique-group-by-before-alias-only",
			in:           `@sakila | .payment | .customer_id, .amount | unique | where(.customer_id < 4) | group_by(.c) | .customer_id:c, count:n | order_by(.c)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "8"), assertSinkCellString(2, 1, "10")},
		},
		{
			// The group_by groups the joined rows, with the aggregate
			// projection after the join. The rows' order isn't defined.
			name:         "range-group-by-join-aggregate",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:40] | group_by(.payment.customer_id) | join(.customer, .customer_id) | .payment.customer_id, sum(.payment.amount):s`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{func(tb testing.TB, sink *testh.RecordSink) {
				tb.Helper()
				sums := []string{fmt.Sprintf("%v", sink.Recs[0][1]), fmt.Sprintf("%v", sink.Recs[1][1])}
				require.ElementsMatch(tb, []string{"118.68", "40.92"}, sums)
			}},
		},
		{
			// The order_by names the subquery's id column, which the
			// projection selects as x.
			name:         "unique-order-by-subquery-name-where-range",
			in:           `@sakila | .actor | .actor_id:id | unique | .actor.actor_id:x | order_by(.id-) | where(.x > 0) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200"), assertSinkCellString(2, 0, "198")},
		},
		{
			// The window sorts on the joined table's film_id. MySQL's
			// rownum() doesn't follow the query's order: see #1652.
			name: "unique-join-rownum-order-by",
			in:   `@sakila | .actor | unique | join(.film_actor, .actor_id) | rownum():rn, .film_actor.film_id, .actor.actor_id | order_by(.film_actor.film_id, .actor.actor_id) | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 2, "10")},
		},
		{
			// The aliases x and X differ only in case, which SQLite and SQL
			// Server can't tell apart in ORDER BY: it sorts on X's expression.
			name:         "unique-order-by-case-only-alias",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | .actor_id:x, 1000-.actor_id:X | order_by(.X) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "800")},
		},
		{
			// The join after unique starts a subquery: the group_by applies
			// with the aggregate projection after the join.
			name:         "range-group-by-unique-join-aggregate",
			in:           `@sakila | .customer | order_by(.customer_id) | .[0:2] | group_by(.customer.customer_id) | unique | join(.payment, .customer_id) | .customer.customer_id, count:n`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{func(tb testing.TB, sink *testh.RecordSink) {
				tb.Helper()
				counts := []string{fmt.Sprintf("%v", sink.Recs[0][1]), fmt.Sprintf("%v", sink.Recs[1][1])}
				require.ElementsMatch(tb, []string{"32", "27"}, counts)
			}},
		},
		{
			name:         "group-by-unique-join-aggregate",
			in:           `@sakila | .actor | .actor.actor_id | group_by(.film_actor.film_id) | unique | join(.film_actor, .actor_id) | .film_actor.film_id, count:n`,
			wantRecCount: 997,
		},
		{
			// The where filters the payments before the grouping, though it
			// reads from a further subquery.
			name:         "unique-group-by-where-split-aggregate",
			in:           `@sakila | .payment | .customer_id, .amount, .payment_id | unique | .payment.customer_id, .payment.amount | group_by(.customer_id) | where(.amount > 3) | .customer_id, count:n | order_by(.customer_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "16"), assertSinkCellString(2, 1, "17")},
		},
		{
			// The subquery selects all columns, and none is named bucket: the
			// group_by groups by the alias. SQL Server and Oracle can't group
			// by an alias, as on master.
			name: "range-group-by-alias-select-all",
			in:   `@sakila | .actor | order_by(.actor_id) | .[0:5] | group_by(.bucket) | .actor_id % 2:bucket, count`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.ClickHouse,
			},
			wantRecCount: 2,
		},
		{
			// film_id is the joined film_actor's column, which names its
			// table. A group_by's name is never the alias of an aggregate.
			name:            "unique-join-group-by-joined-col-alias",
			in:              `@sakila | .actor | .actor_id | unique | join(.film_actor, .actor_id) | group_by(.film_id) | max(.actor.actor_id):film_id, count`,
			wantErrContains: "column {.film_id} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The same, with the table. ClickHouse groups by the alias: see
			// #1635.
			name: "unique-join-group-by-joined-table-col-alias",
			in:   `@sakila | .actor | .actor_id | unique | join(.film_actor, .actor_id) | group_by(.film_actor.film_id) | max(.actor.actor_id):film_id, count`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 997,
		},
		{
			// The same after a unique of every column, which aren't known:
			// the name isn't taken to be the customer's column.
			name:            "unique-all-cols-join-group-by-aggregate-alias",
			in:              `@sakila | .payment | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | group_by(.first_name) | count:first_name | order_by(.first_name-)`,
			wantErrContains: "column {.first_name} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The first SELECT renames C, whose name differs from c only in
			// case: its ORDER BY sorts on C's expression.
			name:         "group-by-order-by-case-only-alias-range",
			in:           `@sakila | .payment | .customer_id:c, sum(.amount):C | group_by(.customer_id) | order_by(.C-) | .[0:3] | .c`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "526"), assertSinkCellString(2, 0, "144")},
		},
		{
			// The subquery doesn't join, so it doesn't rename first_name: the
			// where stays with the projection, which can read last_name.
			name:         "unique-qualified-project-where",
			in:           `@sakila | .actor | unique | .actor.first_name | where(.first_name == "NICK" && .last_name == "WAHLBERG")`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "NICK")},
		},
		{
			// A group_by and its aggregate projection form one SELECT with the
			// segments between them, as on master: the where filters the
			// payments, and the order_by and range apply to the groups.
			name:         "group-by-range-where-aggregate",
			in:           `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id) | .[0:3] | where(.amount > 5) | .customer_id, count`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "6"), assertSinkCellString(2, 1, "10")},
		},
		{
			name:         "group-by-range-join-aggregate",
			in:           `@sakila | .payment | group_by(.payment.customer_id) | order_by(.payment.customer_id) | .[0:3] | join(.customer, .customer_id) | .payment.customer_id, count`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "32"), assertSinkCellString(2, 1, "26")},
		},
		{
			// The where reads the amt alias, so it filters the projection as
			// a subquery: the group_by, order_by and range follow it.
			name:         "unique-group-by-where-alias-range-aggregate",
			in:           `@sakila | .payment | .customer_id, .amount, .payment_id | unique | .customer_id, .amount:amt | group_by(.customer_id) | where(.amt > 3) | order_by(.customer_id) | .[0:3] | .customer_id, count:n`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "16"), assertSinkCellString(2, 1, "17")},
		},
		{
			// A join that drops no rows doesn't change the counts.
			name:         "group-by-unique-join-aggregate-counts",
			in:           `@sakila | .payment | .customer_id, .staff_id | group_by(.payment.customer_id) | unique | join(.customer, .customer_id) | .payment.customer_id, count:n | order_by(.payment.customer_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "32"), assertSinkCellString(2, 1, "26")},
		},
		{
			// The order_by after the range sorts the range's 20 groups.
			name:         "group-by-range-order-by-aggregate",
			in:           `@sakila | .payment | group_by(.customer_id) | .[0:20] | order_by(.n-) | .customer_id:c, count:n`,
			wantRecCount: 20,
		},
		{
			// The projection's last_name is the customer's, and the unique's
			// rows answer to last_name too, the name of their actor_last before
			// its alias: a where before the projection reads that one. So the
			// name is ambiguous in a where after the projection.
			name:            "unique-join-qualified-project-where",
			in:              `@sakila | .actor | .actor_id, .first_name, .last_name:actor_last | unique | join(.customer, .first_name) | .customer.last_name | where(.last_name == "DAVIS")`,
			wantErrContains: "column {.last_name} is ambiguous, in a join after unique or a row range",
		},
		{
			// With its table, the where's last_name is the projection's.
			name:         "unique-join-qualified-project-where-qualified",
			in:           `@sakila | .actor | .actor_id, .first_name, .last_name:actor_last | unique | join(.customer, .first_name) | .customer.last_name | where(.customer.last_name == "DAVIS")`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "DAVIS")},
		},
		{
			name:         "range-join-qualified-project-where-count",
			in:           `@sakila | .customer | order_by(.customer_id) | .[0:10] | join(.staff, .store_id) | .staff.first_name | where(.first_name == "Mike") | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "6")},
		},
		{
			// The order_by precedes the projection: it sorts on the input
			// actor_id, not the computed actor_id alias.
			name:         "order-by-before-case-only-alias-range",
			in:           `@sakila | .actor | order_by(.actor_id) | .actor_id:ACTOR_ID, 1000-.actor_id:actor_id | .[0:3] | where(.ACTOR_ID > 0)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "999")},
		},
		{
			// A query without a unique or a row range is one SELECT, as it
			// always has been, though its where names an alias of the
			// projection before it.
			name:    "no-unique-or-range-single-select",
			in:      `@sakila | .payment | .amount:amount | group_by(.customer_id) | where(.amount > 5) | .customer_id, count:n | order_by(.customer_id)`,
			wantSQL: `SELECT "customer_id", count(*) AS "n" FROM "payment" WHERE "amount" > 5 GROUP BY "customer_id" ORDER BY "customer_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer_id`, count(*) AS `n` FROM `payment` WHERE `amount` > 5 GROUP BY `customer_id` ORDER BY `customer_id`",
				drivertype.ClickHouse: "SELECT `customer_id`, count(*) AS `n` FROM `payment` WHERE `amount` > 5 GROUP BY `customer_id` ORDER BY `customer_id`",
			},
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "6"), assertSinkCellString(2, 1, "10")},
		},
		{
			// The join applies before the grouping, and the unique after the
			// range of three groups.
			name:         "group-by-range-unique-join-aggregate",
			in:           `@sakila | .customer | group_by(.customer.customer_id) | order_by(.customer.customer_id) | .[0:3] | unique | join(.payment, .customer_id) | .customer.customer_id, count:n`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "32"), assertSinkCellString(2, 1, "26")},
		},
		{
			// The where filters the payments on their amount, not on the
			// count's amount alias. ClickHouse resolves the where's amount to
			// the alias: see #1635.
			name: "group-by-range-unique-where-aggregate",
			in:   `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id) | .[0:3] | unique | where(.amount > 5) | .customer_id, count:amount`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "6"), assertSinkCellString(2, 1, "10")},
		},
		{
			// The order_by between the group_by and its projection sorts the
			// groups, on the count's alias.
			name:         "unique-group-by-order-by-alias-aggregate-range",
			in:           `@sakila | .payment | .customer_id, .payment_id | unique | group_by(.customer_id) | order_by(.n-, .customer_id) | .customer_id, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "148"), assertSinkCellString(0, 1, "46"), assertSinkCellString(2, 0, "144")},
		},
		{
			// The order_by precedes the projection, whose ACTOR_ID alias
			// would shadow the sort column on a database that matches names
			// case-insensitively: the range takes actors 1 to 3.
			name:         "order-by-before-case-only-alias-computed-first-range",
			in:           `@sakila | .actor | order_by(.actor_id) | 1000-.actor_id:ACTOR_ID, .actor.actor_id:actor_id | .[0:3] | where(.actor_id > 0)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "999"), assertSinkCellString(0, 1, "1")},
		},
		{
			// The order_by names the count's alias alone: no column of that
			// name is read, so it sorts on the count, as it always has.
			name:         "order-by-alias-only-before-aggregate-range",
			in:           `@sakila | .payment | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | .[0:3] | where(.n > 30)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "148"), assertSinkCellString(0, 1, "46")},
		},
		{
			// The order_by names amount, which the projection reads only
			// inside sum: a query that aggregates can't sort on it, so the
			// name is the sum's alias, as in a single SELECT.
			name:         "order-by-before-aggregate-alias-range-where",
			in:           `@sakila | .payment | order_by(.amount) | .customer_id, sum(.amount):amount | group_by(.customer_id) | .[0:3] | where(.amount > 0)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "248"), assertSinkCellString(2, 0, "318")},
		},
		{
			// A SELECT DISTINCT sorts only on its result columns: the
			// order_by sorts on the computed actor_id, as in a single SELECT.
			name:         "order-by-before-computed-alias-unique-range-where",
			in:           `@sakila | .actor | order_by(.actor_id) | (1000 - .actor_id):actor_id | unique | .[0:3] | where(.actor_id > 0)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "800"), assertSinkCellString(2, 0, "802")},
		},
		{
			// A SELECT DISTINCT can sort on a table column that it selects,
			// here as x: the order_by sorts on the input actor_id, not the
			// computed actor_id alias. ClickHouse binds x's actor_id to the
			// alias: see #1635.
			name: "order-by-before-shadowing-alias-selected-unique-range-where",
			in:   `@sakila | .actor | order_by(.actor_id-) | .actor_id:x, (1000 - .actor_id):actor_id | unique | .[0:3] | where(.x > 0)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "800"), assertSinkCellString(2, 0, "198")},
		},
		{
			// The order_by names a column that the query groups by, and that
			// the count's alias would shadow: it sorts on the group's
			// customer_id. ClickHouse binds c's customer_id to the count's
			// alias: see #1635.
			name: "order-by-group-key-before-shadowing-aggregate-alias-range",
			in:   `@sakila | .payment | order_by(.customer_id-) | group_by(.customer_id) | .customer_id:c, count:customer_id | .[0:3] | where(.c > 0)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "19")},
		},
		{
			// The order_by precedes the unique, and the grouped query after
			// it selects the sort column: it sorts the groups, as a single
			// SELECT does.
			name:         "order-by-unique-group-by-aggregate-range",
			in:           `@sakila | .payment | order_by(.customer_id-) | unique | group_by(.customer_id) | .customer_id, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "19"), assertSinkCellString(2, 0, "597")},
		},
		{
			name:         "unique-order-by-aggregate-group-by-range",
			in:           `@sakila | .payment | .customer_id, .staff_id | unique | order_by(.customer_id-) | .customer_id, count:n | group_by(.customer_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "2"), assertSinkCellString(2, 0, "597")},
		},
		{
			// The order_by names the joined table's store_id with its table, as the
			// projection before it does: the ordering reaches the last projection.
			name:         "unique-join-order-by-qualified-joined-col-project",
			in:           `@sakila | .payment | .customer_id, .staff_id | unique | join(.customer, .customer_id) | .customer.store_id, .staff_id | unique | order_by(.customer.store_id-, .staff_id-) | .store_id:s, .staff_id`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "2"),
				assertSinkCellString(1, 1, "1"), assertSinkCellString(3, 0, "1"), assertSinkCellString(3, 1, "1"),
			},
		},
		{
			// The same, with the order_by before a projection that names
			// the joined table: the ordering reaches the row range.
			name:         "unique-join-order-by-joined-col-qualified-project-range",
			in:           `@sakila | .payment | .customer_id, .staff_id | unique | join(.customer, .customer_id) | order_by(.customer.store_id-, .staff_id-) | .customer.store_id:s, .staff_id | unique | .s, .staff_id:t | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "2"), assertSinkCellString(2, 0, "1")},
		},
		{
			// In a join, the projection's film_id alias would shadow the sort
			// column, whose table the projection names: the range takes film
			// 1's first three actors.
			name:         "join-order-by-before-shadowing-alias-range",
			in:           `@sakila | .actor | join(.film_actor, .actor_id) | order_by(.film_id, .actor.actor_id) | 1000-.film_actor.film_id:film_id, .film_actor.film_id:original, .actor.actor_id | .[0:3] | where(.original > 0)`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "999"), assertSinkCellString(0, 1, "1"), assertSinkCellString(0, 2, "1"),
				assertSinkCellString(2, 2, "20"),
			},
		},
		{
			// The order_by names the count's alias alone, and its ordering
			// reaches a row range after the unique and the where.
			name:         "order-by-alias-only-before-aggregate-unique-where-range",
			in:           `@sakila | .payment | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | unique | where(.n > 30) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "148"), assertSinkCellString(0, 1, "46"), assertSinkCellString(2, 0, "144")},
		},
		{
			// The where reads amount, which the unique didn't keep.
			name:            "unique-where-dropped-col",
			in:              `@sakila | .payment | .customer_id | unique | where(.amount > 10) | count`,
			wantErrContains: "column {.amount} isn't selected by the subquery",
		},
		{
			// The where reads a column that the unique kept: it filters in
			// the same SELECT, which keeps the same distinct rows.
			name:    "unique-where-kept-col",
			in:      `@sakila | .actor | .first_name | unique | where(.first_name == "NICK")`,
			wantSQL: `SELECT DISTINCT "first_name" FROM "actor" WHERE "first_name" = 'NICK'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT `first_name` FROM `actor` WHERE `first_name` = 'NICK'",
				drivertype.ClickHouse: "SELECT DISTINCT `first_name` FROM `actor` WHERE `first_name` = 'NICK'",
			},
			wantRecCount: 1,
		},
		{
			// The unique kept first_name, as fn: the where still reads it
			// by its own name.
			name:         "unique-where-kept-col-renamed",
			in:           `@sakila | .actor | .first_name:fn | unique | where(.first_name == "NICK")`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "NICK")},
		},
		{
			// The unique kept the doubled amount, not the amount.
			name:            "unique-where-dropped-col-computed",
			in:              `@sakila | .payment | .customer_id, .amount*2:d | unique | where(.amount > 10) | count`,
			wantErrContains: "column {.amount} isn't selected by the subquery",
		},
		{
			// The where applies before the grouping, to the rows of the
			// unique, which didn't keep amount.
			name:            "unique-group-by-where-dropped-col-aggregate",
			in:              `@sakila | .payment | .customer_id | unique | group_by(.customer_id) | where(.amount > 10) | .customer_id, count:n | order_by(.customer_id)`,
			wantErrContains: "column {.amount} isn't selected by the subquery",
		},
		{
			// The unique kept the actor's first_name, not the film_actor's
			// film_id.
			name:            "join-unique-where-dropped-col",
			in:              `@sakila | .actor | join(.film_actor, .actor_id) | .actor.first_name | unique | where(.film_actor.film_id > 990) | count`,
			wantErrContains: "column {.film_actor.film_id} isn't selected by the subquery",
		},
		{
			// The unique kept the actor's actor_id, not the film_actor's.
			name:            "join-unique-where-other-table-col",
			in:              `@sakila | .actor | join(.film_actor, .actor_id) | .actor.actor_id | unique | where(.film_actor.actor_id > 190) | count`,
			wantErrContains: "column {.film_actor.actor_id} isn't selected by the subquery",
		},
		{
			name:         "join-unique-where-kept-col",
			in:           `@sakila | .actor | join(.film_actor, .actor_id) | .actor.first_name, .film_actor.film_id | unique | where(.film_actor.film_id > 990) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(48))},
		},
		{
			// The order_by sorts on actor_id, which the unique didn't keep.
			name:            "unique-order-by-dropped-col-range",
			in:              `@sakila | .actor | .first_name | unique | order_by(.actor_id) | .[0:3]`,
			wantErrContains: "column {.actor_id} isn't selected by the subquery",
		},
		{
			// The unique kept first_name, as fn: the order_by still sorts on
			// it by its own name.
			name:         "unique-order-by-kept-col-renamed-range",
			in:           `@sakila | .actor | .first_name:fn | unique | order_by(.first_name-) | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(2, 0, "WILLIAM")},
			override: driverMap{
				drivertype.Databricks: "SELECT DISTINCT `first_name` AS `fn` FROM `actor` ORDER BY 1 DESC LIMIT 3 OFFSET 0",
			},
		},
		{
			// Carry the ordering into a second unique that renames the key.
			name:         "unique-carries-order-by-into-renamed-projection",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | order_by(.actor_id-) | .first_name, .actor_id:id | unique | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 1, "200"), assertSinkCellString(1, 1, "199"), assertSinkCellString(2, 1, "198"),
			},
		},
		{
			// The unique of the groups kept customer_id and the count, not
			// amount.
			name:            "aggregate-unique-order-by-dropped-col-range",
			in:              `@sakila | .payment | .customer_id, count:n | group_by(.customer_id) | unique | order_by(.amount) | .[0:3]`,
			wantErrContains: "column {.amount} isn't selected by the subquery",
		},
		{
			// The order_by precedes the projection: it sorts on the table's
			// actor_id, not the computed actor_id alias, as it does without
			// the row range, and with a segment after the range.
			name:    "order-by-before-shadowing-alias-range",
			in:      `@sakila | .actor | order_by(.actor_id) | 1000-.actor_id:actor_id | .[0:3]`,
			wantSQL: `SELECT 1000-"actor_id" AS "actor_id" FROM "actor" ORDER BY "actor"."actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor`.`actor_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT 1000-`actor`.`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor`.`actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1000-"actor_id" AS "actor_id" FROM "actor" ORDER BY "actor"."actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"ACTOR_ID" AS "ACTOR_ID" FROM "ACTOR" ORDER BY "ACTOR"."ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "999"), assertSinkCellString(2, 0, "997")},
		},
		{
			name:         "order-by-before-shadowing-alias-range-where",
			in:           `@sakila | .actor | order_by(.actor_id) | 1000-.actor_id:actor_id | .[0:3] | where(.actor_id > 0)`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "999"), assertSinkCellString(2, 0, "997")},
		},
		{
			// The window of rownum() sorts on the same column as the ORDER
			// BY: the rows are numbered in their order.
			name:         "order-by-before-shadowing-alias-rownum-range",
			in:           `@sakila | .actor | order_by(.actor_id) | rownum():rn, 1000-.actor_id:actor_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "999"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "997"),
			},
		},
		{
			// The order_by sorts on the group key, which the GROUP BY also
			// names by its table: the three highest customer IDs.
			name:    "order-by-group-key-before-shadowing-alias-range",
			in:      `@sakila | .payment | order_by(.customer_id-) | group_by(.customer_id) | 1000-.customer_id:customer_id, count:n | .[0:3]`,
			wantSQL: `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT 1000-`payment`.`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"CUSTOMER_ID" AS "CUSTOMER_ID", count(*) AS "N" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "19"), assertSinkCellString(2, 0, "403")},
		},
		{
			// The projection repeats the sort column's name: the order_by,
			// which precedes it, sorts on the table's actor_id. ClickHouse
			// resolves the projection's own actor_id to the alias: see #1635.
			name: "order-by-before-repeated-col-name-range",
			in:   `@sakila | .actor | order_by(.actor_id) | .actor_id, 1000-.actor_id:actor_id | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "999"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "997"),
			},
		},
		{
			// As above, with a result column name that differs only in case.
			name:         "order-by-before-repeated-col-name-case-range",
			in:           `@sakila | .actor | order_by(.actor_id) | .actor_id, .first_name:ACTOR_ID | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellValue(0, 1, "PENELOPE"),
				assertSinkCellString(2, 0, "3"), assertSinkCellValue(2, 1, "ED"),
			},
		},
		{
			// The group key names the alias of the result column that
			// selects actor_id, so the query can sort on the table's
			// actor_id. SQL Server can't group by an alias, and ClickHouse
			// resolves the projection's own actor_id to the alias: see #1635.
			name:                   "order-by-before-shadowing-alias-group-by-alias-range",
			in:                     `@sakila | .actor | order_by(.actor_id) | .actor_id:id, 1000-.actor_id:actor_id, count:n | group_by(.id) | .[0:3]`,
			minDBVersion:           groupAliasMinVersion,
			wantErrBelowMinVersion: aliasError("GROUP BY", "ID"),
			override: driverMap{
				drivertype.Oracle: `SELECT "ACTOR_ID" AS "ID", 1000-"ACTOR_ID" AS "ACTOR_ID", count(*) AS "N" FROM "ACTOR" GROUP BY "ID" ORDER BY "ACTOR"."ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "999"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "997"),
			},
		},
		{
			// The order_by is written before the projection, after the
			// group_by: it sorts the groups on the group key, not on the
			// computed customer_id alias, as it does without the row range,
			// and when it's written before the group_by.
			name:    "group-by-order-by-key-before-shadowing-alias-range",
			in:      `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id-) | 1000-.customer_id:customer_id, count:n | .[0:3]`,
			wantSQL: `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT 1000-`payment`.`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"CUSTOMER_ID" AS "CUSTOMER_ID", count(*) AS "N" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "19"), assertSinkCellString(2, 0, "403")},
		},
		{
			// As above, where the alias that takes the group key's name is
			// the count. ClickHouse resolves the projection's own
			// customer_id to the alias: see #1635.
			name: "group-by-order-by-key-before-aggregate-alias-range",
			in:   `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id-) | .customer_id:x, count:customer_id | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "19"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "25"),
			},
		},
		{
			// As above, reading from a subquery: the order_by sorts the
			// groups on the subquery's customer_id.
			name:         "unique-group-by-order-by-key-before-shadowing-alias-range",
			in:           `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | order_by(.customer_id-) | 1000-.customer_id:customer_id, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "8"),
				assertSinkCellString(2, 0, "403"), assertSinkCellString(2, 1, "7"),
			},
		},
		{
			// The subquery has a column amount, and the join's projection gives
			// that name to an expression: the amount of the group_by, and of the
			// order_by, could be either.
			name:            "unique-join-group-by-order-by-key-before-shadowing-alias-range",
			in:              `@sakila | .payment | .customer_id, .amount | unique | join(.customer, .customer_id) | group_by(.amount) | order_by(.amount) | 100-.amount:amount, count:n | .[0:3]`,
			wantErrContains: "column {.amount} is ambiguous, in a join after unique or a row range",
		},
		{
			// The where reads the range's rows as a subquery, which keeps
			// their order: it sorts on id, the result column that selects
			// the group key, not on the customer_id alias. ClickHouse
			// resolves the projection's own customer_id to the alias: see
			// #1635.
			name: "group-by-order-by-key-before-shadowing-alias-range-where",
			in:   `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id-) | .customer_id:id, 1000-.customer_id:customer_id, count:n | .[0:3] | where(.n > 0)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "401"), assertSinkCellString(0, 2, "19"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "403"), assertSinkCellString(2, 2, "25"),
			},
		},
		{
			// As above, reading from a subquery.
			name: "unique-group-by-order-by-key-before-shadowing-alias-range-where",
			in:   `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | order_by(.customer_id-) | .customer_id:id, 1000-.customer_id:customer_id, count:n | .[0:3] | where(.n > 0)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "401"), assertSinkCellString(0, 2, "8"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "403"), assertSinkCellString(2, 2, "7"),
			},
		},
		{
			// A unique of the groups can sort on the group key, since it
			// selects it, as id.
			name: "unique-group-by-unique-order-by-key-before-shadowing-alias-range",
			in:   `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | unique | order_by(.customer_id-) | .customer_id:id, 1000-.customer_id:customer_id, count:n | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "401"), assertSinkCellString(0, 2, "8"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "403"), assertSinkCellString(2, 2, "7"),
			},
		},
		{
			// The grouped query doesn't select customer_id, but it groups
			// by it, so it sorts its groups on it: the three highest
			// customer IDs.
			name:         "unique-order-by-group-by-key-not-selected-range",
			in:           `@sakila | .payment | .customer_id, .amount | unique | order_by(.customer_id-) | group_by(.customer_id) | max(.customer_id):m, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "8"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "7"),
			},
		},
		{
			// As above, where the count takes the group key's name.
			name:         "unique-order-by-group-by-key-aggregate-alias-range",
			in:           `@sakila | .payment | .customer_id, .amount | unique | order_by(.customer_id-) | group_by(.customer_id) | count:customer_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "8"), assertSinkCellString(1, 0, "7"), assertSinkCellString(2, 0, "7")},
		},
		{
			// As above, after a unique of every column. The subquery's
			// columns aren't known, but it sorts on customer_id, so it has
			// that column, and the group_by, which precedes the projection,
			// groups by it: the counts of customers 599, 598 and 597.
			// ClickHouse groups by the count's alias: see #1635.
			name: "unique-all-order-by-group-by-key-aggregate-alias-range",
			in:   `@sakila | .payment | unique | order_by(.customer_id-) | group_by(.customer_id) | count:customer_id | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25")},
		},
		{
			// As above, without the row range: the groups are still sorted.
			name: "unique-all-order-by-group-by-key-aggregate-alias",
			in:   `@sakila | .payment | unique | order_by(.customer_id-) | group_by(.customer_id) | count:customer_id`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25")},
		},
		{
			// The grouped query neither selects customer_id nor groups by
			// it: its groups can't be sorted on it.
			name:            "unique-order-by-group-by-other-key-range",
			in:              `@sakila | .payment | .customer_id, .staff_id | unique | order_by(.customer_id-, .staff_id-) | .staff_id, count:n | group_by(.staff_id) | .[0:1]`,
			wantErrContains: "the ordering of {order_by(.customer_id-,.staff_id-)} can't reach the row range {.[0:1]}",
		},
		{
			// The second unique selects the payment's amount, under the
			// name amount: the where reads that column, not the first
			// unique's amount column, which holds the customer IDs.
			// ClickHouse resolves the first projection's own amount to the
			// alias: see #1635.
			name: "unique-qualified-col-unique-where-result-col",
			in:   `@sakila | .payment | .customer_id:amount, .amount:x | unique | .payment.amount | unique | where(.amount > 300) | count`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "0")},
		},
		{
			// The second unique kept the customer's last_name, as family,
			// not the subquery's last_name, which is actor_last.
			name:            "unique-join-qualified-col-unique-where-dropped-col",
			in:              `@sakila | .actor | .actor_id, .first_name, .last_name:actor_last | unique | join(.customer, .first_name) | .customer.last_name:family | unique | where(.last_name == "DAVIS")`,
			wantErrContains: "column {.last_name} isn't selected by the subquery",
		},
		{
			// After a subquery, a column that the unique kept with its
			// table, under another name, isn't read without its table.
			name:            "unique-qualified-col-renamed-unique-where",
			in:              `@sakila | .actor | .first_name, .last_name | unique | .actor.first_name:fn | unique | where(.first_name == "NICK")`,
			wantErrContains: "column {.first_name} isn't selected by the subquery",
		},
		{
			name:         "unique-qualified-col-unique-where",
			in:           `@sakila | .actor | .first_name, .last_name | unique | .actor.first_name | unique | where(.first_name == "NICK")`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "NICK")},
		},
		{
			// The second unique kept first_name, without its table: that's
			// the first unique's column of that name, which holds a's first
			// name. The where reads it.
			name:         "self-join-unique-unique-where-qualified-col",
			in:           `@sakila | .actor:a | join(.actor:b, .a.last_name == .b.last_name) | .a.first_name, .b.first_name | unique | .first_name | unique | where(.a.first_name == "PENELOPE")`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "PENELOPE")},
		},
		{
			// As above. The second unique didn't keep b's first name, which is
			// the first unique's other first_name column. The where doesn't
			// filter on a's first name in its place, nor does it filter the
			// first unique's rows.
			name:            "self-join-unique-unique-where-qualified-col-not-kept",
			in:              `@sakila | .actor:a | join(.actor:b, .a.last_name == .b.last_name) | .a.first_name, .b.first_name | unique | .first_name | unique | where(.b.first_name == "PENELOPE")`,
			wantErrContains: "column {.b.first_name} isn't selected by the subquery",
		},
		{
			// The projection selects the payment's amount under the name
			// amount, which is another column of the subquery: the where
			// after it reads the projection's column, as a subquery.
			// ClickHouse resolves the first projection's own amount to the
			// alias: see #1635.
			name: "unique-qualified-col-where-result-col",
			in:   `@sakila | .payment | .customer_id:amount, .amount:x | unique | .payment.amount | where(.amount > 300) | count`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "0")},
		},
		{
			// As above, through a second subquery, which selects the two
			// columns by the names that the first gave them: its amount is
			// still the customer's id, not the payment's amount.
			name: "unique-unique-qualified-col-where-result-col",
			in:   `@sakila | .payment | .customer_id:amount, .amount:x | unique | .amount, .x | unique | .payment.amount | where(.amount > 300) | count`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "0")},
		},
		{
			// The subquery holds amount under its own name, so the where
			// filters in the projection's SELECT, and can read a column that
			// the projection doesn't select.
			name:         "unique-qualified-col-where-other-col",
			in:           `@sakila | .payment | .customer_id, .amount | unique | .payment.amount | where(.amount > 11 && .customer_id < 100) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1")},
		},
		{
			// x and X are two columns: the second unique kept only x.
			name:            "unique-col-unique-where-other-case",
			in:              `@sakila | .actor | .actor_id:x, 1000-.actor_id:X | unique | .x | unique | where(.X > 900) | count`,
			wantErrContains: "column {.X} isn't selected by the subquery",
		},
		{
			name:         "unique-col-unique-where-same-case",
			in:           `@sakila | .actor | .actor_id:x, 1000-.actor_id:X | unique | .x | unique | where(.x > 900) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "0")},
		},
		{
			// Likewise for an alias, in an order_by: the second unique kept
			// a, the first names, and not the first subquery's A, the actor
			// IDs.
			name:            "unique-alias-unique-order-by-other-case",
			in:              `@sakila | .actor | .actor_id:A, .first_name | unique | .first_name:a | unique | order_by(.A) | .[0:3]`,
			wantErrContains: "column {.A} isn't selected by the subquery",
		},
		{
			name:         "unique-alias-unique-order-by-same-case",
			in:           `@sakila | .actor | .actor_id:A, .first_name | unique | .first_name:a | unique | order_by(.a-) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(1, 0, "WOODY"), assertSinkCellValue(2, 0, "WILLIAM"),
			},
		},
		{
			// The order_by names a result column that isn't a column of the
			// subquery: it sorts on that result column, though it precedes
			// the projection.
			name:         "unique-order-by-later-alias-range",
			in:           `@sakila | .actor | .first_name, .last_name | unique | order_by(.x-) | .first_name:x | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(1, 0, "WOODY"), assertSinkCellValue(2, 0, "WOODY"),
			},
		},
		{
			// The query that reads the sorted rows keeps their order.
			name:         "unique-order-by-later-alias-range-where",
			in:           `@sakila | .actor | .first_name, .last_name | unique | order_by(.x-) | .first_name:x | .[0:3] | where(.x != "ZERO")`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "WOODY"), assertSinkCellValue(1, 0, "WOODY")},
		},
		{
			// The ordering on the result column x moves out to the SELECT
			// of the row range.
			name:         "unique-order-by-later-alias-unique-project-range",
			in:           `@sakila | .actor | .first_name, .last_name | unique | order_by(.x-) | .first_name:x | unique | .x | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(1, 0, "WOODY"), assertSinkCellValue(2, 0, "WILLIAM"),
			},
		},
		{
			name:         "unique-order-by-later-aggregate-alias-range",
			in:           `@sakila | .payment | .customer_id, .amount | unique | order_by(.n-) | .customer_id, count:n | group_by(.customer_id) | .[0:2]`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "448"), assertSinkCellString(0, 1, "13"),
				assertSinkCellString(1, 0, "163"), assertSinkCellString(1, 1, "12"),
			},
		},
		{
			name:         "unique-order-by-later-aggregate-alias-range-where",
			in:           `@sakila | .payment | .customer_id, .amount | unique | order_by(.n-) | .customer_id, count:n | group_by(.customer_id) | .[0:2] | where(.n > 0)`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "448"), assertSinkCellString(0, 1, "13"),
				assertSinkCellString(1, 0, "163"), assertSinkCellString(1, 1, "12"),
			},
		},
		{
			// The grouped query selects one sort column, and groups by the
			// other: it sorts its groups on both.
			name:         "unique-order-by-aggregate-group-by-unselected-key-range",
			in:           `@sakila | .payment | .customer_id, .staff_id, .payment_id | unique | order_by(.customer_id-, .staff_id-) | .customer_id, count:n | group_by(.customer_id, .staff_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "11"),
				assertSinkCellString(1, 0, "599"), assertSinkCellString(1, 1, "8"),
				assertSinkCellString(2, 0, "598"), assertSinkCellString(2, 1, "12"),
			},
		},
		{
			// The order_by between the group_by and its projection sorts on
			// the group key, film_actor's film_id, which the projection reads
			// with its table: not on the film_id alias.
			name:         "unique-join-group-by-order-by-joined-key-shadowing-alias-range",
			in:           `@sakila | .actor | .actor_id | unique | join(.film_actor, .actor_id) | group_by(.film_actor.film_id) | order_by(.film_actor.film_id-) | .film_actor.film_id:orig, 1000-.film_actor.film_id:film_id, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1000"), assertSinkCellString(0, 1, "0"), assertSinkCellString(0, 2, "3"),
				assertSinkCellString(2, 0, "998"), assertSinkCellString(2, 1, "2"), assertSinkCellString(2, 2, "6"),
			},
		},
		{
			// A group key that's a column of the subquery, whose columns aren't
			// known: the group_by, the order_by and the projection name it with
			// its table. The order_by sorts on it, and not on the alias staff_id.
			name:         "unique-group-by-join-order-by-key-shadowing-alias-range",
			in:           `@sakila | .payment | unique | group_by(.payment.staff_id) | join(.customer, .customer_id) | order_by(.payment.staff_id-) | 10-.payment.staff_id:staff_id, count:n | .[0:3]`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "8"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "9"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			// The outer query keeps the groups' order: it sorts on k, the
			// result column that selects the group key.
			name:         "unique-group-by-join-order-by-key-shadowing-alias-range-where",
			in:           `@sakila | .payment | unique | group_by(.payment.staff_id) | join(.customer, .customer_id) | order_by(.payment.staff_id-) | .payment.staff_id:k, 10-.payment.staff_id:staff_id, count:n | .[0:3] | where(.n > 0)`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "8"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "9"),
			},
		},
		{
			// The group key names the alias of the result column that
			// selects actor_id: the order_by sorts on the subquery's
			// actor_id, not on the computed actor_id. ClickHouse resolves the
			// projection's own actor_id to the alias: see #1635.
			name: "unique-group-by-alias-order-by-key-shadowing-alias-range",
			in:   `@sakila | .actor | .actor_id | unique | group_by(.id) | order_by(.actor_id) | .actor_id:id, 1000-.actor_id:actor_id, count:n | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "999"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "997"),
			},
		},
		{
			// As above, after a unique that selects every column. SQL Server
			// can't group by an alias.
			name:                   "unique-all-group-by-alias-order-by-key-shadowing-alias-range",
			in:                     `@sakila | .actor | unique | group_by(.id) | order_by(.actor_id) | .actor_id:id, 1000-.actor_id:actor_id, count:n | .[0:3]`,
			minDBVersion:           groupAliasMinVersion,
			wantErrBelowMinVersion: aliasError("GROUP BY", "ID"),
			override: driverMap{
				drivertype.Oracle: `SELECT "ACTOR_ID" AS "ID", 1000-"ACTOR_ID" AS "ACTOR_ID", count(*) AS "N" FROM (SELECT DISTINCT * FROM "ACTOR") "ACTOR" GROUP BY "ID" ORDER BY "ACTOR"."ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "999"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "997"),
			},
		},
		{
			// The subquery renames its two customer_id columns: the order_by
			// still sorts on the table's customer_id, not on the computed
			// column's expression.
			name:         "group-by-order-by-key-colliding-alias-range-where",
			in:           `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id-) | .customer_id, 1000-.customer_id:customer_id, count:n | .[0:3] | where(.n > 0)`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "401"), assertSinkCellString(0, 2, "19"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "403"), assertSinkCellString(2, 2, "25"),
			},
		},
		{
			// The order_by is written before the projection that the
			// group_by groups, and the unique puts it in a later SELECT: it
			// sorts on sk, the result column that selects the group key.
			name:         "unique-group-by-unique-order-by-key-renamed",
			in:           `@sakila | .payment | unique | group_by(.staff_id) | unique | order_by(.staff_id-) | .payment.staff_id:sk, count:n`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			// A SELECT DISTINCT sorts only on the columns that it selects.
			// This one doesn't select the group key, so the order_by sorts
			// on the result column that has the key's name: customers 599,
			// 598 and 597. With the key selected too, it sorts on the key:
			// customers 1, 2 and 3.
			name:         "unique-group-by-unique-order-by-unselected-key-shadowing-alias-range",
			in:           `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | unique | order_by(.customer_id) | 1000-.customer_id:customer_id, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "8"),
				assertSinkCellString(1, 0, "402"), assertSinkCellString(1, 1, "7"),
				assertSinkCellString(2, 0, "403"), assertSinkCellString(2, 1, "7"),
			},
		},
		{
			// ClickHouse resolves the projection's customer_id to the alias:
			// see #1635.
			name: "unique-group-by-unique-order-by-selected-key-shadowing-alias-range",
			in:   `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | unique | order_by(.customer_id) | .customer_id:k, 1000-.customer_id:customer_id, count:n | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "999"), assertSinkCellString(0, 2, "8"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "998"), assertSinkCellString(1, 2, "6"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "997"), assertSinkCellString(2, 2, "10"),
			},
		},
		{
			name:         "unique-group-by-unique-order-by-key-renamed-range",
			in:           `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | unique | order_by(.customer_id-) | .payment.customer_id:n, count:c | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "8"),
				assertSinkCellString(1, 0, "598"), assertSinkCellString(1, 1, "7"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "7"),
			},
		},
		{
			// As above, where the count takes a group key's name, and the
			// order_by names the other key with its table. ClickHouse binds
			// n's customer_id to the count's alias: see #1635.
			name: "unique-group-by-unique-order-by-qualified-key-shadowing-alias-range",
			in:   `@sakila | .payment | .customer_id, .staff_id, .amount | unique | group_by(.customer_id, .staff_id) | unique | order_by(.payment.staff_id, .customer_id-) | .staff_id:sk, .customer_id:n, count:customer_id | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "599"), assertSinkCellString(0, 2, "5"),
				assertSinkCellString(2, 0, "1"), assertSinkCellString(2, 1, "597"), assertSinkCellString(2, 2, "6"),
			},
		},
		{
			// The row range puts the order_by in a later SELECT than the
			// projection: it sorts the five groups on n, which selects the
			// group key, not on the count that takes the key's name.
			// ClickHouse groups by the alias: see #1635.
			name: "group-by-range-order-by-key-shadowing-aggregate-alias",
			in:   `@sakila | .payment | where(.customer_id <= 5) | group_by(.customer_id) | .[0:5] | order_by(.customer_id-) | .customer_id:n, count:customer_id`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 5,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "5"), assertSinkCellString(0, 1, "38"),
				assertSinkCellString(1, 0, "4"), assertSinkCellString(1, 1, "22"),
				assertSinkCellString(4, 0, "1"), assertSinkCellString(4, 1, "32"),
			},
		},
		{
			// As above: the query that reads the sorted groups keeps their
			// order.
			name: "group-by-range-order-by-key-shadowing-aggregate-alias-where",
			in:   `@sakila | .payment | where(.customer_id <= 5) | group_by(.customer_id) | .[0:5] | order_by(.customer_id-) | .customer_id:n, count:customer_id | where(.n > 2)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "5"), assertSinkCellString(1, 0, "4"), assertSinkCellString(2, 0, "3"),
			},
		},
		{
			// As above, where the order_by names the group key twice: the
			// later SELECT sorts on n once. SQL Server rejects a column
			// that's repeated in ORDER BY.
			name:    "group-by-range-order-by-repeated-key-shadowing-aggregate-alias",
			in:      `@sakila | .payment | where(.customer_id <= 5) | group_by(.customer_id) | .[0:5] | order_by(.customer_id-, .payment.customer_id) | .customer_id:n, count:customer_id`,
			wantSQL: `SELECT * FROM (SELECT "customer_id" AS "n", count(*) AS "customer_id" FROM "payment" WHERE "customer_id" <= 5 GROUP BY "payment"."customer_id" LIMIT 5 OFFSET 0) "payment" ORDER BY "payment"."n" DESC`,
			override: driverMap{
				drivertype.MySQL:  "SELECT * FROM (SELECT `customer_id` AS `n`, count(*) AS `customer_id` FROM `payment` WHERE `customer_id` <= 5 GROUP BY `payment`.`customer_id` LIMIT 5 OFFSET 0) `payment` ORDER BY `payment`.`n` DESC",
				drivertype.MSSQL:  `SELECT * FROM (SELECT "customer_id" AS "n", count(*) AS "customer_id" FROM "payment" WHERE "customer_id" <= 5 GROUP BY "payment"."customer_id" ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "payment" ORDER BY "payment"."n" DESC`,
				drivertype.Oracle: `SELECT * FROM (SELECT "CUSTOMER_ID" AS "N", count(*) AS "CUSTOMER_ID" FROM "PAYMENT" WHERE "CUSTOMER_ID" <= 5 GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "PAYMENT" ORDER BY "PAYMENT"."N" DESC`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 5,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "5"), assertSinkCellString(0, 1, "38"),
				assertSinkCellString(1, 0, "4"), assertSinkCellString(1, 1, "22"),
				assertSinkCellString(4, 0, "1"), assertSinkCellString(4, 1, "32"),
			},
		},
		{
			name: "group-by-range-order-by-keys-shadowing-aggregate-alias",
			in:   `@sakila | .payment | where(.customer_id <= 3) | group_by(.customer_id, .staff_id) | .[0:6] | order_by(.staff_id-, .customer_id-) | .customer_id:n, .staff_id, count:customer_id`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 6,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "3"), assertSinkCellString(0, 1, "2"), assertSinkCellString(0, 2, "12"),
				assertSinkCellString(2, 0, "1"), assertSinkCellString(2, 1, "2"), assertSinkCellString(2, 2, "15"),
				assertSinkCellString(5, 0, "1"), assertSinkCellString(5, 1, "1"), assertSinkCellString(5, 2, "17"),
			},
		},
		{
			// The projection doesn't select the group key that the order_by
			// sorts on, so the query that reads the five groups can't sort
			// them on it.
			name:            "group-by-range-order-by-key-not-selected",
			in:              `@sakila | .payment | where(.customer_id <= 5) | group_by(.customer_id) | .[0:5] | order_by(.customer_id-) | count:n`,
			wantErrContains: "column {.customer_id} isn't selected by the subquery",
		},
		{
			// The row range puts the order_by in a later SELECT than the
			// projection, where it sorts on n, which selects the group key.
			// The count reads that SELECT as a subquery, so its ORDER BY
			// isn't rendered: the name staff_id, which that SELECT doesn't
			// have, is still the group key of the query that the order_by
			// is written in.
			name:         "group-by-range-order-by-key-renamed-unique-count",
			in:           `@sakila | .payment | group_by(.staff_id) | .[0:5] | order_by(.staff_id-) | .payment.staff_id:n, count:c | unique | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2")},
		},
		{
			// The order_by names the group key customer_id, which is the
			// subquery's column c. The where reads the grouped query as a
			// subquery, so its ORDER BY isn't rendered: the name is the
			// group key there too.
			name:         "unique-group-by-qualified-key-order-by-key-where",
			in:           `@sakila | .payment | .payment.customer_id:c, .payment_id | unique | group_by(.payment.customer_id) | count:n | order_by(.customer_id-) | where(.n > 40)`,
			wantRecCount: 5,
		},
		{
			// An order_by that isn't rendered names a column of a table that
			// the query doesn't read.
			name:            "unique-projection-order-by-unknown-table-col-projection",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.x, .bogus.first_name) | .y:x`,
			wantErrContains: "column {.bogus.first_name} isn't selected by the subquery",
		},
		{
			name:            "unique-order-by-unknown-table-moved-out-of-first-select",
			in:              `@sakila | .actor | .first_name | unique | order_by(.bogus.first_name-) | .first_name:f | .[0:5]`,
			wantErrContains: "column {.bogus.first_name} names an unknown table",
		},
		{
			name:         "unique-order-by-table-alias-moved-out-of-first-select",
			in:           `@sakila | .actor:a | .first_name | unique | order_by(.a.first_name-) | .first_name:f | .[0:5]`,
			wantRecCount: 5,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "ZERO"), assertSinkCellString(1, 0, "WOODY")},
		},
		{
			name:         "unique-order-by-hidden-key-through-where",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | order_by(.actor_id-) | .actor_id+0:id, .first_name:fn | where(.fn != "ZZZ")`,
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(199, 0, "1"),
				func(tb testing.TB, sink *testh.RecordSink) {
					tb.Helper()
					require.Len(tb, sink.Recs[0], 2)
				},
			},
		},
		{
			// Keep the visible alias and the original order when the WHERE
			// reads the projection of the ranged rows.
			name:         "unique-order-by-hidden-key-keeps-user-alias-through-range",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | order_by(.actor_id-) | .first_name:sq_order | .[0:5] | where(.sq_order != "MARY")`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "THORA"), assertSinkCellString(1, 0, "JULIA"),
				assertSinkCellString(2, 0, "REESE"), assertSinkCellString(3, 0, "BELA"),
				func(tb testing.TB, sink *testh.RecordSink) {
					tb.Helper()
					require.Len(tb, sink.Recs[0], 1)
				},
			},
		},
		{
			// A join that follows a unique selects every column of the subquery and
			// of the joined table, unless a projection follows it. A query can't
			// read those as a subquery: two of them can share a name. So the join
			// has to select its columns before a unique.
			name:            "unique-join-order-by-joined-table-col-unique-count",
			in:              `@sakila | .actor | .actor_id, .first_name | unique | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | order_by(.film_actor.film_id) | unique | count`,
			wantErrContains: "a join after unique or a row range selects no columns before {unique}",
		},
		{
			// The subquery's columns aren't known, and the projection reads
			// staff_id: the order_by sorts on sk, which selects it.
			// ClickHouse binds sk's staff_id to the count's alias: see #1635.
			name: "unique-group-by-range-order-by-key-shadowing-aggregate-alias",
			in:   `@sakila | .payment | unique | group_by(.staff_id) | .[0:5] | order_by(.staff_id-) | .staff_id:sk, count:staff_id`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			// The order_by sorts on a later aggregate's alias after a bare
			// unique, even though the columns of the unique aren't known.
			name:         "unique-all-order-by-later-aggregate-alias",
			in:           `@sakila | .payment | unique | order_by(.n-) | .customer_id, count:n | group_by(.customer_id)`,
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "46"), assertSinkCellString(1, 1, "45")},
		},
		{
			name:         "unique-all-order-by-later-aggregate-alias-range",
			in:           `@sakila | .payment | unique | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "148"), assertSinkCellString(1, 0, "526"), assertSinkCellString(2, 0, "144"),
			},
		},
		{
			// As above, after a row range, which covers all 16049 payments.
			name:         "range-order-by-later-aggregate-alias",
			in:           `@sakila | .payment | .[0:20000] | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id)`,
			wantRecCount: 599,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "148"), assertSinkCellString(1, 0, "526"), assertSinkCellString(2, 0, "144"),
			},
		},
		{
			name:         "range-order-by-later-aggregate-alias-having",
			in:           `@sakila | .payment | .[0:20000] | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | having(.n > 41)`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "148"), assertSinkCellString(1, 0, "526"),
				assertSinkCellString(2, 0, "144"), assertSinkCellString(3, 0, "236"),
			},
		},
		{
			// The row range ".[]", which does nothing, doesn't matter.
			name:         "unique-order-by-all-rows-later-aggregate-alias",
			in:           `@sakila | .payment | unique | order_by(.n-) | .[] | .customer_id, count:n | group_by(.customer_id)`,
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "46"), assertSinkCellString(1, 1, "45")},
		},
		{
			name:         "unique-order-by-join-later-aggregate-alias",
			in:           `@sakila | .payment | unique | order_by(.n-) | join(.customer, .customer_id) | .customer.customer_id, count:n | group_by(.customer.customer_id)`,
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "46"), assertSinkCellString(1, 1, "45")},
		},
		{
			// The count's alias is also the name of the group_by's column,
			// which is what the order_by sorts on.
			name:         "unique-order-by-group-key-join-aggregate-alias",
			in:           `@sakila | .payment | unique | order_by(.customer_id-) | join(.customer:c, .customer_id) | .payment.customer_id:id, count:customer_id | group_by(.payment.customer_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(1, 0, "598"), assertSinkCellString(2, 0, "597"),
			},
		},
		{
			// As above, where the group_by names the column by its alias.
			name:         "unique-order-by-group-key-alias-join-aggregate-alias",
			in:           `@sakila | .payment | unique | order_by(.staff_id-) | join(.staff:s, .staff_id) | .payment.staff_id:id, count:staff_id | group_by(.id) | .[0:2]`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			// As above, where the group_by reads the column in a function.
			name:         "unique-order-by-all-rows-group-key-func-aggregate-alias",
			in:           `@sakila | .payment | unique | order_by(.staff_id-) | .[] | .staff_id:id, count:staff_id | group_by(_abs(.staff_id)) | .[0:2]`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "7992"), assertSinkCellString(1, 1, "8057")},
		},
		{
			// The order_by sorts the groups, after the join, where a column
			// needs its table's name.
			name:            "unique-order-by-join-later-aggregate-alias-bare-col",
			in:              `@sakila | .payment | unique | order_by(.n-, .customer_id) | join(.customer, .customer_id) | .payment.customer_id, count:n | group_by(.payment.customer_id)`,
			wantErrContains: "column {.customer_id} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The order_by follows the join, so n could be a column of either.
			name:            "unique-join-order-by-later-aggregate-alias",
			in:              `@sakila | .payment | unique | join(.customer, .customer_id) | order_by(.n-) | .payment.customer_id, count:n | group_by(.payment.customer_id)`,
			wantErrContains: "column {.n} is ambiguous, in a join after unique or a row range",
		},
		{
			name:         "unique-projection-order-by-later-aggregate-alias",
			in:           `@sakila | .payment | unique | .payment.staff_id | order_by(.n, .staff_id) | .staff_id, count:n | group_by(.payment.staff_id)`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			name: "unique-all-order-by-group-by-unique-rownum",
			in:   `@sakila | .payment | unique | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | unique | rownum():rn, .customer_id | where(.rn == 2)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "526")},
		},
		{
			// As above, where the first unique's columns are known: n can
			// only be the count, so the order_by sorts the groups, and
			// rownum() numbers them in that order. Customer 526 has the
			// second most payments. MySQL's rownum() doesn't follow the
			// query's order: see #1652.
			name: "unique-order-by-group-by-unique-rownum-where",
			in:   `@sakila | .payment | .payment_id, .customer_id | unique | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | unique | rownum():rn, .customer_id | where(.rn == 2)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "526")},
		},
		{
			// The group key names the alias of the result column that selects
			// film_actor's film_id: the order_by sorts on that column, not on
			// the computed film_id. SQL Server can't group by an alias.
			name: "unique-join-group-by-alias-order-by-joined-key-shadowing-alias-range",
			in:   `@sakila | .actor | .actor_id | unique | join(.film_actor, .actor_id) | group_by(.mykey) | order_by(.film_actor.film_id-) | .film_actor.film_id:mykey, 1000-.film_actor.film_id:film_id, count:n | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1000"), assertSinkCellString(0, 1, "0"), assertSinkCellString(0, 2, "3"),
				assertSinkCellString(2, 0, "998"), assertSinkCellString(2, 1, "2"), assertSinkCellString(2, 2, "6"),
			},
		},
		{
			// The order_by names the result column X, which differs from x
			// only in case: a database that matches names case-insensitively
			// would sort on x. The ORDER BY sorts on the column that X
			// selects.
			name:         "unique-order-by-later-case-colliding-alias-range",
			in:           `@sakila | .actor | .actor_id, .first_name, .last_name | unique | order_by(.X, .actor_id) | .first_name:x, .last_name:X, .actor_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "CHRISTIAN"), assertSinkCellValue(0, 1, "AKROYD"), assertSinkCellString(0, 2, "58"),
				assertSinkCellString(1, 2, "92"), assertSinkCellString(2, 2, "182"),
			},
		},
		{
			// The order_by names the result column id, which selects
			// actor_id: the window of rownum() sorts on that column. MySQL's
			// rownum() doesn't follow the query's order: see #1652.
			name: "unique-order-by-later-alias-rownum-range",
			in:   `@sakila | .actor | .actor_id, .first_name | unique | order_by(.id-) | .actor_id:id, rownum():rn | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "198"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// The order_by names rownum()'s own result column: the rows can't
			// be numbered in the order of their numbers, so the window has no
			// ordering.
			name:           "unique-rownum-order-by-rownum-range",
			in:             `@sakila | .actor | .first_name, .actor_id | unique | rownum():rn, .actor_id | order_by(.rn) | .[0:3]`,
			wantRecCount:   3,
			joinEngineDiff: "the rows that are numbered have no order",
			sinkFns:        []SinkTestFunc{assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "2"), assertSinkCellString(2, 0, "3")},
		},
		{
			// The order_by names its columns with their tables, so the
			// customer_id alias doesn't shadow them.
			name:         "unique-join-order-by-qualified-cols-shadowing-alias-range",
			in:           `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | order_by(.customer.customer_id-, .payment.payment_id) | .customer.customer_id:original, .payment.payment_id:customer_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "16031"),
				assertSinkCellString(2, 0, "599"), assertSinkCellString(2, 1, "16033"),
			},
		},
		{
			name:         "unique-join-order-by-qualified-col-same-alias-range",
			in:           `@sakila | .actor | .actor_id | unique | join(.film_actor, .actor_id) | order_by(.film_actor.film_id-) | .film_actor.film_id:film_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1000"), assertSinkCellString(2, 0, "1000")},
		},
		{
			// The unique's actor_id column is named id: the order_by's z can
			// only be the result column that follows it.
			name:         "unique-qualified-alias-order-by-later-alias-range",
			in:           `@sakila | .actor | .actor.actor_id:id, .actor.first_name:fn | unique | order_by(.z-, .id) | .id, .fn:z | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellValue(0, 1, "ZERO"),
				assertSinkCellString(1, 0, "28"), assertSinkCellValue(1, 1, "WOODY"),
				assertSinkCellString(2, 0, "82"), assertSinkCellValue(2, 1, "WOODY"),
			},
		},
		{
			// As above, where the order_by names actor_id. The order_by
			// follows the unique in the first SELECT, where actor_id is still
			// the table's column, which the unique selects as id: it sorts on
			// that, not on the later actor_id alias. Both of its terms sort on
			// id, which the ORDER BY names once: SQL Server rejects a repeated
			// column.
			name:    "unique-qualified-alias-order-by-renamed-col-range",
			in:      `@sakila | .actor | .actor.actor_id:id, .actor.first_name:fn | unique | order_by(.actor_id-, .id) | .id, .fn:actor_id | .[0:3]`,
			wantSQL: `SELECT "id", "fn" AS "actor_id" FROM (SELECT DISTINCT "actor"."actor_id" AS "id", "actor"."first_name" AS "fn" FROM "actor") "actor" ORDER BY "actor"."id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `id`, `fn` AS `actor_id` FROM (SELECT DISTINCT `actor`.`actor_id` AS `id`, `actor`.`first_name` AS `fn` FROM `actor`) `actor` ORDER BY `actor`.`id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `id`, `fn` AS `actor_id` FROM (SELECT DISTINCT `actor`.`actor_id` AS `id`, `actor`.`first_name` AS `fn` FROM `actor`) `actor` ORDER BY `actor`.`id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "id", "fn" AS "actor_id" FROM (SELECT DISTINCT "actor"."actor_id" AS "id", "actor"."first_name" AS "fn" FROM "actor") "actor" ORDER BY "actor"."id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ID", "FN" AS "ACTOR_ID" FROM (SELECT DISTINCT "ACTOR"."ACTOR_ID" AS "ID", "ACTOR"."FIRST_NAME" AS "FN" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "MARY"),
			},
		},
		{
			// As above, after a projection of the unique's rows. Their
			// columns are id and fn: actor_id isn't one of them, so the
			// order_by names the alias of the projection that follows it.
			name:         "unique-qualified-alias-projection-order-by-later-alias-range",
			in:           `@sakila | .actor | .actor.actor_id:id, .actor.first_name:fn | unique | .id, .fn | order_by(.actor_id-, .id) | .id, .fn:actor_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellValue(0, 1, "ZERO"),
				assertSinkCellString(2, 0, "82"), assertSinkCellValue(2, 1, "WOODY"),
			},
		},
		{
			// A query that groups its rows sorts on its group keys: the
			// order_by names the key, customer's store_id, with its table,
			// and not the count that takes its name. Store 2's customers made
			// 7,301 payments.
			name:         "unique-join-order-by-group-by-joined-key-aggregate-alias-range",
			in:           `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | order_by(.customer.store_id-) | group_by(.customer.store_id) | .customer.store_id:n, count:store_id | .[0:1]`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7301")},
		},
		{
			// As above, with the order_by after the group_by.
			name:         "unique-join-group-by-order-by-joined-key-aggregate-alias-range",
			in:           `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | group_by(.customer.store_id) | order_by(.customer.store_id-) | .customer.store_id:n, count:store_id | .[0:1]`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7301")},
		},
		{
			// As above, in a single SELECT.
			name:         "join-order-by-group-by-joined-key-aggregate-alias-range",
			in:           `@sakila | .payment | join(.customer, .customer_id) | order_by(.store_id-) | group_by(.customer.store_id) | .customer.store_id:n, count:store_id | .[0:1]`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7301")},
		},
		{
			// The subquery has a customer_id, and the join's projection gives that
			// name to an expression: the order_by's customer_id could be either.
			name:            "unique-join-group-by-order-by-shared-name-key-shadowing-alias-range",
			in:              `@sakila | .payment | .customer_id, .amount | unique | join(.customer, .customer_id) | group_by(.customer.customer_id) | order_by(.customer_id-) | .customer.customer_id:k, 1000-.customer.customer_id:customer_id, count:n | .[0:3]`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// Both the subquery and the joined table have a customer_id column, and
			// the projection gives that name to an expression. The order_by names
			// the group key with its table, customer's customer_id.
			name:         "unique-all-join-group-by-order-by-shared-name-key-shadowing-alias-range",
			in:           `@sakila | .payment | unique | join(.customer, .customer_id) | group_by(.customer.customer_id) | order_by(.customer.customer_id-) | .customer.customer_id:k, 1000-.customer.customer_id:customer_id, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "401"), assertSinkCellString(0, 2, "19"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "403"), assertSinkCellString(2, 2, "25"),
			},
		},
		{
			// The having precedes the projection, as its group_by does: it
			// filters on the subquery's customer_id, not on the computed
			// customer_id. Nine customers have an ID above 590.
			name:         "unique-group-by-having-key-before-shadowing-alias",
			in:           `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | having(.customer_id > 590) | 1000-.customer_id:customer_id, count:n | order_by(.customer_id)`,
			wantRecCount: 9,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "8"),
				assertSinkCellString(8, 0, "409"), assertSinkCellString(8, 1, "9"),
			},
		},
		{
			// As above, in a single SELECT.
			name:    "group-by-having-key-before-shadowing-alias",
			in:      `@sakila | .payment | group_by(.customer_id) | having(.customer_id > 590) | 1000-.customer_id:customer_id, count:n | order_by(.customer_id)`,
			wantSQL: `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM "payment" GROUP BY "payment"."customer_id" HAVING "payment"."customer_id" > 590 ORDER BY "customer_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` HAVING `payment`.`customer_id` > 590 ORDER BY `customer_id`",
				drivertype.ClickHouse: "SELECT 1000-`payment`.`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` HAVING `payment`.`customer_id` > 590 ORDER BY `customer_id`",
				drivertype.Oracle:     `SELECT 1000-"CUSTOMER_ID" AS "CUSTOMER_ID", count(*) AS "N" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" HAVING "PAYMENT"."CUSTOMER_ID" > 590 ORDER BY "CUSTOMER_ID"`,
			},
			wantRecCount: 9,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "19"),
				assertSinkCellString(8, 0, "409"), assertSinkCellString(8, 1, "27"),
			},
		},
		{
			// The count takes the group key's name: the having still filters
			// on the key. ClickHouse binds k's customer_id to the count's
			// alias: see #1635.
			name: "unique-group-by-having-key-before-aggregate-alias",
			in:   `@sakila | .payment | .customer_id, .amount | unique | group_by(.customer_id) | having(.customer_id > 590) | .customer_id:k, count:customer_id | order_by(.k)`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 9,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "591"), assertSinkCellString(0, 1, "9"),
				assertSinkCellString(8, 0, "599"), assertSinkCellString(8, 1, "8"),
			},
		},
		{
			// The order_by sorts on customer_id, which an earlier result
			// column's name differs from only in case. In a subquery, that
			// column is renamed, and the subquery sorts on its new name: the
			// query that reads it keeps the order.
			name:    "order-by-case-colliding-alias-range-where",
			in:      `@sakila | .payment | 1000-.customer_id:CUSTOMER_ID, .customer_id, .payment_id | order_by(.customer_id-, .payment_id) | .[30:33] | where(.payment_id > 0)`,
			wantSQL: `SELECT * FROM (SELECT 1000-"customer_id" AS "CUSTOMER_ID", "customer_id" AS "customer_id_1", "payment_id" FROM "payment" ORDER BY "customer_id_1" DESC, "payment_id" LIMIT 3 OFFSET 30) "payment" WHERE "payment"."payment_id" > 0 ORDER BY "payment"."customer_id_1" DESC, "payment"."payment_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT 1000-`customer_id` AS `CUSTOMER_ID`, `customer_id` AS `customer_id_1`, `payment_id` FROM `payment` ORDER BY `customer_id_1` DESC, `payment_id` LIMIT 3 OFFSET 30) `payment` WHERE `payment`.`payment_id` > 0 ORDER BY `payment`.`customer_id_1` DESC, `payment`.`payment_id`",
				drivertype.ClickHouse: "SELECT * FROM (SELECT 1000-`payment`.`customer_id` AS `CUSTOMER_ID`, `payment`.`customer_id` AS `customer_id_1`, `payment_id` FROM `payment` ORDER BY `customer_id_1` DESC, `payment_id` LIMIT 3 OFFSET 30) `payment` WHERE `payment`.`payment_id` > 0 ORDER BY `payment`.`customer_id_1` DESC, `payment`.`payment_id`",
				drivertype.MSSQL:      `SELECT * FROM (SELECT 1000-"customer_id" AS "CUSTOMER_ID", "customer_id" AS "customer_id_1", "payment_id" FROM "payment" ORDER BY "customer_id_1" DESC, "payment_id" OFFSET 30 ROWS FETCH NEXT 3 ROWS ONLY) "payment" WHERE "payment"."payment_id" > 0 ORDER BY "payment"."customer_id_1" DESC, "payment"."payment_id"`,
				drivertype.Oracle:     `SELECT * FROM (SELECT 1000-"CUSTOMER_ID" AS "CUSTOMER_ID", "CUSTOMER_ID" AS "CUSTOMER_ID_1", "PAYMENT_ID" FROM "PAYMENT" ORDER BY "CUSTOMER_ID_1" DESC, "PAYMENT_ID" OFFSET 30 ROWS FETCH NEXT 3 ROWS ONLY) "PAYMENT" WHERE "PAYMENT"."PAYMENT_ID" > 0 ORDER BY "PAYMENT"."CUSTOMER_ID_1" DESC, "PAYMENT"."PAYMENT_ID"`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "402"), assertSinkCellString(0, 1, "598"), assertSinkCellString(0, 2, "16020"),
				assertSinkCellString(2, 0, "402"), assertSinkCellString(2, 1, "598"), assertSinkCellString(2, 2, "16022"),
			},
		},
		{
			// The unique selects every column of the row range's query, whose
			// columns are known: x isn't one of them, so the order_by can
			// only name the result column that follows it.
			name:         "range-unique-all-order-by-later-alias",
			in:           `@sakila | .actor | .first_name, .last_name | .[0:100000] | unique | order_by(.x-) | .first_name:x`,
			wantRecCount: 199,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(1, 0, "WOODY")},
		},
		{
			// The second unique selects every column of the first, which
			// doesn't select actor_id.
			name:            "unique-where-unique-all-order-by-dropped-col",
			in:              `@sakila | .actor | .first_name:fn, .last_name | unique | where(.fn > "A") | unique | order_by(.actor_id)`,
			wantErrContains: "column {.actor_id} isn't selected by the subquery",
		},
		{
			name:            "unique-where-unique-all-order-by-dropped-col-project",
			in:              `@sakila | .actor | .first_name:fn, .last_name | unique | where(.fn > "A") | unique | order_by(.actor_id) | .fn`,
			wantErrContains: "column {.actor_id} isn't selected by the subquery",
		},
		{
			// The projection swaps the names of the sort column and another
			// column, and names the sort column's table: the order_by sorts
			// on payment's payment_id, and the projection shares its SELECT,
			// which would otherwise select every column of the join.
			name:         "unique-join-order-by-swapped-col-names-range",
			in:           `@sakila | .payment | unique | join(.customer, .customer_id) | order_by(.payment.payment_id-) | .payment.payment_id:staff_id, .payment.staff_id:payment_id, .customer.store_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "16049"), assertSinkCellString(0, 1, "2"), assertSinkCellString(0, 2, "2"),
				assertSinkCellString(2, 0, "16047"), assertSinkCellString(2, 1, "2"), assertSinkCellString(2, 2, "2"),
			},
		},
		{
			// As above, where the projection follows the row range.
			name:         "join-order-by-range-swapped-col-names",
			in:           `@sakila | .payment | join(.customer, .customer_id) | order_by(.payment_id-) | .[0:3] | .payment.payment_id:staff_id, .payment.staff_id:payment_id, .customer.store_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "16049"), assertSinkCellString(0, 1, "2"), assertSinkCellString(0, 2, "2"),
				assertSinkCellString(2, 0, "16047"), assertSinkCellString(2, 1, "2"), assertSinkCellString(2, 2, "2"),
			},
		},
		{
			// The order_by names payment_id with its table, and the
			// projection selects it without: the where, which reads the row
			// range's rows as a subquery, keeps their order.
			name:    "join-order-by-qualified-col-range-where",
			in:      `@sakila | .payment | join(.customer, .customer_id) | order_by(.payment.payment_id-) | .payment_id, .first_name | .[0:3] | where(.payment_id > 16047)`,
			wantSQL: `SELECT * FROM (SELECT "payment_id", "first_name" FROM "payment" INNER JOIN "customer" ON "payment"."customer_id" = "customer"."customer_id" ORDER BY "payment"."payment_id" DESC LIMIT 3 OFFSET 0) "payment" WHERE "payment"."payment_id" > 16047 ORDER BY "payment"."payment_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT `payment_id`, `first_name` FROM `payment` INNER JOIN `customer` ON `payment`.`customer_id` = `customer`.`customer_id` ORDER BY `payment`.`payment_id` DESC LIMIT 3 OFFSET 0) `payment` WHERE `payment`.`payment_id` > 16047 ORDER BY `payment`.`payment_id` DESC",
				drivertype.ClickHouse: "SELECT * FROM (SELECT `payment_id`, `first_name` FROM `payment` INNER JOIN `customer` ON `payment`.`customer_id` = `customer`.`customer_id` ORDER BY `payment`.`payment_id` DESC LIMIT 3 OFFSET 0) `payment` WHERE `payment`.`payment_id` > 16047 ORDER BY `payment`.`payment_id` DESC",
				drivertype.MSSQL:      `SELECT * FROM (SELECT "payment_id", "first_name" FROM "payment" INNER JOIN "customer" ON "payment"."customer_id" = "customer"."customer_id" ORDER BY "payment"."payment_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "payment" WHERE "payment"."payment_id" > 16047 ORDER BY "payment"."payment_id" DESC`,
				drivertype.Oracle:     `SELECT * FROM (SELECT "PAYMENT_ID", "FIRST_NAME" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."CUSTOMER_ID" = "CUSTOMER"."CUSTOMER_ID" ORDER BY "PAYMENT"."PAYMENT_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "PAYMENT" WHERE "PAYMENT"."PAYMENT_ID" > 16047 ORDER BY "PAYMENT"."PAYMENT_ID" DESC`,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "16049"), assertSinkCellValue(0, 1, "AUSTIN"),
				assertSinkCellString(1, 0, "16048"), assertSinkCellValue(1, 1, "AUSTIN"),
			},
		},
		{
			// The projection names customer_id with both tables, so the
			// order_by's customer_id isn't known to be either's column: it
			// names the result column, as it always has.
			name:    "join-order-by-col-of-two-tables-range",
			in:      `@sakila | .payment | join(.customer, .customer_id) | order_by(.customer_id-, .payment_id) | .payment.customer_id:a, .customer.customer_id:customer_id, .payment_id | .[0:3]`,
			wantSQL: `SELECT "payment"."customer_id" AS "a", "customer"."customer_id" AS "customer_id", "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."customer_id" = "customer"."customer_id" ORDER BY "customer_id" DESC, "payment_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `payment`.`customer_id` AS `a`, `customer`.`customer_id` AS `customer_id`, `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`customer_id` = `customer`.`customer_id` ORDER BY `customer_id` DESC, `payment_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `payment`.`customer_id` AS `a`, `customer`.`customer_id` AS `customer_id`, `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`customer_id` = `customer`.`customer_id` ORDER BY `customer_id` DESC, `payment_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "payment"."customer_id" AS "a", "customer"."customer_id" AS "customer_id", "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."customer_id" = "customer"."customer_id" ORDER BY "customer_id" DESC, "payment_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "PAYMENT"."CUSTOMER_ID" AS "A", "CUSTOMER"."CUSTOMER_ID" AS "CUSTOMER_ID", "PAYMENT_ID" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."CUSTOMER_ID" = "CUSTOMER"."CUSTOMER_ID" ORDER BY "CUSTOMER_ID" DESC, "PAYMENT_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "599"), assertSinkCellString(0, 2, "16031"),
				assertSinkCellString(2, 0, "599"), assertSinkCellString(2, 1, "599"), assertSinkCellString(2, 2, "16033"),
			},
		},
		{
			name:            "table-after-subquery",
			in:              `.actor | .[0:5] | count | @sakila.film`,
			wantErrContains: ".film} isn't at the start of the query",
		},
		{
			// The row range takes the sorted rows, and the unique after it doesn't
			// select the column that they're sorted on: its rows have no order
			// for rownum() to number them in.
			name:            "range-unique-drops-order-rownum",
			in:              `@sakila | .payment | order_by(.payment_id-) | .[0:6] | .customer_id, .amount | unique | rownum():rn, .customer_id, .amount`,
			wantErrContains: "can't reach {rownum()}",
		},
		{
			// As above, but the unique selects the sort column, so rownum()
			// numbers its rows in their order.
			name:         "range-unique-keeps-order-rownum",
			in:           `@sakila | .payment | order_by(.payment_id-) | .[0:6] | .payment_id, .customer_id, .amount | unique | rownum():rn, .customer_id, .amount`,
			wantRecCount: 6,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "599"), assertSinkCellString(0, 2, "2.99"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "599"), assertSinkCellString(2, 2, "8.99"),
				assertSinkCellString(5, 0, "6"), assertSinkCellString(5, 1, "599"), assertSinkCellString(5, 2, "1.99"),
			},
		},
		{
			// The columns of a unique of a table's rows aren't known, so fw
			// may be one of them: the order_by sorts on it. The later
			// projection reads the order_by's SELECT as a subquery, which
			// doesn't select that column: its rows have no order.
			name:            "bare-unique-alias-order-by-alias-and-later-alias-projection-range",
			in:              `@sakila | .payment | unique | .payment_id, .amount:btw | order_by(.btw, .fw) | .amount:btw, .payment_id:fw | .[0:3]`,
			wantErrContains: "the ordering of {order_by(.btw,.fw)} can't reach the row range {.[0:3]}",
		},
		{
			// In a join after a unique, a column without a table is a column of the
			// subquery, whose columns aren't known here: it selects every column of
			// customer. So the order_by's address_id has to name its table.
			name:            "order-by-join-group-by-other-table-col-range",
			in:              `@sakila | .customer | unique | order_by(.address_id-) | join(.staff, .store_id) | group_by(.address_id) | .staff.address_id, count:n | .[0:1]`,
			wantErrContains: "column {.address_id} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The subquery has a customer_id column, and so does the customer
			// table, which the grouping is on: a having that names the group key
			// without its table could mean either.
			name:            "unique-join-having-group-key-without-table",
			in:              `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | group_by(.customer.customer_id) | having(.customer_id == 2) | .customer.customer_id:k, count:n`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The group_by names the alias of a constant, which doesn't split
			// the rows into groups. An integer in GROUP BY is a column's
			// position, so use HAVING to keep the single nonempty group.
			name:    "unique-group-by-literal-alias",
			in:      `@sakila | .actor | .actor_id | unique | count:n, 1:g | group_by(.g)`,
			wantSQL: `SELECT count(*) AS "n", 1 AS "g" FROM (SELECT DISTINCT "actor_id" FROM "actor") "actor" HAVING max(1) = 1`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `n`, 1 AS `g` FROM (SELECT DISTINCT `actor_id` FROM `actor`) `actor` HAVING max(1) = 1",
				drivertype.ClickHouse: "SELECT count(*) AS `n`, 1 AS `g` FROM (SELECT DISTINCT `actor_id` FROM `actor`) `actor` HAVING max(1) = 1",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "1"),
			},
		},
		{
			// The implicit SQL group is empty even when the user predicate
			// accepts a count of zero.
			name: "unique-group-by-literal-alias-empty-having",
			in:   `@sakila | .actor | where(.actor_id < 0) | .actor_id | unique | count:n, 1:g | group_by(.g) | having(.n == 0 || .n > 100)`,
		},
		{
			// The order_by sorts on a constant first, which the window of
			// rownum() leaves out.
			name:         "unique-rownum-order-by-literal-alias",
			in:           `@sakila | .actor | .actor_id | unique | 1:g, rownum():rn, .actor_id | order_by(.g, .actor_id-) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "1"), assertSinkCellString(0, 2, "200"),
				assertSinkCellString(2, 0, "1"), assertSinkCellString(2, 1, "3"), assertSinkCellString(2, 2, "198"),
			},
		},
		{
			// The subquery's columns are x and y. The order_by names X, which
			// isn't one of them: it's the result column X of the projection after
			// it, which shares its SELECT.
			name:    "unique-order-by-later-alias-other-case",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.X-, .x) | .x:id, .y:X | .[0:3]`,
			wantSQL: `SELECT "x" AS "id", "y" AS "X" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "X" DESC, "actor"."x" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`actor`) */ `x` AS `id`, `y` AS `X` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor` ORDER BY `X` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`x` AS `id`, `y` AS `X` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor` ORDER BY `X` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x" AS "id", "y" AS "X" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "X" DESC, "actor"."x" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X" AS "ID", "Y" AS "X" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y" FROM "ACTOR") "ACTOR" ORDER BY "X" DESC, "ACTOR"."X" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellString(0, 1, "ZERO"),
				assertSinkCellString(1, 0, "28"), assertSinkCellString(1, 1, "WOODY"),
				assertSinkCellString(2, 0, "82"), assertSinkCellString(2, 1, "WOODY"),
			},
		},
		{
			// The having names two group keys. The projection gives the name of
			// one of them, staff_id, to an expression, and payment's columns
			// aren't known: the GROUP BY leaves that name to the database, and so
			// does the HAVING, so that it filters on what the GROUP BY groups by.
			// ClickHouse binds the name to the alias: see #1635.
			name:    "unique-having-group-key-shadowed-by-alias",
			in:      `@sakila | .payment | unique | group_by(.customer_id, .staff_id) | having(.staff_id > 1 && .customer_id < 3) | 1000-.customer_id:staff_id, .customer_id:X, count:n | order_by(.X)`,
			wantSQL: `SELECT 1000-"customer_id" AS "staff_id", "customer_id" AS "X", count(*) AS "n" FROM (SELECT DISTINCT * FROM "payment") "payment" GROUP BY "payment"."customer_id", "staff_id" HAVING "staff_id" > 1 AND "payment"."customer_id" < 3 ORDER BY "X"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`customer_id` AS `staff_id`, `customer_id` AS `X`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id`, `staff_id` HAVING `staff_id` > 1 AND `payment`.`customer_id` < 3 ORDER BY `X`",
				drivertype.ClickHouse: "SELECT 1000-`customer_id` AS `staff_id`, `customer_id` AS `X`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id`, `staff_id` HAVING `staff_id` > 1 AND `payment`.`customer_id` < 3 ORDER BY `X`",
				drivertype.Oracle:     `SELECT 1000-"CUSTOMER_ID" AS "STAFF_ID", "CUSTOMER_ID" AS "X", count(*) AS "N" FROM (SELECT DISTINCT * FROM "PAYMENT") "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID", "STAFF_ID" HAVING "STAFF_ID" > 1 AND "PAYMENT"."CUSTOMER_ID" < 3 ORDER BY "X"`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "999"), assertSinkCellString(0, 1, "1"), assertSinkCellString(0, 2, "15"),
				assertSinkCellString(1, 0, "998"), assertSinkCellString(1, 1, "2"), assertSinkCellString(1, 2, "12"),
			},
		},
		{
			// As above, where the aggregate takes the group key's name. A query
			// can't group by an aggregate, so the key is payment's column: the
			// GROUP BY names it in full, and so does the HAVING.
			name:    "unique-having-group-key-shadowed-by-aggregate",
			in:      `@sakila | .payment | unique | group_by(.customer_id) | having(.customer_id > 590) | count:customer_id`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM (SELECT DISTINCT * FROM "payment") "payment" GROUP BY "payment"."customer_id" HAVING "payment"."customer_id" > 590`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ count(*) AS `customer_id` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id` HAVING `payment`.`customer_id` > 590",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id` HAVING `payment`.`customer_id` > 590",
			},
			wantRecCount: 9,
		},
		{
			// The having names the result column x, the count, which differs from
			// X only in case. The subquery renames x, to keep its column names
			// distinct: the HAVING filters on x's expression.
			name:    "having-case-colliding-alias-range-where",
			in:      `@sakila | .payment | group_by(.staff_id, .customer_id) | having(.x > 16) | .staff_id, max(.payment_id):X, count:x, .customer_id | order_by(.customer_id, .staff_id) | .[0:3] | where(.staff_id > 0)`,
			wantSQL: `SELECT * FROM (SELECT "staff_id", max("payment_id") AS "X", count(*) AS "x_1", "customer_id" FROM "payment" GROUP BY "staff_id", "customer_id" HAVING (count(*)) > 16 ORDER BY "customer_id", "staff_id" LIMIT 3 OFFSET 0) "payment" WHERE "payment"."staff_id" > 0 ORDER BY "payment"."customer_id", "payment"."staff_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT `staff_id`, max(`payment_id`) AS `X`, count(*) AS `x_1`, `customer_id` FROM `payment` GROUP BY `staff_id`, `customer_id` HAVING (count(*)) > 16 ORDER BY `customer_id`, `staff_id` LIMIT 3 OFFSET 0) `payment` WHERE `payment`.`staff_id` > 0 ORDER BY `payment`.`customer_id`, `payment`.`staff_id`",
				drivertype.ClickHouse: "SELECT * FROM (SELECT `staff_id`, max(`payment_id`) AS `X`, count(*) AS `x_1`, `customer_id` FROM `payment` GROUP BY `staff_id`, `customer_id` HAVING (count(*)) > 16 ORDER BY `customer_id`, `staff_id` LIMIT 3 OFFSET 0) `payment` WHERE `payment`.`staff_id` > 0 ORDER BY `payment`.`customer_id`, `payment`.`staff_id`",
				drivertype.MSSQL:      `SELECT * FROM (SELECT "staff_id", max("payment_id") AS "X", count(*) AS "x_1", "customer_id" FROM "payment" GROUP BY "staff_id", "customer_id" HAVING (count(*)) > 16 ORDER BY "customer_id", "staff_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "payment" WHERE "payment"."staff_id" > 0 ORDER BY "payment"."customer_id", "payment"."staff_id"`,
				drivertype.Oracle:     `SELECT * FROM (SELECT "STAFF_ID", max("PAYMENT_ID") AS "X", count(*) AS "X_1", "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "STAFF_ID", "CUSTOMER_ID" HAVING (count(*)) > 16 ORDER BY "CUSTOMER_ID", "STAFF_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "PAYMENT" WHERE "PAYMENT"."STAFF_ID" > 0 ORDER BY "PAYMENT"."CUSTOMER_ID", "PAYMENT"."STAFF_ID"`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "32"), assertSinkCellString(0, 2, "17"), assertSinkCellString(0, 3, "1"),
				assertSinkCellString(2, 0, "2"), assertSinkCellString(2, 1, "145"), assertSinkCellString(2, 2, "21"), assertSinkCellString(2, 3, "5"),
			},
		},
		{
			// The group key is a constant, whose alias X differs from the
			// count's only in case. The where reads the grouped query as a
			// subquery, which renames X to keep its column names distinct. The
			// GROUP BY leaves the constant out.
			name:    "unique-group-by-literal-alias-other-case-where",
			in:      `@sakila | .actor | .actor_id | unique | count:x, 1:X | group_by(.X) | where(.x > 0)`,
			wantSQL: `SELECT * FROM (SELECT count(*) AS "x", 1 AS "X_1" FROM (SELECT DISTINCT "actor_id" FROM "actor") "actor" HAVING max(1) = 1) "actor" WHERE "actor"."x" > 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT count(*) AS `x`, 1 AS `X_1` FROM (SELECT DISTINCT `actor_id` FROM `actor`) `actor` HAVING max(1) = 1) `actor` WHERE `actor`.`x` > 0",
				drivertype.ClickHouse: "SELECT * FROM (SELECT count(*) AS `x`, 1 AS `X_1` FROM (SELECT DISTINCT `actor_id` FROM `actor`) `actor` HAVING max(1) = 1) `actor` WHERE `actor`.`x` > 0",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "1"),
			},
		},
		{
			// The order_by sorts on customer_id, a column of the subquery that
			// the where reads. The projection after it gives that name to the
			// count, so it reads the order_by's SELECT as a subquery, and the
			// unique drops the sort column: the row range can't take the rows
			// in that order. In one SELECT with the order_by, the SELECT
			// DISTINCT would sort on the count.
			name:            "where-order-by-shadowing-alias-unique-range",
			in:              `@sakila | .payment | .customer_id, .amount | unique | .customer_id, count:n | group_by(.customer_id) | where(.n > 10) | order_by(.customer_id) | .n:customer_id | unique | .[0:3]`,
			wantErrContains: "can't reach the row range",
		},
		{
			// The group_by precedes the projection, which gives the name of one
			// of its keys, customer_id, to another column, and a name that
			// differs from it only in case to the count. The key is a column
			// that the projection reads: the GROUP BY leaves its name to the
			// database, which binds it to payment's column first. ClickHouse
			// binds it to the alias: see #1635.
			name:    "group-by-before-projection-shadowing-alias-other-case",
			in:      `@sakila | .payment | group_by(.customer_id, .staff_id) | .staff_id:customer_id, count:CUSTOMER_ID | order_by(.CUSTOMER_ID-) | .[0:3]`,
			wantSQL: `SELECT "staff_id" AS "customer_id", count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "customer_id", "staff_id" ORDER BY (count(*)) DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:  "SELECT `staff_id` AS `customer_id`, count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `customer_id`, `staff_id` ORDER BY (count(*)) DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:  `SELECT "staff_id" AS "customer_id", count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "customer_id", "staff_id" ORDER BY (count(*)) DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle: `SELECT "STAFF_ID" AS "CUSTOMER_ID", count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "CUSTOMER_ID", "STAFF_ID" ORDER BY (count(*)) DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "26"),
			},
		},
		{
			// As above, with a having on the key, which names what the GROUP BY
			// groups by. MariaDB takes the name to be ambiguous in HAVING: it
			// could be either alias.
			name: "group-by-having-before-projection-shadowing-alias-other-case",
			in:   `@sakila | .payment | group_by(.customer_id, .staff_id) | having(.customer_id > 597) | .staff_id:customer_id, count:CUSTOMER_ID | order_by(.CUSTOMER_ID-) | .[0:4]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "12"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "11"),
				assertSinkCellString(2, 0, "1"), assertSinkCellString(2, 1, "10"),
				assertSinkCellString(3, 0, "1"), assertSinkCellString(3, 1, "8"),
			},
		},
		{
			// The group_by follows the projection, and names customer_id, the
			// alias of an aggregate. A query can't group by an aggregate, so
			// the name is payment's column, which the GROUP BY names in full.
			name:    "group-by-aggregate-alias-other-case-range",
			in:      `@sakila | .payment | max(.staff_id):customer_id, count:CUSTOMER_ID | group_by(.customer_id) | order_by(.CUSTOMER_ID-) | .[0:3]`,
			wantSQL: `SELECT max("staff_id") AS "customer_id", count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY (count(*)) DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT max(`staff_id`) AS `customer_id`, count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY (count(*)) DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT max(`staff_id`) AS `customer_id`, count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY (count(*)) DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT max("staff_id") AS "customer_id", count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY (count(*)) DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT max("STAFF_ID") AS "CUSTOMER_ID", count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY (count(*)) DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "46"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "45"),
				assertSinkCellString(2, 0, "2"), assertSinkCellString(2, 1, "42"),
			},
		},
		{
			// As above, where the group_by and a having on the key precede the
			// projection.
			name:         "group-by-having-before-aggregate-alias-other-case",
			in:           `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | group_by(.customer_id) | having(.customer_id > 596) | max(.staff_id):customer_id, count:CUSTOMER_ID | order_by(.CUSTOMER_ID-)`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "25"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "22"),
				assertSinkCellString(2, 0, "2"), assertSinkCellString(2, 1, "19"),
			},
		},
		{
			// After a unique, the group_by names customer_id, the count's
			// alias: it's the subquery's column. The having follows the
			// projection, so it filters on the count.
			name:    "unique-group-by-aggregate-alias-having",
			in:      `@sakila | .payment | unique | count:customer_id | group_by(.customer_id) | having(.customer_id > 40) | order_by(.customer_id-)`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM (SELECT DISTINCT * FROM "payment") "payment" GROUP BY "payment"."customer_id" HAVING (count(*)) > 40 ORDER BY "customer_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ count(*) AS `customer_id` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id` HAVING (count(*)) > 40 ORDER BY `customer_id` DESC",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id` HAVING (count(*)) > 40 ORDER BY `customer_id` DESC",
			},
			wantRecCount: 5,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "46"), assertSinkCellString(1, 0, "45"),
				assertSinkCellString(2, 0, "42"), assertSinkCellString(3, 0, "42"),
			},
		},
		{
			// The having names k, the alias of an expression that the query
			// groups by. The HAVING holds the expression, which reads the
			// subquery's column. MySQL, MariaDB and BigQuery don't let a HAVING
			// read a column that isn't a GROUP BY column, so there it names the
			// alias.
			name:    "unique-group-by-expr-alias-having",
			in:      `@sakila | .payment | .payment_id, .staff_id | unique | .staff_id+10:k, count:n | group_by(.k) | having(.k*2 > 22) | order_by(.k)`,
			wantSQL: `SELECT "staff_id"+10 AS "k", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "staff_id" FROM "payment") "payment" GROUP BY ("payment"."staff_id"+10) HAVING ("payment"."staff_id"+10)*2 > 22 ORDER BY "k"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `staff_id`+10 AS `k`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` GROUP BY (`payment`.`staff_id`+10) HAVING `k`*2 > 22 ORDER BY `k`",
				drivertype.ClickHouse: "SELECT `staff_id`+10 AS `k`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` GROUP BY (`payment`.`staff_id`+10) HAVING (`payment`.`staff_id`+10)*2 > 22 ORDER BY `k`",
				drivertype.BigQuery:   "SELECT `staff_id`+10 AS `k`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY (`sq_tbl_payment`.`staff_id`+10) HAVING `k`*2 > 22 ORDER BY `k`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "12"), assertSinkCellString(0, 1, "7992"),
			},
		},
		{
			// As above, where the alias is also the name of the subquery's
			// column that the expression reads. The group_by and the having
			// follow the projection, so they name the expression.
			name:    "unique-group-by-expr-alias-shadowing-column-having",
			in:      `@sakila | .payment | .payment_id, .customer_id | unique | 1000-.customer_id:customer_id, count:n | group_by(.customer_id) | having(.customer_id > 700) | order_by(.customer_id-) | .[0:4]`,
			wantSQL: `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "customer_id" FROM "payment") "payment" GROUP BY (1000-"payment"."customer_id") HAVING (1000-"payment"."customer_id") > 700 ORDER BY "customer_id" DESC LIMIT 4 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ 1000-`customer_id` AS `customer_id`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `customer_id` FROM `payment`) `payment` GROUP BY (1000-`payment`.`customer_id`) HAVING `customer_id` > 700 ORDER BY `customer_id` DESC LIMIT 4 OFFSET 0",
				drivertype.ClickHouse: "SELECT 1000-`payment`.`customer_id` AS `customer_id`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `customer_id` FROM `payment`) `payment` GROUP BY (1000-`payment`.`customer_id`) HAVING (1000-`payment`.`customer_id`) > 700 ORDER BY `customer_id` DESC LIMIT 4 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "customer_id" FROM "payment") "payment" GROUP BY (1000-"payment"."customer_id") HAVING (1000-"payment"."customer_id") > 700 ORDER BY "customer_id" DESC OFFSET 0 ROWS FETCH NEXT 4 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"CUSTOMER_ID" AS "CUSTOMER_ID", count(*) AS "N" FROM (SELECT DISTINCT "PAYMENT_ID", "CUSTOMER_ID" FROM "PAYMENT") "PAYMENT" GROUP BY (1000-"PAYMENT"."CUSTOMER_ID") HAVING (1000-"PAYMENT"."CUSTOMER_ID") > 700 ORDER BY "CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 4 ROWS ONLY`,
				drivertype.BigQuery:   "SELECT 1000-`customer_id` AS `customer_id`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `customer_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY (1000-`sq_tbl_payment`.`customer_id`) HAVING `customer_id` > 700 ORDER BY `customer_id` DESC LIMIT 4 OFFSET 0",
			},
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "999"), assertSinkCellString(0, 1, "32"),
				assertSinkCellString(1, 0, "998"), assertSinkCellString(1, 1, "27"),
				assertSinkCellString(2, 0, "997"), assertSinkCellString(2, 1, "26"),
				assertSinkCellString(3, 0, "996"), assertSinkCellString(3, 1, "22"),
			},
		},
		{
			// The having names the expression's alias, and the group_by names
			// the column that it reads. The HAVING holds the expression on
			// every database: MySQL binds a name in a HAVING to a GROUP BY
			// column of that name before an alias.
			name:         "unique-group-by-column-having-expr-alias-of-its-name",
			in:           `@sakila | .payment | .payment_id, .staff_id | unique | .staff_id+10:STAFF_ID, count:n | group_by(.staff_id) | having(.STAFF_ID > 11) | order_by(.STAFF_ID)`,
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "12"), assertSinkCellString(0, 1, "7992"),
			},
		},
		{
			// As above, where the group_by names the column by its alias, k:
			// the GROUP BY names the column staff_id all the same.
			name:         "unique-group-by-renamed-column-having-expr-alias-of-its-name",
			in:           `@sakila | .payment | .payment_id, .staff_id | unique | .staff_id:k, .staff_id+10:STAFF_ID, count:n | group_by(.k) | having(.STAFF_ID > 11) | order_by(.k)`,
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "12"), assertSinkCellString(0, 2, "7992"),
			},
		},
		{
			// Another result column, k, has the name of the alias K in another
			// case, and MySQL matches an alias in any case. The HAVING holds
			// the expression on every database.
			name:         "unique-group-by-having-expr-alias-of-another-case",
			in:           `@sakila | .payment | .payment_id, .staff_id | unique | .staff_id, .staff_id+10:k, .staff_id+20:K, count:n | group_by(.staff_id, .k, .K) | having(.K > 21)`,
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "12"),
				assertSinkCellString(0, 2, "22"), assertSinkCellString(0, 3, "7992"),
			},
		},
		{
			// The group_by names the column customer_id by its alias, c, and
			// the expression by its alias, customer_id, which the having
			// names too. The HAVING holds the expression. MySQL and MariaDB
			// can't hold it there, nor name the alias: see the next case.
			// ClickHouse binds c's customer_id to the expression's alias.
			name: "unique-group-by-renamed-column-and-expr-alias-of-its-name-having",
			in:   `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | .customer_id:c, .staff_id+10:customer_id, count:n | group_by(.c, .customer_id) | having(.customer_id > 11) | order_by(.c) | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "12"), assertSinkCellString(0, 2, "15"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "12"), assertSinkCellString(1, 2, "12"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "12"), assertSinkCellString(2, 2, "12"),
			},
		},
		{
			// As above, on MySQL and MariaDB, whose HAVING would bind the
			// alias to the GROUP BY column customer_id, and filter on that.
			// The HAVING holds the expression, which the database rejects
			// (error 1054): the query isn't executed.
			name:     "unique-group-by-renamed-column-and-expr-alias-of-its-name-having-mysql",
			in:       `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | .customer_id:c, .staff_id+10:customer_id, count:n | group_by(.c, .customer_id) | having(.customer_id > 11) | order_by(.c) | .[0:3]`,
			onlyFor:  []drivertype.Type{drivertype.MySQL},
			wantSQL:  "SELECT /*+ NO_MERGE(`payment`) */ `customer_id` AS `c`, `staff_id`+10 AS `customer_id`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `customer_id`, `staff_id` FROM `payment`) `payment` GROUP BY `payment`.`customer_id`, (`payment`.`staff_id`+10) HAVING (`payment`.`staff_id`+10) > 11 ORDER BY `c` LIMIT 3 OFFSET 0",
			skipExec: true,
		},
		{
			// The constant's alias, staff_id, is also a column of the subquery,
			// which a GROUP BY would bind the name to first. The group_by
			// follows the projection, so it names the constant, and the GROUP
			// BY leaves it out: there's one group.
			name:    "unique-group-by-literal-alias-shadowing-column",
			in:      `@sakila | .payment | .payment_id, .staff_id | unique | count:n, 1:staff_id | group_by(.staff_id)`,
			wantSQL: `SELECT count(*) AS "n", 1 AS "staff_id" FROM (SELECT DISTINCT "payment_id", "staff_id" FROM "payment") "payment" HAVING max(1) = 1`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `n`, 1 AS `staff_id` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` HAVING max(1) = 1",
				drivertype.ClickHouse: "SELECT count(*) AS `n`, 1 AS `staff_id` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` HAVING max(1) = 1",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "16049"), assertSinkCellString(0, 1, "1"),
			},
		},
		{
			// As above, with a having, which a query can have without a GROUP
			// BY.
			name:         "unique-group-by-literal-alias-shadowing-column-having",
			in:           `@sakila | .payment | .payment_id, .staff_id | unique | count:n, 1:staff_id | group_by(.staff_id) | having(.n > 10000)`,
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "16049"), assertSinkCellString(0, 1, "1"),
			},
		},
		{
			// The GROUP BY leaves the constant out, and keeps the other key.
			name:    "unique-group-by-literal-alias-and-column",
			in:      `@sakila | .payment | .payment_id, .staff_id | unique | count:n, 1:g, .staff_id | group_by(.g, .staff_id) | order_by(.staff_id)`,
			wantSQL: `SELECT count(*) AS "n", 1 AS "g", "staff_id" FROM (SELECT DISTINCT "payment_id", "staff_id" FROM "payment") "payment" GROUP BY "payment"."staff_id" ORDER BY "staff_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `n`, 1 AS `g`, `staff_id` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` GROUP BY `payment`.`staff_id` ORDER BY `staff_id`",
				drivertype.ClickHouse: "SELECT count(*) AS `n`, 1 AS `g`, `staff_id` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` GROUP BY `payment`.`staff_id` ORDER BY `staff_id`",
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "8057"), assertSinkCellString(0, 1, "1"), assertSinkCellString(0, 2, "1"),
				assertSinkCellString(1, 0, "7992"), assertSinkCellString(1, 1, "1"), assertSinkCellString(1, 2, "2"),
			},
		},
		{
			// The projection doesn't aggregate: only the GROUP BY groups the
			// rows, so it keeps the constant, by its alias, as it always has.
			// SQL Server can't group by an alias.
			name:                   "unique-group-by-literal-alias-no-aggregate",
			in:                     `@sakila | .payment | .payment_id, .staff_id | unique | 1:g, .staff_id | group_by(.g, .staff_id) | order_by(.staff_id)`,
			minDBVersion:           groupAliasMinVersion,
			wantErrBelowMinVersion: aliasError("GROUP BY", "G"),
			wantSQL:                `SELECT 1 AS "g", "staff_id" FROM (SELECT DISTINCT "payment_id", "staff_id" FROM "payment") "payment" GROUP BY "g", "payment"."staff_id" ORDER BY "staff_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1 AS `g`, `staff_id` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` GROUP BY `g`, `payment`.`staff_id` ORDER BY `staff_id`",
				drivertype.ClickHouse: "SELECT 1 AS `g`, `staff_id` FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` GROUP BY `g`, `payment`.`staff_id` ORDER BY `staff_id`",
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "2"),
			},
		},
		{
			// Grouping empty input by a constant returns zero groups.
			name: "unique-group-by-literal-alias-no-rows",
			in:   `@sakila | .actor | where(.actor_id < 0) | .actor_id | unique | count:n, 1:g | group_by(.g)`,
		},
		{
			// The having names the group key customer_id without its table. The
			// subquery holds customer's customer_id as customer_id_1, and
			// payment's under that name: the HAVING filters on the key.
			name:    "join-unique-having-group-key-without-table",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | unique | group_by(.customer.customer_id) | having(.customer_id == 2) | .customer.customer_id:k, count:n | order_by(.k)`,
			wantSQL: `SELECT "payment"."customer_id_1" AS "k", count(*) AS "n" FROM (SELECT DISTINCT "payment"."customer_id" AS "customer_id", "customer"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id") "payment" GROUP BY "payment"."customer_id_1" HAVING "payment"."customer_id_1" = 2 ORDER BY "k"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `payment`.`customer_id_1` AS `k`, count(*) AS `n` FROM (SELECT DISTINCT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id`) `payment` GROUP BY `payment`.`customer_id_1` HAVING `payment`.`customer_id_1` = 2 ORDER BY `k`",
				drivertype.ClickHouse: "SELECT `payment`.`customer_id_1` AS `k`, count(*) AS `n` FROM (SELECT DISTINCT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id`) `payment` GROUP BY `payment`.`customer_id_1` HAVING `payment`.`customer_id_1` = 2 ORDER BY `k`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
			},
		},
		{
			// The order_by, between the group_by and its projection, sorts on
			// the group key, which it names without its table. The subquery
			// holds the key as k, and another column as customer_id.
			name:    "unique-group-by-renamed-key-order-by-without-table",
			in:      `@sakila | .payment | .payment_id, .payment.customer_id:k, .payment.staff_id:customer_id | unique | group_by(.payment.customer_id) | order_by(.customer_id-) | .payment.customer_id:orig, count:n | .[0:3]`,
			wantSQL: `SELECT "payment"."k" AS "orig", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "payment"."customer_id" AS "k", "payment"."staff_id" AS "customer_id" FROM "payment") "payment" GROUP BY "payment"."k" ORDER BY "payment"."k" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `payment`.`k` AS `orig`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `payment`.`customer_id` AS `k`, `payment`.`staff_id` AS `customer_id` FROM `payment`) `payment` GROUP BY `payment`.`k` ORDER BY `payment`.`k` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `payment`.`k` AS `orig`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `payment`.`customer_id` AS `k`, `payment`.`staff_id` AS `customer_id` FROM `payment`) `payment` GROUP BY `payment`.`k` ORDER BY `payment`.`k` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "payment"."k" AS "orig", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "payment"."customer_id" AS "k", "payment"."staff_id" AS "customer_id" FROM "payment") "payment" GROUP BY "payment"."k" ORDER BY "payment"."k" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "PAYMENT"."K" AS "ORIG", count(*) AS "N" FROM (SELECT DISTINCT "PAYMENT_ID", "PAYMENT"."CUSTOMER_ID" AS "K", "PAYMENT"."STAFF_ID" AS "CUSTOMER_ID" FROM "PAYMENT") "PAYMENT" GROUP BY "PAYMENT"."K" ORDER BY "PAYMENT"."K" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "19"),
				assertSinkCellString(1, 0, "598"), assertSinkCellString(1, 1, "22"),
				assertSinkCellString(2, 0, "597"), assertSinkCellString(2, 1, "25"),
			},
		},
		{
			// As above, for the key of a join, which the subquery renames.
			name:         "join-unique-group-by-order-by-key-without-table",
			in:           `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | unique | group_by(.customer.customer_id) | order_by(.customer_id-) | .customer.customer_id:k, count:n | .[0:3]`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			// The order_by sorts on customer_id, the first result column of the
			// projection before it, which is customer's. The projection after
			// the row range names payment's customer_id: in the order_by's
			// SELECT, the ORDER BY would name that column. So it reads the row
			// range's SELECT as a subquery.
			name:    "join-order-by-range-projection-other-table",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .payment.customer_id, .payment.payment_id`,
			wantSQL: `SELECT "payment"."customer_id_1" AS "customer_id", "payment"."payment_id" FROM (SELECT "customer"."customer_id" AS "customer_id", "payment"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "customer_id" DESC, "payment_id" LIMIT 2 OFFSET 0) "payment" ORDER BY "payment"."customer_id" DESC, "payment"."payment_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ `payment`.`customer_id_1` AS `customer_id`, `payment`.`payment_id` FROM (SELECT `customer`.`customer_id` AS `customer_id`, `payment`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `customer_id` DESC, `payment_id` LIMIT 2 OFFSET 0) `payment` ORDER BY `payment`.`customer_id` DESC, `payment`.`payment_id`",
				drivertype.ClickHouse: "SELECT `payment`.`customer_id_1` AS `customer_id`, `payment`.`payment_id` FROM (SELECT `customer`.`customer_id` AS `customer_id`, `payment`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `customer_id` DESC, `payment_id` LIMIT 2 OFFSET 0) `payment` ORDER BY `payment`.`customer_id` DESC, `payment`.`payment_id`",
				drivertype.MSSQL:      `SELECT "payment"."customer_id_1" AS "customer_id", "payment"."payment_id" FROM (SELECT "customer"."customer_id" AS "customer_id", "payment"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "customer_id" DESC, "payment_id" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "payment" ORDER BY "payment"."customer_id" DESC, "payment"."payment_id"`,
				drivertype.Oracle:     `SELECT "PAYMENT"."CUSTOMER_ID_1" AS "CUSTOMER_ID", "PAYMENT"."PAYMENT_ID" FROM (SELECT "CUSTOMER"."CUSTOMER_ID" AS "CUSTOMER_ID", "PAYMENT"."CUSTOMER_ID" AS "CUSTOMER_ID_1", "PAYMENT"."PAYMENT_ID" AS "PAYMENT_ID" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID" ORDER BY "CUSTOMER_ID" DESC, "PAYMENT_ID" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "PAYMENT" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC, "PAYMENT"."PAYMENT_ID"`,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "4"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "5"),
			},
		},
		{
			// As above, for rownum(), which numbers the rows in the order_by's
			// order.
			name:         "join-order-by-range-rownum-other-table",
			in:           `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:3] | rownum():rn, .payment.customer_id, .payment.payment_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "1"), assertSinkCellString(0, 2, "4"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "1"), assertSinkCellString(2, 2, "8"),
			},
		},
		{
			// The projection after the row range names the table that the
			// order_by sorts on: it shares the order_by's SELECT.
			name:    "join-order-by-range-projection-same-table",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .customer.customer_id, .payment.payment_id`,
			wantSQL: `SELECT "customer"."customer_id", "payment"."payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "customer"."customer_id" DESC, "payment"."payment_id" LIMIT 2 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer`.`customer_id`, `payment`.`payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `customer`.`customer_id` DESC, `payment`.`payment_id` LIMIT 2 OFFSET 0",
				drivertype.ClickHouse: "SELECT `customer`.`customer_id`, `payment`.`payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `customer`.`customer_id` DESC, `payment`.`payment_id` LIMIT 2 OFFSET 0",
				drivertype.MSSQL:      `SELECT "customer"."customer_id", "payment"."payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "customer"."customer_id" DESC, "payment"."payment_id" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "CUSTOMER"."CUSTOMER_ID", "PAYMENT"."PAYMENT_ID" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID" ORDER BY "CUSTOMER"."CUSTOMER_ID" DESC, "PAYMENT"."PAYMENT_ID" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY`,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "4"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "5"),
			},
		},
		{
			// The order_by precedes a projection that names customer's
			// customer_id, so it sorts on that. The projection after the row
			// range reads the range's SELECT as a subquery, which doesn't
			// select payment's customer_id.
			name:            "join-order-by-projection-range-projection-other-table",
			in:              `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | order_by(.customer_id-, .payment_id) | .customer.customer_id, .payment.payment_id | .[0:2] | .payment.customer_id, .payment.payment_id`,
			wantErrContains: "isn't selected by the subquery",
		},
		{
			// The order_by sorts on x, a column of the subquery, and on z, an
			// alias that only the projection after it defines. The projection
			// also gives the name x to a result column. The order_by can't do
			// without the projection, so the two share a SELECT, whose ORDER BY
			// names the subquery's column x in full.
			name:    "unique-order-by-column-and-later-alias",
			in:      `@sakila | .actor | .first_name:x, .actor_id:y | unique | .x, .y | order_by(.x, .z-) | .x:x, .y:z | .[0:3]`,
			wantSQL: `SELECT "x" AS "x", "y" AS "z" FROM (SELECT DISTINCT "first_name" AS "x", "actor_id" AS "y" FROM "actor") "actor" ORDER BY "actor"."x", "z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `x` AS `x`, `y` AS `z` FROM (SELECT DISTINCT `first_name` AS `x`, `actor_id` AS `y` FROM `actor`) `actor` ORDER BY `actor`.`x`, `z` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`x` AS `x`, `y` AS `z` FROM (SELECT DISTINCT `first_name` AS `x`, `actor_id` AS `y` FROM `actor`) `actor` ORDER BY `actor`.`x`, `z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x" AS "x", "y" AS "z" FROM (SELECT DISTINCT "first_name" AS "x", "actor_id" AS "y" FROM "actor") "actor" ORDER BY "actor"."x", "z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X" AS "X", "Y" AS "Z" FROM (SELECT DISTINCT "FIRST_NAME" AS "X", "ACTOR_ID" AS "Y" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."X", "Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "ADAM"), assertSinkCellString(0, 1, "132"),
				assertSinkCellString(1, 0, "ADAM"), assertSinkCellString(1, 1, "71"),
				assertSinkCellString(2, 0, "AL"), assertSinkCellString(2, 1, "165"),
			},
		},
		{
			// As above, where the projection gives the name x to an expression:
			// the order_by sorts on the subquery's column x.
			name:    "unique-order-by-later-alias-and-shadowed-column",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.z-, .x) | 1000-.x:x, .y:z | .[0:3]`,
			wantSQL: `SELECT 1000-"x" AS "x", "y" AS "z" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "z" DESC, "actor"."x" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`actor`) */ 1000-`x` AS `x`, `y` AS `z` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor` ORDER BY `z` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT 1000-`actor`.`x` AS `x`, `y` AS `z` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor` ORDER BY `z` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1000-"x" AS "x", "y" AS "z" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "z" DESC, "actor"."x" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"X" AS "X", "Y" AS "Z" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y" FROM "ACTOR") "ACTOR" ORDER BY "Z" DESC, "ACTOR"."X" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "989"), assertSinkCellString(0, 1, "ZERO"),
				assertSinkCellString(1, 0, "972"), assertSinkCellString(1, 1, "WOODY"),
				assertSinkCellString(2, 0, "918"), assertSinkCellString(2, 1, "WOODY"),
			},
		},
		{
			// As above, where the order_by follows the unique directly.
			name:         "unique-order-by-later-alias-and-shadowed-column-direct",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | order_by(.z-, .actor_id) | 1000-.actor_id:actor_id, .first_name:z | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "989"), assertSinkCellString(0, 1, "ZERO"),
				assertSinkCellString(1, 0, "972"), assertSinkCellString(1, 1, "WOODY"),
				assertSinkCellString(2, 0, "918"), assertSinkCellString(2, 1, "WOODY"),
			},
		},
		{
			// As above, without a row range: the rows are still sorted.
			name:         "unique-order-by-column-and-later-alias-no-range",
			in:           `@sakila | .actor | .first_name:x, .actor_id:y | unique | .x, .y | order_by(.x, .z-) | .x:x, .y:z`,
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "ADAM"), assertSinkCellString(0, 1, "132"),
				assertSinkCellString(1, 0, "ADAM"), assertSinkCellString(1, 1, "71"),
				assertSinkCellString(2, 0, "AL"), assertSinkCellString(2, 1, "165"),
			},
		},
		{
			// The order_by sorts on actor_id, a column of the subquery, whose
			// name the projection gives to another column: the ORDER BY names
			// the subquery's column in full. MySQL would bind that name to the
			// result column, once it has merged the subquery, so it's told not
			// to merge it. The row range takes every row that the where keeps.
			name:    "range-order-by-shadowed-column",
			in:      `@sakila | .actor | where(.actor_id <= 10) | .[0:20] | order_by(.actor_id-) | .first_name:actor_id`,
			wantSQL: `SELECT "first_name" AS "actor_id" FROM (SELECT * FROM (SELECT * FROM "actor" WHERE "actor_id" <= 10 LIMIT 20 OFFSET 0) "actor") "actor" ORDER BY "actor"."actor_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`actor`) */ `first_name` AS `actor_id` FROM (SELECT * FROM (SELECT * FROM `actor` WHERE `actor_id` <= 10 LIMIT 20 OFFSET 0) `actor`) `actor` ORDER BY `actor`.`actor_id` DESC",
				drivertype.ClickHouse: "SELECT `first_name` AS `actor_id` FROM (SELECT * FROM (SELECT * FROM `actor` WHERE `actor_id` <= 10 LIMIT 20 OFFSET 0) `actor`) `actor` ORDER BY `actor`.`actor_id` DESC",
				drivertype.MSSQL:      `SELECT "first_name" AS "actor_id" FROM (SELECT * FROM (SELECT * FROM "actor" WHERE "actor_id" <= 10 ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 20 ROWS ONLY) "actor") "actor" ORDER BY "actor"."actor_id" DESC`,
				drivertype.Oracle:     `SELECT "FIRST_NAME" AS "ACTOR_ID" FROM (SELECT * FROM (SELECT * FROM "ACTOR" WHERE "ACTOR_ID" <= 10 ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 20 ROWS ONLY) "ACTOR") "ACTOR" ORDER BY "ACTOR"."ACTOR_ID" DESC`,
			},
			wantRecCount: 10,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "CHRISTIAN"), assertSinkCellString(1, 0, "JOE"),
				assertSinkCellString(2, 0, "MATTHEW"), assertSinkCellString(9, 0, "PENELOPE"),
			},
		},
		{
			// As above, for a GROUP BY: the group_by names d, a column of the
			// subquery, whose name the projection gives to another column.
			name:    "range-group-by-shadowed-column",
			in:      `@sakila | .payment | order_by(.payment_id) | .[0:100] | .customer_id:c, .staff_id | where(.c > 2) | .c:d, .staff_id | where(.d > 2) | group_by(.d, .staff_id) | .staff_id:d, count:n`,
			wantSQL: `SELECT "staff_id" AS "d", count(*) AS "n" FROM (SELECT "c" AS "d", "staff_id" FROM (SELECT "customer_id" AS "c", "staff_id" FROM "payment" ORDER BY "payment_id" LIMIT 100 OFFSET 0) "payment" WHERE "payment"."c" > 2) "payment" WHERE "payment"."d" > 2 GROUP BY "payment"."d", "payment"."staff_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ `staff_id` AS `d`, count(*) AS `n` FROM (SELECT `c` AS `d`, `staff_id` FROM (SELECT `customer_id` AS `c`, `staff_id` FROM `payment` ORDER BY `payment_id` LIMIT 100 OFFSET 0) `payment` WHERE `payment`.`c` > 2) `payment` WHERE `payment`.`d` > 2 GROUP BY `payment`.`d`, `payment`.`staff_id`",
				drivertype.ClickHouse: "SELECT `staff_id` AS `d`, count(*) AS `n` FROM (SELECT `c` AS `d`, `staff_id` FROM (SELECT `customer_id` AS `c`, `staff_id` FROM `payment` ORDER BY `payment_id` LIMIT 100 OFFSET 0) `payment` WHERE `payment`.`c` > 2) `payment` WHERE `payment`.`d` > 2 GROUP BY `payment`.`d`, `payment`.`staff_id`",
				drivertype.MSSQL:      `SELECT "staff_id" AS "d", count(*) AS "n" FROM (SELECT "c" AS "d", "staff_id" FROM (SELECT "customer_id" AS "c", "staff_id" FROM "payment" ORDER BY "payment_id" OFFSET 0 ROWS FETCH NEXT 100 ROWS ONLY) "payment" WHERE "payment"."c" > 2) "payment" WHERE "payment"."d" > 2 GROUP BY "payment"."d", "payment"."staff_id"`,
				drivertype.Oracle:     `SELECT "STAFF_ID" AS "D", count(*) AS "N" FROM (SELECT "C" AS "D", "STAFF_ID" FROM (SELECT "CUSTOMER_ID" AS "C", "STAFF_ID" FROM "PAYMENT" ORDER BY "PAYMENT_ID" OFFSET 0 ROWS FETCH NEXT 100 ROWS ONLY) "PAYMENT" WHERE "PAYMENT"."C" > 2) "PAYMENT" WHERE "PAYMENT"."D" > 2 GROUP BY "PAYMENT"."D", "PAYMENT"."STAFF_ID"`,
			},
			wantRecCount: 4,
		},
		{
			// As above, with a HAVING that names the column.
			name:         "range-group-by-having-shadowed-column",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:100] | .customer_id:c, .staff_id | where(.c > 2) | .c:d, .staff_id | where(.d > 2) | group_by(.d, .staff_id) | having(.d > 3) | .staff_id:d, count:n`,
			wantRecCount: 2,
		},
		{
			// As above, where only the HAVING names the column in full: d is
			// inside an aggregate's arguments, so it's the subquery's column,
			// not the count that takes its name. MySQL gets its hint.
			name:    "range-having-aggregate-of-shadowed-column",
			in:      `@sakila | .payment | order_by(.payment_id) | .[0:100] | .customer_id:c, .staff_id | where(.c > 2) | .c:d, .staff_id | where(.d > 2) | group_by(.staff_id) | having(max(.d) > 3) | .staff_id, count:d`,
			wantSQL: `SELECT "staff_id", count(*) AS "d" FROM (SELECT "c" AS "d", "staff_id" FROM (SELECT "customer_id" AS "c", "staff_id" FROM "payment" ORDER BY "payment_id" LIMIT 100 OFFSET 0) "payment" WHERE "payment"."c" > 2) "payment" WHERE "payment"."d" > 2 GROUP BY "payment"."staff_id" HAVING max("payment"."d") > 3`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ `staff_id`, count(*) AS `d` FROM (SELECT `c` AS `d`, `staff_id` FROM (SELECT `customer_id` AS `c`, `staff_id` FROM `payment` ORDER BY `payment_id` LIMIT 100 OFFSET 0) `payment` WHERE `payment`.`c` > 2) `payment` WHERE `payment`.`d` > 2 GROUP BY `payment`.`staff_id` HAVING max(`payment`.`d`) > 3",
				drivertype.ClickHouse: "SELECT `staff_id`, count(*) AS `d` FROM (SELECT `c` AS `d`, `staff_id` FROM (SELECT `customer_id` AS `c`, `staff_id` FROM `payment` ORDER BY `payment_id` LIMIT 100 OFFSET 0) `payment` WHERE `payment`.`c` > 2) `payment` WHERE `payment`.`d` > 2 GROUP BY `payment`.`staff_id` HAVING max(`payment`.`d`) > 3",
				drivertype.MSSQL:      `SELECT "staff_id", count(*) AS "d" FROM (SELECT "c" AS "d", "staff_id" FROM (SELECT "customer_id" AS "c", "staff_id" FROM "payment" ORDER BY "payment_id" OFFSET 0 ROWS FETCH NEXT 100 ROWS ONLY) "payment" WHERE "payment"."c" > 2) "payment" WHERE "payment"."d" > 2 GROUP BY "payment"."staff_id" HAVING max("payment"."d") > 3`,
				drivertype.Oracle:     `SELECT "STAFF_ID", count(*) AS "D" FROM (SELECT "C" AS "D", "STAFF_ID" FROM (SELECT "CUSTOMER_ID" AS "C", "STAFF_ID" FROM "PAYMENT" ORDER BY "PAYMENT_ID" OFFSET 0 ROWS FETCH NEXT 100 ROWS ONLY) "PAYMENT" WHERE "PAYMENT"."C" > 2) "PAYMENT" WHERE "PAYMENT"."D" > 2 GROUP BY "PAYMENT"."STAFF_ID" HAVING max("PAYMENT"."D") > 3`,
			},
			wantRecCount: 2,
		},
		{
			// MySQL matches the names of columns case-insensitively, so the
			// result column actor_id shadows the ACTOR_ID that the ORDER BY
			// names in full there too. Postgres and ClickHouse have no column
			// ACTOR_ID.
			name:    "range-order-by-shadowed-column-other-case",
			in:      `@sakila | .actor | where(.actor_id <= 10) | .[0:20] | order_by(.ACTOR_ID-) | .first_name:actor_id`,
			wantSQL: `SELECT "first_name" AS "actor_id" FROM (SELECT * FROM (SELECT * FROM "actor" WHERE "actor_id" <= 10 LIMIT 20 OFFSET 0) "actor") "actor" ORDER BY "actor"."ACTOR_ID" DESC`,
			override: driverMap{
				drivertype.MySQL:  "SELECT /*+ NO_MERGE(`actor`) */ `first_name` AS `actor_id` FROM (SELECT * FROM (SELECT * FROM `actor` WHERE `actor_id` <= 10 LIMIT 20 OFFSET 0) `actor`) `actor` ORDER BY `actor`.`ACTOR_ID` DESC",
				drivertype.MSSQL:  `SELECT "first_name" AS "actor_id" FROM (SELECT * FROM (SELECT * FROM "actor" WHERE "actor_id" <= 10 ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 20 ROWS ONLY) "actor") "actor" ORDER BY "actor"."ACTOR_ID" DESC`,
				drivertype.Oracle: `SELECT "FIRST_NAME" AS "ACTOR_ID" FROM (SELECT * FROM (SELECT * FROM "ACTOR" WHERE "ACTOR_ID" <= 10 ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 20 ROWS ONLY) "ACTOR") "ACTOR" ORDER BY "ACTOR"."ACTOR_ID" DESC`,
			},
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle, drivertype.DuckDB},
			wantRecCount: 10,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "CHRISTIAN"), assertSinkCellString(1, 0, "JOE"),
				assertSinkCellString(2, 0, "MATTHEW"), assertSinkCellString(9, 0, "PENELOPE"),
			},
		},
		{
			// The first projection selects both tables' customer_id, and the
			// order_by after it names neither table.
			name:            "unique-join-order-by-projection-other-table",
			in:              `@sakila | .payment | where(.payment_id <= 20) | .payment_id, .customer_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .payment.customer_id, .payment.payment_id`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection after the order_by has two columns named
			// customer_id, and the min reads its SELECT as a subquery, which
			// holds the second of them as customer_id_1. That's the name of
			// the column that the order_by sorts on, customer's customer_id.
			// So MySQL gets its hint here too: the three payments are 20, 19
			// and 17, not 20, 19 and 18.
			name:    "unique-join-order-by-projection-renamed-column",
			in:      `@sakila | .payment | where(.payment_id <= 20) | .payment_id, .customer_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id:pid | where(.pid > 0) | order_by(.customer_id_1-, .pid-) | .pid:customer_id, .customer_id | .[0:3] | min(.customer_id)`,
			wantSQL: `SELECT min("customer_id") AS "min(.customer_id)" FROM (SELECT "pid" AS "customer_id", "customer_id" AS "customer_id_1" FROM (SELECT "payment"."customer_id" AS "customer_id", "customer"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "pid" FROM (SELECT DISTINCT "payment_id", "customer_id", "staff_id" FROM "payment" WHERE "payment_id" <= 20) "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id") "payment" WHERE "payment"."pid" > 0 ORDER BY "payment"."customer_id_1" DESC, "payment"."pid" DESC LIMIT 3 OFFSET 0) "payment"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT min(`customer_id`) AS `min(.customer_id)` FROM (SELECT /*+ NO_MERGE(`payment`) */ `pid` AS `customer_id`, `customer_id` AS `customer_id_1` FROM (SELECT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `pid` FROM (SELECT DISTINCT `payment_id`, `customer_id`, `staff_id` FROM `payment` WHERE `payment_id` <= 20) `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id`) `payment` WHERE `payment`.`pid` > 0 ORDER BY `payment`.`customer_id_1` DESC, `payment`.`pid` DESC LIMIT 3 OFFSET 0) `payment`",
				drivertype.ClickHouse: "SELECT min(`customer_id`) AS `min(.customer_id)` FROM (SELECT `pid` AS `customer_id`, `payment`.`customer_id` AS `customer_id_1` FROM (SELECT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `pid` FROM (SELECT DISTINCT `payment_id`, `customer_id`, `staff_id` FROM `payment` WHERE `payment_id` <= 20) `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id`) `payment` WHERE `payment`.`pid` > 0 ORDER BY `payment`.`customer_id_1` DESC, `payment`.`pid` DESC LIMIT 3 OFFSET 0) `payment`",
				drivertype.MSSQL:      `SELECT min("customer_id") AS "min(.customer_id)" FROM (SELECT "pid" AS "customer_id", "customer_id" AS "customer_id_1" FROM (SELECT "payment"."customer_id" AS "customer_id", "customer"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "pid" FROM (SELECT DISTINCT "payment_id", "customer_id", "staff_id" FROM "payment" WHERE "payment_id" <= 20) "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id") "payment" WHERE "payment"."pid" > 0 ORDER BY "payment"."customer_id_1" DESC, "payment"."pid" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "payment"`,
				drivertype.Oracle:     `SELECT min("CUSTOMER_ID") AS "MIN(.CUSTOMER_ID)" FROM (SELECT "PID" AS "CUSTOMER_ID", "CUSTOMER_ID" AS "CUSTOMER_ID_1" FROM (SELECT "PAYMENT"."CUSTOMER_ID" AS "CUSTOMER_ID", "CUSTOMER"."CUSTOMER_ID" AS "CUSTOMER_ID_1", "PAYMENT"."PAYMENT_ID" AS "PID" FROM (SELECT DISTINCT "PAYMENT_ID", "CUSTOMER_ID", "STAFF_ID" FROM "PAYMENT" WHERE "PAYMENT_ID" <= 20) "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID") "PAYMENT" WHERE "PAYMENT"."PID" > 0 ORDER BY "PAYMENT"."CUSTOMER_ID_1" DESC, "PAYMENT"."PID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "PAYMENT"`,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "17")},
		},
		{
			// The projection before the order_by selects customer_id from both
			// tables, so the order_by sorts on the first of the two result
			// columns, customer's. The projection after the row range gives
			// them other names: in the order_by's SELECT, the ORDER BY would be
			// left a name that both tables have. So it reads the row range's
			// SELECT as a subquery.
			name:    "join-order-by-range-projection-both-tables",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .customer.customer_id:a, .payment.customer_id:b, .payment.payment_id`,
			wantSQL: `SELECT "payment"."customer_id" AS "a", "payment"."customer_id_1" AS "b", "payment"."payment_id" FROM (SELECT "customer"."customer_id" AS "customer_id", "payment"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "customer_id" DESC, "payment_id" LIMIT 2 OFFSET 0) "payment" ORDER BY "payment"."customer_id" DESC, "payment"."payment_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `payment`.`customer_id` AS `a`, `payment`.`customer_id_1` AS `b`, `payment`.`payment_id` FROM (SELECT `customer`.`customer_id` AS `customer_id`, `payment`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `customer_id` DESC, `payment_id` LIMIT 2 OFFSET 0) `payment` ORDER BY `payment`.`customer_id` DESC, `payment`.`payment_id`",
				drivertype.ClickHouse: "SELECT `payment`.`customer_id` AS `a`, `payment`.`customer_id_1` AS `b`, `payment`.`payment_id` FROM (SELECT `customer`.`customer_id` AS `customer_id`, `payment`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `customer_id` DESC, `payment_id` LIMIT 2 OFFSET 0) `payment` ORDER BY `payment`.`customer_id` DESC, `payment`.`payment_id`",
				drivertype.MSSQL:      `SELECT "payment"."customer_id" AS "a", "payment"."customer_id_1" AS "b", "payment"."payment_id" FROM (SELECT "customer"."customer_id" AS "customer_id", "payment"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "customer_id" DESC, "payment_id" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "payment" ORDER BY "payment"."customer_id" DESC, "payment"."payment_id"`,
				drivertype.Oracle:     `SELECT "PAYMENT"."CUSTOMER_ID" AS "A", "PAYMENT"."CUSTOMER_ID_1" AS "B", "PAYMENT"."PAYMENT_ID" FROM (SELECT "CUSTOMER"."CUSTOMER_ID" AS "CUSTOMER_ID", "PAYMENT"."CUSTOMER_ID" AS "CUSTOMER_ID_1", "PAYMENT"."PAYMENT_ID" AS "PAYMENT_ID" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID" ORDER BY "CUSTOMER_ID" DESC, "PAYMENT_ID" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "PAYMENT" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC, "PAYMENT"."PAYMENT_ID"`,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "1"), assertSinkCellString(0, 2, "4"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "1"), assertSinkCellString(1, 2, "5"),
			},
		},
		{
			// A query can't group by an aggregate, so the group_by's
			// customer_id is the table's column, though the count takes its
			// name. The order_by precedes the projection, so it sorts the
			// groups on that key, not on the count.
			name:    "group-by-order-by-key-aggregate-alias-range",
			in:      `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id-) | count:customer_id | .[0:3]`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// As above, with the order_by before the group_by.
			name:    "order-by-group-by-key-aggregate-alias-range",
			in:      `@sakila | .payment | order_by(.customer_id-) | group_by(.customer_id) | count:customer_id | .[0:3]`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// As above, after a subquery whose columns aren't known.
			name:    "unique-group-by-order-by-key-aggregate-alias-range",
			in:      `@sakila | .payment | unique | group_by(.customer_id) | order_by(.customer_id-) | count:customer_id | .[0:3]`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM (SELECT DISTINCT * FROM "payment") "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ count(*) AS `customer_id` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM (SELECT DISTINCT * FROM `payment`) `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT count(*) AS "customer_id" FROM (SELECT DISTINCT * FROM "payment") "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT count(*) AS "CUSTOMER_ID" FROM (SELECT DISTINCT * FROM "PAYMENT") "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// An order_by that follows the projection sorts on the count, which
			// is the result column of that name.
			name:    "group-by-aggregate-alias-order-by-range",
			in:      `@sakila | .payment | group_by(.customer_id) | count:customer_id | order_by(.customer_id-) | .[0:3]`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "46"), assertSinkCellString(1, 0, "45"), assertSinkCellString(2, 0, "42"),
			},
		},
		{
			// As group-by-order-by-key-aggregate-alias-range, where the
			// count's alias is the key's name in another case: the name
			// isn't the count's, so it's the group key. Databases such as
			// SQLite match names case-insensitively, so the ORDER BY names
			// the key in full.
			name:    "group-by-order-by-key-aggregate-alias-other-case-range",
			in:      `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id-) | count:CUSTOMER_ID | .[0:3]`,
			wantSQL: `SELECT count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// As above, where the order_by follows the projection: no result
			// column has the name as it's written, so it's the group key
			// there too.
			name:    "group-by-aggregate-alias-other-case-order-by-key-range",
			in:      `@sakila | .payment | group_by(.customer_id) | count:CUSTOMER_ID | order_by(.customer_id-) | .[0:3]`,
			wantSQL: `SELECT count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// As above, where the group_by follows the projection too.
			name:         "aggregate-alias-other-case-group-by-order-by-key-range",
			in:           `@sakila | .payment | count:CUSTOMER_ID | group_by(.customer_id) | order_by(.customer_id-) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// As above, where the order_by names the count's alias as it's
			// written: it sorts on the count.
			name:    "group-by-aggregate-alias-other-case-order-by-alias-range",
			in:      `@sakila | .payment | group_by(.customer_id) | count:CUSTOMER_ID | order_by(.CUSTOMER_ID-) | .[0:3]`,
			wantSQL: `SELECT count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "CUSTOMER_ID" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `CUSTOMER_ID` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT count(*) AS `CUSTOMER_ID` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `CUSTOMER_ID` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT count(*) AS "CUSTOMER_ID" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT count(*) AS "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID" ORDER BY "CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "46"), assertSinkCellString(1, 0, "45"), assertSinkCellString(2, 0, "42"),
			},
		},
		{
			// The count's alias is the key's name in another case, after a
			// subquery whose columns aren't known.
			name:         "unique-group-by-order-by-key-aggregate-alias-other-case-range",
			in:           `@sakila | .payment | unique | group_by(.customer_id) | order_by(.customer_id-) | count:CUSTOMER_ID | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// The later projection gives the sort column's name to another
			// column, so it reads the order_by's SELECT as a subquery, which
			// has no row range, and so no ORDER BY. The order_by's names are
			// checked all the same: the subquery has no column nope.
			name:            "unique-order-by-unknown-col-shadowing-alias",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.x, .nope) | .y:x`,
			wantErrContains: "column {.nope} isn't selected by the subquery",
		},
		{
			// As above, with a row range: the column that the subquery doesn't
			// have is the error, not the ordering that can't reach the range.
			name:            "unique-order-by-unknown-col-shadowing-alias-range",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.x, .nope) | .y:x | .[0:3]`,
			wantErrContains: "column {.nope} isn't selected by the subquery",
		},
		{
			// As above, where the order_by's columns exist: the ordering
			// moves out of the subquery.
			name:         "unique-order-by-cols-shadowing-alias",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.x-, .y) | .y:x | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "THORA"), assertSinkCellString(1, 0, "JULIA"), assertSinkCellString(2, 0, "MARY"),
			},
		},
		{
			// The order_by sorts on z, an alias of the projection before it,
			// which isn't a column of the subquery. The last unique doesn't
			// select z, so the ordering can't move out to it, and the ORDER BY
			// isn't rendered. The check of the order_by's names takes z for
			// the result column that it is.
			name:    "unique-alias-order-by-alias-projection-unique",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y:z | order_by(.z) | .x | unique`,
			wantSQL: `SELECT DISTINCT "x" FROM (SELECT "x", "y" AS "z" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor") "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT `x` FROM (SELECT `x`, `y` AS `z` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor`) `actor`",
				drivertype.ClickHouse: "SELECT DISTINCT `x` FROM (SELECT `x`, `y` AS `z` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor`) `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// The order_by's store_id is the joined table's column, and not one of
			// the subquery's: it has to name its table.
			name:            "unique-join-order-by-joined-col-where-alias",
			in:              `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | order_by(.store_id) | .payment.payment_id:pid, .customer.first_name:fn | where(.fn == "MARY")`,
			wantErrContains: "column {.store_id} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The order_by's SELECT joins customer, and sorts on that table's
			// store_id. The where names an alias, so it reads that SELECT as a
			// subquery, whose ORDER BY isn't rendered.
			name:    "unique-join-order-by-joined-table-col-where-alias",
			in:      `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | order_by(.customer.store_id) | .payment.payment_id:pid, .customer.first_name:fn | where(.fn == "MARY")`,
			wantSQL: `SELECT * FROM (SELECT "payment"."payment_id" AS "pid", "customer"."first_name" AS "fn" FROM (SELECT DISTINCT "payment_id", "customer_id" FROM "payment") "payment" INNER JOIN "customer" ON "payment"."customer_id" = "customer"."customer_id") "payment" WHERE "payment"."fn" = 'MARY'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT `payment`.`payment_id` AS `pid`, `customer`.`first_name` AS `fn` FROM (SELECT DISTINCT `payment_id`, `customer_id` FROM `payment`) `payment` INNER JOIN `customer` ON `payment`.`customer_id` = `customer`.`customer_id`) `payment` WHERE `payment`.`fn` = 'MARY'",
				drivertype.ClickHouse: "SELECT * FROM (SELECT `payment`.`payment_id` AS `pid`, `customer`.`first_name` AS `fn` FROM (SELECT DISTINCT `payment_id`, `customer_id` FROM `payment`) `payment` INNER JOIN `customer` ON `payment`.`customer_id` = `customer`.`customer_id`) `payment` WHERE `payment`.`fn` = 'MARY'",
			},
			wantRecCount: 32,
		},
		{
			// The order_by sorts on pid, a column of the subquery. The projection
			// after it gives that name to the joined table's store_id: the
			// order_by's pid could be either.
			name:            "unique-join-order-by-projection-swaps-alias-joined-table-col",
			in:              `@sakila | .payment | .payment_id:pid, .payment.customer_id | unique | join(.customer, .payment.customer_id == .customer.customer_id) | order_by(.pid-) | .pid:store_id, .customer.store_id:pid`,
			wantErrContains: "column {.pid} is ambiguous, in a join after unique or a row range",
		},
		{
			// z is the later projection's alias of x, so the order_by names
			// the subquery's column x twice. The ORDER BY sorts on it once:
			// SQL Server rejects a column that's repeated there. ClickHouse
			// resolves the projection's own .x to its alias: see #1635.
			name:    "unique-order-by-later-alias-and-its-column",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.z-, .x-) | .y:x, .x:z | .[0:3]`,
			wantSQL: `SELECT "y" AS "x", "x" AS "z" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:  "SELECT `y` AS `x`, `x` AS `z` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor` ORDER BY `z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:  `SELECT "y" AS "x", "x" AS "z" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle: `SELECT "Y" AS "X", "X" AS "Z" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y" FROM "ACTOR") "ACTOR" ORDER BY "Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "THORA"), assertSinkCellString(0, 1, "200"),
				assertSinkCellString(1, 0, "JULIA"), assertSinkCellString(1, 1, "199"),
				assertSinkCellString(2, 0, "MARY"), assertSinkCellString(2, 1, "198"),
			},
		},
		{
			// As above, where the order_by follows the projection, and the
			// second term has the other direction: the first term decides.
			name:    "unique-alias-order-by-alias-and-its-column",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x:z, .y | order_by(.z-, .x) | .[0:3]`,
			wantSQL: `SELECT "x" AS "z", "y" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `x` AS `z`, `y` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor` ORDER BY `z` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `x` AS `z`, `y` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor`) `actor` ORDER BY `z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x" AS "z", "y" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor") "actor" ORDER BY "z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X" AS "Z", "Y" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y" FROM "ACTOR") "ACTOR" ORDER BY "Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// The ordering moves out of each subquery that selects its column,
			// under whatever name: x, then z, w and v. The last unique doesn't
			// select it, so its rows have no order. The order_by's column x is
			// a column of the SELECT that the order_by is written in: it isn't
			// looked up in the later ones, which don't have that name.
			name:         "unique-order-by-renamed-thrice-then-dropped",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y | unique | order_by(.x-) | .[0:3] | .x:z, .y | unique | .z:w, .y | unique | .w:v, .y | unique | .y | unique`,
			wantRecCount: 3,
		},
		{
			// A column that the order_by names twice.
			name:    "unique-order-by-repeated-col",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y | unique | order_by(.x-, .x) | .[0:3]`,
			wantSQL: `SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor" ORDER BY "x" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor` ORDER BY `x` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y` FROM `actor` ORDER BY `x` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y" FROM "actor" ORDER BY "x" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y" FROM "ACTOR" ORDER BY "X" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// The order_by sorts on a and on b, which select the same column,
			// so its second term sorts on nothing more. The ordering moves
			// out of the subquery that selects a, though it doesn't select b.
			name:    "order-by-col-under-two-aliases-unique-projection-unique-range",
			in:      `@sakila | .actor | .actor_id:a, .actor_id:b, .first_name:n | order_by(.a-, .b) | unique | .a, .n | unique | .[0:3]`,
			wantSQL: `SELECT DISTINCT "a", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor" ORDER BY "actor"."a" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT `a`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor` ORDER BY `actor`.`a` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT DISTINCT `a`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor` ORDER BY `actor`.`a` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT DISTINCT "a", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor" ORDER BY "actor"."a" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT DISTINCT "A", "N" FROM (SELECT DISTINCT "ACTOR_ID" AS "A", "ACTOR_ID" AS "B", "FIRST_NAME" AS "N" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."A" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// The order_by follows a projection, and sorts on its alias z,
			// the actor's first name. The projection after the order_by gives
			// that name to the last name. It doesn't replace the first
			// projection, which the ORDER BY needs: it reads the order_by's
			// SELECT as a subquery, so the actors are sorted on their first
			// names.
			name:    "unique-alias-order-by-alias-projection-reuses-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .x, .l:z | .[0:3]`,
			wantSQL: `SELECT "x", "l" AS "z" FROM (SELECT "x", "y" AS "z", "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" ORDER BY "actor"."z" DESC, "actor"."x" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`actor`) */ `x`, `l` AS `z` FROM (SELECT `x`, `y` AS `z`, `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`z` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `x`, `l` AS `z` FROM (SELECT `x`, `y` AS `z`, `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`z` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x", "l" AS "z" FROM (SELECT "x", "y" AS "z", "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" ORDER BY "actor"."z" DESC, "actor"."x" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X", "L" AS "Z" FROM (SELECT "X", "Y" AS "Z", "L" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR"."Z" DESC, "ACTOR"."X" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellString(0, 1, "CAGE"),
				assertSinkCellString(1, 0, "28"), assertSinkCellString(1, 1, "HOFFMAN"),
				assertSinkCellString(2, 0, "82"), assertSinkCellString(2, 1, "JOLIE"),
			},
		},
		{
			// As above, where the later projection also gives the other sort
			// column its own name.
			name:         "unique-alias-order-by-alias-projection-reuses-alias-self-alias",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .x:x, .l:z | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellString(0, 1, "CAGE"),
				assertSinkCellString(1, 0, "28"), assertSinkCellString(1, 1, "HOFFMAN"),
				assertSinkCellString(2, 0, "82"), assertSinkCellString(2, 1, "JOLIE"),
			},
		},
		{
			// As above, where the later projection doesn't select the alias:
			// the order_by still sorts on the first projection's column.
			name:         "unique-alias-order-by-alias-projection-drops-alias",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .x, .l | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellString(0, 1, "CAGE"),
				assertSinkCellString(1, 0, "28"), assertSinkCellString(1, 1, "HOFFMAN"),
				assertSinkCellString(2, 0, "82"), assertSinkCellString(2, 1, "JOLIE"),
			},
		},
		{
			// As above, where the later projection reads the alias that the
			// order_by sorts on.
			name:    "unique-alias-order-by-alias-projection-reads-alias",
			in:      `@sakila | .actor | .first_name, .last_name | unique | .first_name:x | order_by(.x-) | .x:y | .[0:3]`,
			wantSQL: `SELECT "x" AS "y" FROM (SELECT "first_name" AS "x" FROM (SELECT DISTINCT "first_name", "last_name" FROM "actor") "actor") "actor" ORDER BY "actor"."x" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `x` AS `y` FROM (SELECT `first_name` AS `x` FROM (SELECT DISTINCT `first_name`, `last_name` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`x` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `x` AS `y` FROM (SELECT `first_name` AS `x` FROM (SELECT DISTINCT `first_name`, `last_name` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`x` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x" AS "y" FROM (SELECT "first_name" AS "x" FROM (SELECT DISTINCT "first_name", "last_name" FROM "actor") "actor") "actor" ORDER BY "actor"."x" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X" AS "Y" FROM (SELECT "FIRST_NAME" AS "X" FROM (SELECT DISTINCT "FIRST_NAME", "LAST_NAME" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR"."X" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "ZERO"), assertSinkCellString(1, 0, "WOODY"), assertSinkCellString(2, 0, "WOODY"),
			},
		},
		{
			// As above, where the later projection aggregates, and its
			// group_by is written before it. The count takes the alias z that
			// the order_by sorts on, so the group_by and its projection read
			// the order_by's SELECT as a subquery. The groups aren't sorted on
			// the actors' first names: the row range can't take them in that
			// order. In one SELECT with the order_by, the groups would be
			// sorted on the count.
			name:            "unique-alias-order-by-alias-group-by-aggregate-reuses-alias",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | group_by(.l) | .l, count:z | .[0:3]`,
			wantErrContains: "the ordering of {order_by(.z-,.x)} can't reach the row range {.[0:3]}",
		},
		{
			// As above, with the group_by written after its projection.
			name:            "unique-alias-order-by-alias-aggregate-reuses-alias-group-by",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .l, count:z | group_by(.l) | .[0:3]`,
			wantErrContains: "the ordering of {order_by(.z-,.x)} can't reach the row range {.[0:3]}",
		},
		{
			// The order_by sorts on y, a column of the subquery that the first
			// projection selects, and the aggregate projection gives that
			// name to another column. So the group_by and its projection read
			// the order_by's SELECT as a subquery, as above.
			name:            "unique-order-by-col-group-by-aggregate-reuses-name",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y, .l | order_by(.y-) | group_by(.l) | .l:y, count:n | .[0:3]`,
			wantErrContains: "the ordering of {order_by(.y-)} can't reach the row range {.[0:3]}",
		},
		{
			// As above, with the group_by written after its projection.
			name:            "unique-order-by-col-aggregate-reuses-name-group-by",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y, .l | order_by(.y-) | .l:y, count:n | group_by(.l) | .[0:3]`,
			wantErrContains: "the ordering of {order_by(.y-)} can't reach the row range {.[0:3]}",
		},
		{
			// The order_by sorts on z, which the projection before it
			// defines, and on w, which only the projection after it defines.
			// No later projection takes the place of the one that gives the
			// order_by its z, though this one gives z to the same column: it
			// reads the order_by's SELECT as a subquery, which has no w.
			name:            "unique-alias-order-by-alias-and-later-alias-projection-keeps-alias",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .w, .x) | .x, .l:w, .y:z | .[0:3]`,
			wantErrContains: "column {.w} isn't selected by the subquery",
		},
		{
			// As above, without the first projection: the order_by sorts on
			// the aliases of the projection after it.
			name:         "unique-order-by-later-aliases-projection",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | order_by(.z-, .w, .x) | .x, .l:w, .y:z | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellValue(0, 1, "CAGE"), assertSinkCellValue(0, 2, "ZERO"),
				assertSinkCellString(1, 0, "28"), assertSinkCellValue(1, 1, "HOFFMAN"), assertSinkCellValue(1, 2, "WOODY"),
				assertSinkCellString(2, 0, "82"), assertSinkCellValue(2, 1, "JOLIE"), assertSinkCellValue(2, 2, "WOODY"),
			},
		},
		{
			// As above, where the later projection also reads l, which only
			// the first projection defines, as a computed column. Replacing
			// the first projection would have it read the subquery's l, the
			// last name, so it reads the order_by's SELECT as a subquery.
			name:    "unique-alias-order-by-alias-projection-keeps-alias-reads-another",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .actor.first_name:z, 1000-.x:l | order_by(.z-, .x) | .x, .actor.first_name:z, .l | .[0:3]`,
			wantSQL: `SELECT "x", "actor"."z" AS "z", "l" FROM (SELECT "x", "actor"."y" AS "z", 1000-"x" AS "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" ORDER BY "actor"."z" DESC, "actor"."x" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `x`, `actor`.`z` AS `z`, `l` FROM (SELECT `x`, `actor`.`y` AS `z`, 1000-`x` AS `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`z` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `x`, `actor`.`z` AS `z`, `l` FROM (SELECT `x`, `actor`.`y` AS `z`, 1000-`x` AS `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`z` DESC, `actor`.`x` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x", "actor"."z" AS "z", "l" FROM (SELECT "x", "actor"."y" AS "z", 1000-"x" AS "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" ORDER BY "actor"."z" DESC, "actor"."x" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X", "ACTOR"."Z" AS "Z", "L" FROM (SELECT "X", "ACTOR"."Y" AS "Z", 1000-"X" AS "L" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR"."Z" DESC, "ACTOR"."X" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellValue(0, 1, "ZERO"), assertSinkCellString(0, 2, "989"),
				assertSinkCellString(1, 0, "28"), assertSinkCellValue(1, 1, "WOODY"), assertSinkCellString(1, 2, "972"),
				assertSinkCellString(2, 0, "82"), assertSinkCellValue(2, 1, "WOODY"), assertSinkCellString(2, 2, "918"),
			},
		},
		{
			// As above, for an aggregate projection whose group_by is written
			// before it: the two read q, which only the first projection
			// defines.
			name:    "unique-alias-order-by-alias-group-by-aggregate-keeps-alias-reads-another",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-, .actor.last_name) | group_by(.z, .q) | .y:z, .q, count:n | .[0:3]`,
			wantSQL: `SELECT "z" AS "z", "q", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z", "actor"."q" ORDER BY "actor"."z" DESC, "actor"."q" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z` AS `z`, `q`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z`, `actor`.`q` ORDER BY `actor`.`z` DESC, `actor`.`q` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `z` AS `z`, `q`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z`, `actor`.`q` ORDER BY `actor`.`z` DESC, `actor`.`q` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "z" AS "z", "q", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z", "actor"."q" ORDER BY "actor"."z" DESC, "actor"."q" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "Z" AS "Z", "Q", count(*) AS "N" FROM (SELECT "X", "Y" AS "Z", "L" AS "Q" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" GROUP BY "ACTOR"."Z", "ACTOR"."Q" ORDER BY "ACTOR"."Z" DESC, "ACTOR"."Q" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(0, 1, "CAGE"), assertSinkCellString(0, 2, "1"),
				assertSinkCellValue(1, 0, "WOODY"), assertSinkCellValue(1, 1, "HOFFMAN"), assertSinkCellString(1, 2, "1"),
				assertSinkCellValue(2, 0, "WOODY"), assertSinkCellValue(2, 1, "JOLIE"), assertSinkCellString(2, 2, "1"),
			},
		},
		{
			// As above, where only the group_by reads q.
			name:    "unique-alias-order-by-alias-group-by-reads-another-aggregate-keeps-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-) | group_by(.z, .q) | .y:z, count:n | .[0:3]`,
			wantSQL: `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z", "actor"."q" ORDER BY "actor"."z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z`, `actor`.`q` ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z`, `actor`.`q` ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z", "actor"."q" ORDER BY "actor"."z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "Z" AS "Z", count(*) AS "N" FROM (SELECT "X", "Y" AS "Z", "L" AS "Q" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" GROUP BY "ACTOR"."Z", "ACTOR"."Q" ORDER BY "ACTOR"."Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellString(0, 1, "1"),
				assertSinkCellValue(1, 0, "WOODY"), assertSinkCellString(1, 1, "1"),
				assertSinkCellValue(2, 0, "WOODY"), assertSinkCellString(2, 1, "1"),
			},
		},
		{
			// As above, where only the having reads q, in a function's
			// arguments.
			name:    "unique-alias-order-by-alias-group-by-having-reads-another-aggregate-keeps-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-) | group_by(.z) | having(max(.q) > "D") | .y:z, count:n | .[0:3]`,
			wantSQL: `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z" HAVING max("actor"."q") > 'D' ORDER BY "actor"."z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z` HAVING max(`actor`.`q`) > 'D' ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z` HAVING max(`actor`.`q`) > 'D' ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z" HAVING max("actor"."q") > 'D' ORDER BY "actor"."z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "Z" AS "Z", count(*) AS "N" FROM (SELECT "X", "Y" AS "Z", "L" AS "Q" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" GROUP BY "ACTOR"."Z" HAVING max("ACTOR"."Q") > 'D' ORDER BY "ACTOR"."Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "WOODY"), assertSinkCellString(0, 1, "2"),
				assertSinkCellValue(1, 0, "WILLIAM"), assertSinkCellString(1, 1, "1"),
				assertSinkCellValue(2, 0, "WILL"), assertSinkCellString(2, 1, "1"),
			},
		},
		{
			// As above, where the having reads z in a function's arguments:
			// the rows' column, which only the first projection defines,
			// though the aggregate projection selects it the same way.
			name:    "unique-alias-order-by-alias-group-by-having-reads-alias-aggregate-keeps-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-) | group_by(.z) | having(max(.z) > "W") | .y:z, count:n | .[0:3]`,
			wantSQL: `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z" HAVING max("actor"."z") > 'W' ORDER BY "actor"."z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z` HAVING max(`actor`.`z`) > 'W' ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` AS `q` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z` HAVING max(`actor`.`z`) > 'W' ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" AS "q" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z" HAVING max("actor"."z") > 'W' ORDER BY "actor"."z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "Z" AS "Z", count(*) AS "N" FROM (SELECT "X", "Y" AS "Z", "L" AS "Q" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" GROUP BY "ACTOR"."Z" HAVING max("ACTOR"."Z") > 'W' ORDER BY "ACTOR"."Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellString(0, 1, "1"),
				assertSinkCellValue(1, 0, "WOODY"), assertSinkCellString(1, 1, "2"),
				assertSinkCellValue(2, 0, "WILLIAM"), assertSinkCellString(2, 1, "1"),
			},
		},
		{
			// The group_by names z, which the aggregate projection gives to
			// the same column as the first projection does, and the order_by
			// sorts on n too, which only the aggregate projection defines.
			// The two read the order_by's SELECT as a subquery all the same,
			// which has no n.
			name:            "unique-alias-order-by-alias-and-count-group-by-alias-aggregate-keeps-alias",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.n-, .z) | group_by(.z) | .y:z, count:n | .[0:3]`,
			wantErrContains: "column {.n} isn't selected by the subquery",
		},
		{
			// As above, without the first projection: the order_by sorts the
			// groups on their count, and then on their key.
			name:         "unique-order-by-count-and-alias-group-by-alias-aggregate",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | order_by(.n-, .z) | group_by(.z) | .y:z, count:n | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "JULIA"), assertSinkCellString(0, 1, "4"),
				assertSinkCellValue(1, 0, "KENNETH"), assertSinkCellString(1, 1, "4"),
				assertSinkCellValue(2, 0, "PENELOPE"), assertSinkCellString(2, 1, "4"),
			},
		},
		{
			// As above, where the group key takes the alias: in one SELECT
			// with the order_by, the groups would be sorted on the last name.
			name:            "unique-alias-order-by-alias-group-by-key-reuses-alias",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-) | group_by(.l) | .l:z, count:n | .[0:3]`,
			wantErrContains: "the ordering of {order_by(.z-)} can't reach the row range {.[0:3]}",
		},
		{
			// As above, where the group_by groups on the alias that the
			// order_by sorts on, which is the first name: the groups are
			// sorted on it.
			name:    "unique-alias-order-by-alias-group-by-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-) | group_by(.z) | .z, count:n | .[0:3]`,
			wantSQL: `SELECT "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z" ORDER BY "actor"."z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z` ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `z`, count(*) AS `n` FROM (SELECT `x`, `y` AS `z`, `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z` ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "z", count(*) AS "n" FROM (SELECT "x", "y" AS "z", "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z" ORDER BY "actor"."z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "Z", count(*) AS "N" FROM (SELECT "X", "Y" AS "Z", "L" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" GROUP BY "ACTOR"."Z" ORDER BY "ACTOR"."Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "ZERO"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "WOODY"), assertSinkCellString(1, 1, "2"),
				assertSinkCellString(2, 0, "WILLIAM"), assertSinkCellString(2, 1, "1"),
			},
		},
		{
			// As above, with the group_by written after its projection.
			name:         "unique-alias-order-by-alias-aggregate-group-by-alias",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-) | .z, count:n | group_by(.z) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "ZERO"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "WOODY"), assertSinkCellString(1, 1, "2"),
				assertSinkCellString(2, 0, "WILLIAM"), assertSinkCellString(2, 1, "1"),
			},
		},
		{
			// The subquery holds the two tables' customer_id columns as
			// customer_id and customer_id_1. The projection before the
			// order_by selects customer's first, so the order_by sorts on
			// that: the customer is the payment's staff member, 2 at most.
			// The projection after the row range selects payment's under
			// that name, and reads the row range's SELECT as a subquery:
			// the first two payments of staff member 2 are 4 and 5, of
			// customer 1.
			name:    "join-unique-qualified-cols-order-by-range-projection-other-table",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | unique | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .payment.customer_id, .payment.payment_id`,
			wantSQL: `SELECT "payment"."customer_id_1" AS "customer_id", "payment"."payment_id" FROM (SELECT "payment"."customer_id_1" AS "customer_id", "payment"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM (SELECT DISTINCT "payment"."customer_id" AS "customer_id", "customer"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id") "payment" ORDER BY "customer_id" DESC, "payment_id" LIMIT 2 OFFSET 0) "payment" ORDER BY "payment"."customer_id" DESC, "payment"."payment_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT /*+ NO_MERGE(`payment`) */ `payment`.`customer_id_1` AS `customer_id`, `payment`.`payment_id` FROM (SELECT `payment`.`customer_id_1` AS `customer_id`, `payment`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM (SELECT DISTINCT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id`) `payment` ORDER BY `customer_id` DESC, `payment_id` LIMIT 2 OFFSET 0) `payment` ORDER BY `payment`.`customer_id` DESC, `payment`.`payment_id`",
				drivertype.ClickHouse: "SELECT `payment`.`customer_id_1` AS `customer_id`, `payment`.`payment_id` FROM (SELECT `payment`.`customer_id_1` AS `customer_id`, `payment`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM (SELECT DISTINCT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id`) `payment` ORDER BY `customer_id` DESC, `payment_id` LIMIT 2 OFFSET 0) `payment` ORDER BY `payment`.`customer_id` DESC, `payment`.`payment_id`",
				drivertype.MSSQL:      `SELECT "payment"."customer_id_1" AS "customer_id", "payment"."payment_id" FROM (SELECT "payment"."customer_id_1" AS "customer_id", "payment"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM (SELECT DISTINCT "payment"."customer_id" AS "customer_id", "customer"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id") "payment" ORDER BY "customer_id" DESC, "payment_id" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "payment" ORDER BY "payment"."customer_id" DESC, "payment"."payment_id"`,
				drivertype.Oracle:     `SELECT "PAYMENT"."CUSTOMER_ID_1" AS "CUSTOMER_ID", "PAYMENT"."PAYMENT_ID" FROM (SELECT "PAYMENT"."CUSTOMER_ID_1" AS "CUSTOMER_ID", "PAYMENT"."CUSTOMER_ID" AS "CUSTOMER_ID_1", "PAYMENT"."PAYMENT_ID" AS "PAYMENT_ID" FROM (SELECT DISTINCT "PAYMENT"."CUSTOMER_ID" AS "CUSTOMER_ID", "CUSTOMER"."CUSTOMER_ID" AS "CUSTOMER_ID_1", "PAYMENT"."PAYMENT_ID" AS "PAYMENT_ID" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID") "PAYMENT" ORDER BY "CUSTOMER_ID" DESC, "PAYMENT_ID" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "PAYMENT" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC, "PAYMENT"."PAYMENT_ID"`,
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "4"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "5"),
			},
		},
		{
			// As above, where the row range follows the later projection.
			name:         "join-unique-qualified-cols-order-by-projection-other-table-range",
			in:           `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | unique | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .payment.customer_id, .payment.payment_id | .[0:2]`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "4"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "5"),
			},
		},
		{
			// The subquery holds actor_id as first_name, and first_name as x.
			// The projection before the order_by selects the table's
			// first_name under its own name, and the order_by sorts on that.
			// The projection after the row range doesn't replace it. ClickHouse
			// resolves the first projection's own .actor.first_name to its
			// alias: see #1635.
			name:    "unique-renamed-qualified-col-order-by-range-projection",
			in:      `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-, .actor_id) | .[0:3] | .actor.actor_id`,
			wantSQL: `SELECT "actor"."actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor" ORDER BY "first_name" DESC, "actor_id" LIMIT 3 OFFSET 0) "actor" ORDER BY "actor"."first_name" DESC, "actor"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:  "SELECT `actor`.`actor_id` FROM (SELECT `actor`.`x` AS `first_name`, `actor`.`first_name` AS `actor_id` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `first_name` AS `x` FROM `actor`) `actor` ORDER BY `first_name` DESC, `actor_id` LIMIT 3 OFFSET 0) `actor` ORDER BY `actor`.`first_name` DESC, `actor`.`actor_id`",
				drivertype.MSSQL:  `SELECT "actor"."actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor" ORDER BY "first_name" DESC, "actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "actor" ORDER BY "actor"."first_name" DESC, "actor"."actor_id"`,
				drivertype.Oracle: `SELECT "ACTOR"."ACTOR_ID" FROM (SELECT "ACTOR"."X" AS "FIRST_NAME", "ACTOR"."FIRST_NAME" AS "ACTOR_ID" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "FIRST_NAME" AS "X" FROM "ACTOR") "ACTOR" ORDER BY "FIRST_NAME" DESC, "ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "ACTOR" ORDER BY "ACTOR"."FIRST_NAME" DESC, "ACTOR"."ACTOR_ID"`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "11"), assertSinkCellString(1, 0, "28"), assertSinkCellString(2, 0, "82"),
			},
		},
		{
			// As above, through a second subquery, which selects the two
			// columns by the names that the first gave them: its first_name is
			// still the actor's id. So the projection after the row range
			// doesn't replace the one that the order_by sorts on.
			name:    "unique-unique-renamed-qualified-col-order-by-range-projection",
			in:      `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .first_name, .x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-) | .[0:1] | .actor.actor_id`,
			wantSQL: `SELECT "actor"."actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "first_name", "x" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor") "actor" ORDER BY "first_name" DESC LIMIT 1 OFFSET 0) "actor" ORDER BY "actor"."first_name" DESC`,
			override: driverMap{
				drivertype.MySQL:  "SELECT `actor`.`actor_id` FROM (SELECT `actor`.`x` AS `first_name`, `actor`.`first_name` AS `actor_id` FROM (SELECT DISTINCT `first_name`, `x` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `first_name` AS `x` FROM `actor`) `actor`) `actor` ORDER BY `first_name` DESC LIMIT 1 OFFSET 0) `actor` ORDER BY `actor`.`first_name` DESC",
				drivertype.MSSQL:  `SELECT "actor"."actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "first_name", "x" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor") "actor" ORDER BY "first_name" DESC OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY) "actor" ORDER BY "actor"."first_name" DESC`,
				drivertype.Oracle: `SELECT "ACTOR"."ACTOR_ID" FROM (SELECT "ACTOR"."X" AS "FIRST_NAME", "ACTOR"."FIRST_NAME" AS "ACTOR_ID" FROM (SELECT DISTINCT "FIRST_NAME", "X" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "FIRST_NAME" AS "X" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "FIRST_NAME" DESC OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY) "ACTOR" ORDER BY "ACTOR"."FIRST_NAME" DESC`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "11")},
		},
		{
			// A selector that names its table is the table's column, through
			// every subquery. The first unique holds the actor's id under the
			// name first_name, and the last name under x. The second selects
			// those two columns by those names. So ".actor.last_name" is the
			// column x, and ".actor.actor_id" is the column first_name.
			name:    "unique-renamed-cols-twice-table-selectors",
			in:      `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | .first_name, .x | unique | .actor.last_name, .actor.actor_id | order_by(.actor_id) | .[0:3]`,
			wantSQL: `SELECT "actor"."x" AS "last_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "first_name", "x" FROM (SELECT DISTINCT "actor_id" AS "first_name", "last_name" AS "x" FROM "actor") "actor") "actor" ORDER BY "actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor`.`x` AS `last_name`, `actor`.`first_name` AS `actor_id` FROM (SELECT DISTINCT `first_name`, `x` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `last_name` AS `x` FROM `actor`) `actor`) `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`x` AS `last_name`, `actor`.`first_name` AS `actor_id` FROM (SELECT DISTINCT `first_name`, `x` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `last_name` AS `x` FROM `actor`) `actor`) `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor"."x" AS "last_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "first_name", "x" FROM (SELECT DISTINCT "actor_id" AS "first_name", "last_name" AS "x" FROM "actor") "actor") "actor" ORDER BY "actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR"."X" AS "LAST_NAME", "ACTOR"."FIRST_NAME" AS "ACTOR_ID" FROM (SELECT DISTINCT "FIRST_NAME", "X" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "LAST_NAME" AS "X" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "GUINESS"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "WAHLBERG"), assertSinkCellString(1, 1, "2"),
				assertSinkCellString(2, 0, "CHASE"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// As above. The actor's first name isn't selected by the first
			// unique: its column first_name holds the id.
			name:            "unique-renamed-cols-twice-table-selector-of-dropped-col",
			in:              `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | .first_name, .x | unique | .actor.first_name`,
			wantErrContains: "column {.actor.first_name} isn't selected by the subquery",
		},
		{
			// As above, through three subqueries, each of which renames the
			// columns.
			name:    "unique-renamed-cols-thrice-table-selectors",
			in:      `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | .first_name:p, .x:q | unique | .q:first_name, .p:x | unique | .actor.last_name, .actor.actor_id | order_by(.actor_id) | .[0:3]`,
			wantSQL: `SELECT "actor"."first_name" AS "last_name", "actor"."x" AS "actor_id" FROM (SELECT DISTINCT "q" AS "first_name", "p" AS "x" FROM (SELECT DISTINCT "first_name" AS "p", "x" AS "q" FROM (SELECT DISTINCT "actor_id" AS "first_name", "last_name" AS "x" FROM "actor") "actor") "actor") "actor" ORDER BY "actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor`.`first_name` AS `last_name`, `actor`.`x` AS `actor_id` FROM (SELECT DISTINCT `q` AS `first_name`, `p` AS `x` FROM (SELECT DISTINCT `first_name` AS `p`, `x` AS `q` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `last_name` AS `x` FROM `actor`) `actor`) `actor`) `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`first_name` AS `last_name`, `actor`.`x` AS `actor_id` FROM (SELECT DISTINCT `q` AS `first_name`, `p` AS `x` FROM (SELECT DISTINCT `first_name` AS `p`, `x` AS `q` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `last_name` AS `x` FROM `actor`) `actor`) `actor`) `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor"."first_name" AS "last_name", "actor"."x" AS "actor_id" FROM (SELECT DISTINCT "q" AS "first_name", "p" AS "x" FROM (SELECT DISTINCT "first_name" AS "p", "x" AS "q" FROM (SELECT DISTINCT "actor_id" AS "first_name", "last_name" AS "x" FROM "actor") "actor") "actor") "actor" ORDER BY "actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR"."FIRST_NAME" AS "LAST_NAME", "ACTOR"."X" AS "ACTOR_ID" FROM (SELECT DISTINCT "Q" AS "FIRST_NAME", "P" AS "X" FROM (SELECT DISTINCT "FIRST_NAME" AS "P", "X" AS "Q" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "LAST_NAME" AS "X" FROM "ACTOR") "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "GUINESS"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "WAHLBERG"), assertSinkCellString(1, 1, "2"),
				assertSinkCellString(2, 0, "CHASE"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// As above, where a subquery between the two projections selects
			// all the columns of the first.
			name:         "unique-renamed-cols-where-unique-table-selectors",
			in:           `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | where(.first_name < 4) | unique | .first_name, .x | unique | .actor.last_name, .actor.actor_id | order_by(.actor_id)`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "GUINESS"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "WAHLBERG"), assertSinkCellString(1, 1, "2"),
				assertSinkCellString(2, 0, "CHASE"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// A where and an order_by name the table's columns too.
			name:    "unique-renamed-cols-twice-where-order-by-table-selectors",
			in:      `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | .first_name, .x | unique | where(.actor.actor_id < 4) | order_by(.actor.last_name)`,
			wantSQL: `SELECT * FROM (SELECT DISTINCT "first_name", "x" FROM (SELECT DISTINCT "actor_id" AS "first_name", "last_name" AS "x" FROM "actor") "actor") "actor" WHERE "actor"."first_name" < 4 ORDER BY "actor"."x"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT DISTINCT `first_name`, `x` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `last_name` AS `x` FROM `actor`) `actor`) `actor` WHERE `actor`.`first_name` < 4 ORDER BY `actor`.`x`",
				drivertype.ClickHouse: "SELECT * FROM (SELECT DISTINCT `first_name`, `x` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `last_name` AS `x` FROM `actor`) `actor`) `actor` WHERE `actor`.`first_name` < 4 ORDER BY `actor`.`x`",
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "3"), assertSinkCellString(0, 1, "CHASE"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "GUINESS"),
				assertSinkCellString(2, 0, "2"), assertSinkCellString(2, 1, "WAHLBERG"),
			},
		},
		{
			// So does a group_by.
			name:         "unique-renamed-cols-twice-group-by-table-selector",
			in:           `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | .first_name, .x | unique | group_by(.actor.last_name) | .actor.last_name, count:n | order_by(.n-, .last_name) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "KILMER"), assertSinkCellString(0, 1, "5"),
				assertSinkCellString(1, 0, "NOLTE"), assertSinkCellString(1, 1, "4"),
				assertSinkCellString(2, 0, "TEMPLE"), assertSinkCellString(2, 1, "4"),
			},
		},
		{
			// So does the predicate of a join to the subquery.
			name:         "unique-renamed-cols-twice-join-table-selectors",
			in:           `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | .first_name, .x | unique | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | .actor.last_name, .film_actor.film_id | order_by(.film_actor.film_id, .actor.last_name) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "CAGE"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "DUKAKIS"), assertSinkCellString(1, 1, "1"),
				assertSinkCellString(2, 0, "GABLE"), assertSinkCellString(2, 1, "1"),
			},
		},
		{
			// The first unique selects from a join, and gives the actor's id
			// the name of film_actor's column, film_id. The second selects
			// that column by its name. A selector of each table's column still
			// finds it.
			name:    "join-unique-renamed-cols-twice-table-selectors",
			in:      `@sakila | .actor | join(.film_actor, .actor_id) | .actor.actor_id:film_id, .film_actor.film_id:x | unique | .film_id, .x | unique | .film_actor.film_id, .actor.actor_id | order_by(.actor_id, .film_id) | .[0:3]`,
			wantSQL: `SELECT "actor"."x" AS "film_id", "actor"."film_id" AS "actor_id" FROM (SELECT DISTINCT "film_id", "x" FROM (SELECT DISTINCT "actor"."actor_id" AS "film_id", "film_actor"."film_id" AS "x" FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id") "actor") "actor" ORDER BY "actor_id", "film_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor`.`x` AS `film_id`, `actor`.`film_id` AS `actor_id` FROM (SELECT DISTINCT `film_id`, `x` FROM (SELECT DISTINCT `actor`.`actor_id` AS `film_id`, `film_actor`.`film_id` AS `x` FROM `actor` INNER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id`) `actor`) `actor` ORDER BY `actor_id`, `film_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`x` AS `film_id`, `actor`.`film_id` AS `actor_id` FROM (SELECT DISTINCT `film_id`, `x` FROM (SELECT DISTINCT `actor`.`actor_id` AS `film_id`, `film_actor`.`film_id` AS `x` FROM `actor` INNER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id`) `actor`) `actor` ORDER BY `actor_id`, `film_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor"."x" AS "film_id", "actor"."film_id" AS "actor_id" FROM (SELECT DISTINCT "film_id", "x" FROM (SELECT DISTINCT "actor"."actor_id" AS "film_id", "film_actor"."film_id" AS "x" FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id") "actor") "actor" ORDER BY "actor_id", "film_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR"."X" AS "FILM_ID", "ACTOR"."FILM_ID" AS "ACTOR_ID" FROM (SELECT DISTINCT "FILM_ID", "X" FROM (SELECT DISTINCT "ACTOR"."ACTOR_ID" AS "FILM_ID", "FILM_ACTOR"."FILM_ID" AS "X" FROM "ACTOR" INNER JOIN "FILM_ACTOR" ON "ACTOR"."ACTOR_ID" = "FILM_ACTOR"."ACTOR_ID") "ACTOR") "ACTOR" ORDER BY "ACTOR_ID", "FILM_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 0, "23"), assertSinkCellString(1, 1, "1"),
				assertSinkCellString(2, 0, "25"), assertSinkCellString(2, 1, "1"),
			},
		},
		{
			// The join is in the second of four SELECTs. The first unique
			// holds the actor's id under the name film_id, which is also a
			// column of film_actor, and the SELECT that joins renames both
			// tables' columns. The third selects them by those names. A
			// selector of each table's column finds it through all three.
			name:    "unique-renamed-col-join-unique-unique-table-selectors",
			in:      `@sakila | .actor | .actor_id:film_id, .last_name:x | unique | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | .film_actor.film_id:fid, .actor.actor_id:aid, .x | unique | .fid, .aid, .x | unique | .actor.actor_id, .film_actor.film_id, .actor.last_name | order_by(.actor_id, .film_id) | .[0:3]`,
			wantSQL: `SELECT "actor"."aid" AS "actor_id", "actor"."fid" AS "film_id", "actor"."x" AS "last_name" FROM (SELECT DISTINCT "fid", "aid", "x" FROM (SELECT DISTINCT "film_actor"."film_id" AS "fid", "actor"."film_id" AS "aid", "actor"."x" FROM (SELECT DISTINCT "actor_id" AS "film_id", "last_name" AS "x" FROM "actor") "actor" INNER JOIN "film_actor" ON "actor"."film_id" = "film_actor"."actor_id") "actor") "actor" ORDER BY "actor_id", "film_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor`.`aid` AS `actor_id`, `actor`.`fid` AS `film_id`, `actor`.`x` AS `last_name` FROM (SELECT DISTINCT `fid`, `aid`, `x` FROM (SELECT DISTINCT `film_actor`.`film_id` AS `fid`, `actor`.`film_id` AS `aid`, `actor`.`x` FROM (SELECT DISTINCT `actor_id` AS `film_id`, `last_name` AS `x` FROM `actor`) `actor` INNER JOIN `film_actor` ON `actor`.`film_id` = `film_actor`.`actor_id`) `actor`) `actor` ORDER BY `actor_id`, `film_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`aid` AS `actor_id`, `actor`.`fid` AS `film_id`, `actor`.`x` AS `last_name` FROM (SELECT DISTINCT `fid`, `aid`, `x` FROM (SELECT DISTINCT `film_actor`.`film_id` AS `fid`, `actor`.`film_id` AS `aid`, `actor`.`x` FROM (SELECT DISTINCT `actor_id` AS `film_id`, `last_name` AS `x` FROM `actor`) `actor` INNER JOIN `film_actor` ON `actor`.`film_id` = `film_actor`.`actor_id`) `actor`) `actor` ORDER BY `actor_id`, `film_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor"."aid" AS "actor_id", "actor"."fid" AS "film_id", "actor"."x" AS "last_name" FROM (SELECT DISTINCT "fid", "aid", "x" FROM (SELECT DISTINCT "film_actor"."film_id" AS "fid", "actor"."film_id" AS "aid", "actor"."x" FROM (SELECT DISTINCT "actor_id" AS "film_id", "last_name" AS "x" FROM "actor") "actor" INNER JOIN "film_actor" ON "actor"."film_id" = "film_actor"."actor_id") "actor") "actor" ORDER BY "actor_id", "film_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR"."AID" AS "ACTOR_ID", "ACTOR"."FID" AS "FILM_ID", "ACTOR"."X" AS "LAST_NAME" FROM (SELECT DISTINCT "FID", "AID", "X" FROM (SELECT DISTINCT "FILM_ACTOR"."FILM_ID" AS "FID", "ACTOR"."FILM_ID" AS "AID", "ACTOR"."X" FROM (SELECT DISTINCT "ACTOR_ID" AS "FILM_ID", "LAST_NAME" AS "X" FROM "ACTOR") "ACTOR" INNER JOIN "FILM_ACTOR" ON "ACTOR"."FILM_ID" = "FILM_ACTOR"."ACTOR_ID") "ACTOR") "ACTOR" ORDER BY "ACTOR_ID", "FILM_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "1"), assertSinkCellString(0, 2, "GUINESS"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "23"), assertSinkCellString(1, 2, "GUINESS"),
				assertSinkCellString(2, 0, "1"), assertSinkCellString(2, 1, "25"), assertSinkCellString(2, 2, "GUINESS"),
			},
		},
		{
			// The SELECT that joins selects film_actor's film_id, and not the
			// subquery's column of that name, which holds the actor's id. So
			// the actor's id isn't selected: film_actor's column isn't read in
			// its place.
			name:            "unique-renamed-col-join-unique-table-selector-of-dropped-col",
			in:              `@sakila | .actor | .actor_id:film_id, .last_name:x | unique | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | .film_actor.film_id, .x | unique | .actor.actor_id`,
			wantErrContains: "column {.actor.actor_id} isn't selected by the subquery",
		},
		{
			// The second unique selects the actor's id twice, as p and as q.
			// The selector of the table's column reads the first of them.
			name:    "unique-col-selected-twice-unique-table-selectors",
			in:      `@sakila | .actor | .actor_id:a, .first_name:f | unique | .a:p, .a:q, .f | unique | .actor.actor_id, .actor.first_name | order_by(.actor_id) | .[0:3]`,
			wantSQL: `SELECT "actor"."p" AS "actor_id", "actor"."f" AS "first_name" FROM (SELECT DISTINCT "a" AS "p", "a" AS "q", "f" FROM (SELECT DISTINCT "actor_id" AS "a", "first_name" AS "f" FROM "actor") "actor") "actor" ORDER BY "actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor`.`p` AS `actor_id`, `actor`.`f` AS `first_name` FROM (SELECT DISTINCT `a` AS `p`, `a` AS `q`, `f` FROM (SELECT DISTINCT `actor_id` AS `a`, `first_name` AS `f` FROM `actor`) `actor`) `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`p` AS `actor_id`, `actor`.`f` AS `first_name` FROM (SELECT DISTINCT `a` AS `p`, `a` AS `q`, `f` FROM (SELECT DISTINCT `actor_id` AS `a`, `first_name` AS `f` FROM `actor`) `actor`) `actor` ORDER BY `actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor"."p" AS "actor_id", "actor"."f" AS "first_name" FROM (SELECT DISTINCT "a" AS "p", "a" AS "q", "f" FROM (SELECT DISTINCT "actor_id" AS "a", "first_name" AS "f" FROM "actor") "actor") "actor" ORDER BY "actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR"."P" AS "ACTOR_ID", "ACTOR"."F" AS "FIRST_NAME" FROM (SELECT DISTINCT "A" AS "P", "A" AS "Q", "F" FROM (SELECT DISTINCT "ACTOR_ID" AS "A", "FIRST_NAME" AS "F" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "PENELOPE"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "NICK"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "ED"),
			},
		},
		{
			// The first unique selects the actor's id twice, as a and under
			// its own name. The second keeps only the second of them, which
			// the selector of the table's column reads.
			name:    "unique-col-selected-twice-unique-other-copy-table-selector",
			in:      `@sakila | .actor | .actor_id:a, .actor_id | unique | .actor_id | unique | .actor.actor_id | order_by(.actor.actor_id) | .[0:3]`,
			wantSQL: `SELECT "actor"."actor_id" FROM (SELECT DISTINCT "actor_id" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" FROM "actor") "actor") "actor" ORDER BY "actor"."actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor`.`actor_id` FROM (SELECT DISTINCT `actor_id` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`actor_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`actor_id` FROM (SELECT DISTINCT `actor_id` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor"."actor_id" FROM (SELECT DISTINCT "actor_id" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" FROM "actor") "actor") "actor" ORDER BY "actor"."actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR"."ACTOR_ID" FROM (SELECT DISTINCT "ACTOR_ID" FROM (SELECT DISTINCT "ACTOR_ID" AS "A", "ACTOR_ID" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR"."ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "2"), assertSinkCellString(2, 0, "3"),
			},
		},
		{
			// As above, for a where.
			name:         "unique-col-selected-twice-unique-other-copy-where-table-selector",
			in:           `@sakila | .actor | .actor_id:a, .actor_id | unique | .actor_id | unique | where(.actor.actor_id <= 2)`,
			wantRecCount: 2,
		},
		{
			// As above, where the third unique keeps the second copy of
			// three levels' worth: a, then b, each selected next to a copy
			// that the next level drops.
			name:         "unique-col-selected-twice-twice-table-selector",
			in:           `@sakila | .actor | .actor_id:a, .actor_id:b | unique | .a:c, .b:d, .b | unique | .b | unique | where(.actor.actor_id <= 2)`,
			wantRecCount: 2,
		},
		{
			// A projection after the unique doesn't select the join's columns for
			// it: the unique applies to every column of the join.
			name:            "unique-renamed-cols-join-unique-table-selector",
			in:              `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | unique | .actor.first_name | unique | order_by(.actor.first_name) | .[0:3]`,
			wantErrContains: "a join after unique or a row range selects no columns before {unique}",
		},
		{
			// A join that follows a unique has to select its columns before a row
			// range too: the where would read the range's rows as a subquery.
			name:            "unique-renamed-cols-join-range-where-table-selector",
			in:              `@sakila | .actor | .actor_id:first_name, .last_name:x | unique | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | order_by(.film_actor.film_id, .film_actor.actor_id) | .[0:5] | where(.actor.last_name == "TRACY")`,
			wantErrContains: "a join after unique or a row range selects no columns before {.[0:5]}",
		},
		{
			// The grouped query is a subquery, which gives its result columns
			// k and K distinct names, k and K_1. So the HAVING can name the
			// alias on MySQL and MariaDB, which match an alias in any case.
			name:    "unique-group-by-having-expr-alias-of-another-case-range-where",
			in:      `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | .staff_id+10:k, .staff_id+20:K, count:n | group_by(.k, .K) | having(.K > 21) | order_by(.k) | .[0:2] | where(.n > 0)`,
			wantSQL: `SELECT * FROM (SELECT "staff_id"+10 AS "k", "staff_id"+20 AS "K_1", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "staff_id", "customer_id" FROM "payment") "payment" GROUP BY ("payment"."staff_id"+10), ("payment"."staff_id"+20) HAVING ("payment"."staff_id"+20) > 21 ORDER BY "k" LIMIT 2 OFFSET 0) "payment" WHERE "payment"."n" > 0 ORDER BY "payment"."k"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT `staff_id`+10 AS `k`, `staff_id`+20 AS `K_1`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id` FROM `payment`) `payment` GROUP BY (`payment`.`staff_id`+10), (`payment`.`staff_id`+20) HAVING `K_1` > 21 ORDER BY `k` LIMIT 2 OFFSET 0) `payment` WHERE `payment`.`n` > 0 ORDER BY `payment`.`k`",
				drivertype.ClickHouse: "SELECT * FROM (SELECT `staff_id`+10 AS `k`, `staff_id`+20 AS `K_1`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id` FROM `payment`) `payment` GROUP BY (`payment`.`staff_id`+10), (`payment`.`staff_id`+20) HAVING (`payment`.`staff_id`+20) > 21 ORDER BY `k` LIMIT 2 OFFSET 0) `payment` WHERE `payment`.`n` > 0 ORDER BY `payment`.`k`",
				drivertype.MSSQL:      `SELECT * FROM (SELECT "staff_id"+10 AS "k", "staff_id"+20 AS "K_1", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "staff_id", "customer_id" FROM "payment") "payment" GROUP BY ("payment"."staff_id"+10), ("payment"."staff_id"+20) HAVING ("payment"."staff_id"+20) > 21 ORDER BY "k" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "payment" WHERE "payment"."n" > 0 ORDER BY "payment"."k"`,
				drivertype.Oracle:     `SELECT * FROM (SELECT "STAFF_ID"+10 AS "K", "STAFF_ID"+20 AS "K_1", count(*) AS "N" FROM (SELECT DISTINCT "PAYMENT_ID", "STAFF_ID", "CUSTOMER_ID" FROM "PAYMENT") "PAYMENT" GROUP BY ("PAYMENT"."STAFF_ID"+10), ("PAYMENT"."STAFF_ID"+20) HAVING ("PAYMENT"."STAFF_ID"+20) > 21 ORDER BY "K" OFFSET 0 ROWS FETCH NEXT 2 ROWS ONLY) "PAYMENT" WHERE "PAYMENT"."N" > 0 ORDER BY "PAYMENT"."K"`,
				drivertype.BigQuery:   "SELECT * FROM (SELECT `staff_id`+10 AS `k`, `staff_id`+20 AS `K_1`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY (`sq_tbl_payment`.`staff_id`+10), (`sq_tbl_payment`.`staff_id`+20) HAVING `K_1` > 21 ORDER BY `k` LIMIT 2 OFFSET 0) `sq_tbl_payment` WHERE `sq_tbl_payment`.`n` > 0 ORDER BY `sq_tbl_payment`.`k`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "12"), assertSinkCellString(0, 1, "22"), assertSinkCellString(0, 2, "7992"),
			},
		},
		{
			// As above, where the expression's alias has the name of the
			// group key customer_id in another case. The subquery names the
			// column CUSTOMER_ID_1, which the HAVING names on MySQL and
			// MariaDB: no GROUP BY column has that name.
			name:    "unique-group-by-having-expr-alias-of-key-in-another-case-range-where",
			in:      `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | .customer_id, .staff_id+10:CUSTOMER_ID, count:n | group_by(.customer_id, .CUSTOMER_ID) | having(.CUSTOMER_ID > 11) | order_by(.customer_id) | .[0:3] | where(.n > 0)`,
			wantSQL: `SELECT * FROM (SELECT "customer_id", "staff_id"+10 AS "CUSTOMER_ID_1", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "staff_id", "customer_id" FROM "payment") "payment" GROUP BY "payment"."customer_id", ("payment"."staff_id"+10) HAVING ("payment"."staff_id"+10) > 11 ORDER BY "customer_id" LIMIT 3 OFFSET 0) "payment" WHERE "payment"."n" > 0 ORDER BY "payment"."customer_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT `customer_id`, `staff_id`+10 AS `CUSTOMER_ID_1`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id` FROM `payment`) `payment` GROUP BY `payment`.`customer_id`, (`payment`.`staff_id`+10) HAVING `CUSTOMER_ID_1` > 11 ORDER BY `customer_id` LIMIT 3 OFFSET 0) `payment` WHERE `payment`.`n` > 0 ORDER BY `payment`.`customer_id`",
				drivertype.ClickHouse: "SELECT * FROM (SELECT `payment`.`customer_id`, `staff_id`+10 AS `CUSTOMER_ID_1`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id` FROM `payment`) `payment` GROUP BY `payment`.`customer_id`, (`payment`.`staff_id`+10) HAVING (`payment`.`staff_id`+10) > 11 ORDER BY `customer_id` LIMIT 3 OFFSET 0) `payment` WHERE `payment`.`n` > 0 ORDER BY `payment`.`customer_id`",
				drivertype.MSSQL:      `SELECT * FROM (SELECT "customer_id", "staff_id"+10 AS "CUSTOMER_ID_1", count(*) AS "n" FROM (SELECT DISTINCT "payment_id", "staff_id", "customer_id" FROM "payment") "payment" GROUP BY "payment"."customer_id", ("payment"."staff_id"+10) HAVING ("payment"."staff_id"+10) > 11 ORDER BY "customer_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "payment" WHERE "payment"."n" > 0 ORDER BY "payment"."customer_id"`,
				drivertype.Oracle:     `SELECT * FROM (SELECT "CUSTOMER_ID", "STAFF_ID"+10 AS "CUSTOMER_ID_1", count(*) AS "N" FROM (SELECT DISTINCT "PAYMENT_ID", "STAFF_ID", "CUSTOMER_ID" FROM "PAYMENT") "PAYMENT" GROUP BY "PAYMENT"."CUSTOMER_ID", ("PAYMENT"."STAFF_ID"+10) HAVING ("PAYMENT"."STAFF_ID"+10) > 11 ORDER BY "CUSTOMER_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "PAYMENT" WHERE "PAYMENT"."N" > 0 ORDER BY "PAYMENT"."CUSTOMER_ID"`,
				drivertype.BigQuery:   "SELECT * FROM (SELECT `customer_id`, `staff_id`+10 AS `CUSTOMER_ID_1`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY `sq_tbl_payment`.`customer_id`, (`sq_tbl_payment`.`staff_id`+10) HAVING `CUSTOMER_ID_1` > 11 ORDER BY `customer_id` LIMIT 3 OFFSET 0) `sq_tbl_payment` WHERE `sq_tbl_payment`.`n` > 0 ORDER BY `sq_tbl_payment`.`customer_id`",
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "12"), assertSinkCellString(0, 2, "15"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "12"), assertSinkCellString(1, 2, "12"),
				assertSinkCellString(2, 0, "3"), assertSinkCellString(2, 1, "12"), assertSinkCellString(2, 2, "12"),
			},
		},
		{
			// The columns a and b both hold the actor_id, and the order_by
			// sorts on a. The later projection selects b alone, which holds
			// the same values, so the ordering reaches the row range on it.
			name:    "order-by-col-under-two-aliases-unique-projection-of-other-unique-range",
			in:      `@sakila | .actor | .actor_id:a, .actor_id:b, .first_name:n | order_by(.a-, .b) | unique | .b, .n | unique | .[0:3]`,
			wantSQL: `SELECT DISTINCT "b", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor" ORDER BY "actor"."b" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT `b`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor` ORDER BY `actor`.`b` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT DISTINCT `b`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor` ORDER BY `actor`.`b` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT DISTINCT "b", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor" ORDER BY "actor"."b" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT DISTINCT "B", "N" FROM (SELECT DISTINCT "ACTOR_ID" AS "A", "ACTOR_ID" AS "B", "FIRST_NAME" AS "N" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."B" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// As above, where the order_by names a alone.
			name:    "order-by-col-alias-unique-projection-of-its-copy-unique-range",
			in:      `@sakila | .actor | .actor_id:a, .actor_id:b, .first_name:n | order_by(.a-) | unique | .b, .n | unique | .[0:3]`,
			wantSQL: `SELECT DISTINCT "b", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor" ORDER BY "actor"."b" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT `b`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor` ORDER BY `actor`.`b` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT DISTINCT `b`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor` ORDER BY `actor`.`b` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT DISTINCT "b", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor" ORDER BY "actor"."b" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT DISTINCT "B", "N" FROM (SELECT DISTINCT "ACTOR_ID" AS "A", "ACTOR_ID" AS "B", "FIRST_NAME" AS "N" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."B" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// As above, where the projection renames b, and the where reads
			// it as a subquery. That projection isn't a SELECT DISTINCT, so it
			// could sort on a, which it doesn't select. The ordering reaches
			// the row range on c, which holds a's values.
			name:    "order-by-col-alias-unique-projection-of-its-copy-where-unique-range",
			in:      `@sakila | .actor | .actor_id:a, .actor_id:b, .first_name:n | order_by(.a-) | unique | .b:c, .n | where(.c > 100) | unique | .[0:3]`,
			wantSQL: `SELECT DISTINCT * FROM (SELECT "b" AS "c", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor") "actor" WHERE "actor"."c" > 100 ORDER BY "actor"."c" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT DISTINCT * FROM (SELECT `b` AS `c`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor`) `actor` WHERE `actor`.`c` > 100 ORDER BY `actor`.`c` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT DISTINCT * FROM (SELECT `b` AS `c`, `n` FROM (SELECT DISTINCT `actor_id` AS `a`, `actor_id` AS `b`, `first_name` AS `n` FROM `actor`) `actor`) `actor` WHERE `actor`.`c` > 100 ORDER BY `actor`.`c` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT DISTINCT * FROM (SELECT "b" AS "c", "n" FROM (SELECT DISTINCT "actor_id" AS "a", "actor_id" AS "b", "first_name" AS "n" FROM "actor") "actor") "actor" WHERE "actor"."c" > 100 ORDER BY "actor"."c" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT DISTINCT * FROM (SELECT "B" AS "C", "N" FROM (SELECT DISTINCT "ACTOR_ID" AS "A", "ACTOR_ID" AS "B", "FIRST_NAME" AS "N" FROM "ACTOR") "ACTOR") "ACTOR" WHERE "ACTOR"."C" > 100 ORDER BY "ACTOR"."C" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// Both copies of the actor_id are selected with the table's
			// alias. A selector of the table's column is either of them: the
			// one that the later projection keeps.
			name:    "unique-table-col-selected-twice-projection-unique-table-selector",
			in:      `@sakila | .actor:p | .p.actor_id:a, .p.actor_id:b, .p.first_name:n | unique | .b, .n | unique | .p.actor_id, .n | order_by(.p.actor_id-) | .[0:3]`,
			wantSQL: `SELECT "p"."b" AS "actor_id", "n" FROM (SELECT DISTINCT "b", "n" FROM (SELECT DISTINCT "p"."actor_id" AS "a", "p"."actor_id" AS "b", "p"."first_name" AS "n" FROM "actor" AS "p") "p") "p" ORDER BY "p"."b" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `p`.`b` AS `actor_id`, `n` FROM (SELECT DISTINCT `b`, `n` FROM (SELECT DISTINCT `p`.`actor_id` AS `a`, `p`.`actor_id` AS `b`, `p`.`first_name` AS `n` FROM `actor` AS `p`) `p`) `p` ORDER BY `p`.`b` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `p`.`b` AS `actor_id`, `n` FROM (SELECT DISTINCT `b`, `n` FROM (SELECT DISTINCT `p`.`actor_id` AS `a`, `p`.`actor_id` AS `b`, `p`.`first_name` AS `n` FROM `actor` AS `p`) `p`) `p` ORDER BY `p`.`b` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "p"."b" AS "actor_id", "n" FROM (SELECT DISTINCT "b", "n" FROM (SELECT DISTINCT "p"."actor_id" AS "a", "p"."actor_id" AS "b", "p"."first_name" AS "n" FROM "actor" AS "p") "p") "p" ORDER BY "p"."b" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "P"."B" AS "ACTOR_ID", "N" FROM (SELECT DISTINCT "B", "N" FROM (SELECT DISTINCT "P"."ACTOR_ID" AS "A", "P"."ACTOR_ID" AS "B", "P"."FIRST_NAME" AS "N" FROM "ACTOR" "P") "P") "P" ORDER BY "P"."B" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// As above, where the selector directly follows the unique: it's
			// the first copy.
			name:    "unique-table-col-selected-twice-table-selector",
			in:      `@sakila | .actor:p | .p.actor_id:a, .p.actor_id:b, .p.first_name:n | unique | .p.actor_id, .n | order_by(.p.actor_id-) | .[0:3]`,
			wantSQL: `SELECT "p"."a" AS "actor_id", "n" FROM (SELECT DISTINCT "p"."actor_id" AS "a", "p"."actor_id" AS "b", "p"."first_name" AS "n" FROM "actor" AS "p") "p" ORDER BY "p"."a" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `p`.`a` AS `actor_id`, `n` FROM (SELECT DISTINCT `p`.`actor_id` AS `a`, `p`.`actor_id` AS `b`, `p`.`first_name` AS `n` FROM `actor` AS `p`) `p` ORDER BY `p`.`a` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `p`.`a` AS `actor_id`, `n` FROM (SELECT DISTINCT `p`.`actor_id` AS `a`, `p`.`actor_id` AS `b`, `p`.`first_name` AS `n` FROM `actor` AS `p`) `p` ORDER BY `p`.`a` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "p"."a" AS "actor_id", "n" FROM (SELECT DISTINCT "p"."actor_id" AS "a", "p"."actor_id" AS "b", "p"."first_name" AS "n" FROM "actor" AS "p") "p" ORDER BY "p"."a" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "P"."A" AS "ACTOR_ID", "N" FROM (SELECT DISTINCT "P"."ACTOR_ID" AS "A", "P"."ACTOR_ID" AS "B", "P"."FIRST_NAME" AS "N" FROM "ACTOR" "P") "P" ORDER BY "P"."A" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// As above, for a join's projection.
			name:    "join-table-col-selected-twice-unique-projection-unique-table-selector",
			in:      `@sakila | .actor:p | join(.film_actor:fa, .p.actor_id == .fa.actor_id) | .p.actor_id:a, .p.actor_id:b, .fa.film_id | unique | .b, .film_id | unique | .p.actor_id | unique | order_by(.p.actor_id) | .[0:3]`,
			wantSQL: `SELECT DISTINCT "p"."b" AS "actor_id" FROM (SELECT DISTINCT "b", "film_id" FROM (SELECT DISTINCT "p"."actor_id" AS "a", "p"."actor_id" AS "b", "fa"."film_id" AS "film_id" FROM "actor" AS "p" INNER JOIN "film_actor" AS "fa" ON "p"."actor_id" = "fa"."actor_id") "p") "p" ORDER BY "p"."b" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.Databricks: "SELECT DISTINCT `p`.`b` AS `actor_id` FROM (SELECT DISTINCT `b`, `film_id` FROM (SELECT DISTINCT `p`.`actor_id` AS `a`, `p`.`actor_id` AS `b`, `fa`.`film_id` AS `film_id` FROM `actor` AS `p` INNER JOIN `film_actor` AS `fa` ON `p`.`actor_id` = `fa`.`actor_id`) `p`) `p` ORDER BY 1 LIMIT 3 OFFSET 0",
				drivertype.MySQL:      "SELECT DISTINCT `p`.`b` AS `actor_id` FROM (SELECT DISTINCT `b`, `film_id` FROM (SELECT DISTINCT `p`.`actor_id` AS `a`, `p`.`actor_id` AS `b`, `fa`.`film_id` AS `film_id` FROM `actor` AS `p` INNER JOIN `film_actor` AS `fa` ON `p`.`actor_id` = `fa`.`actor_id`) `p`) `p` ORDER BY `p`.`b` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT DISTINCT `p`.`b` AS `actor_id` FROM (SELECT DISTINCT `b`, `film_id` FROM (SELECT DISTINCT `p`.`actor_id` AS `a`, `p`.`actor_id` AS `b`, `fa`.`film_id` AS `film_id` FROM `actor` AS `p` INNER JOIN `film_actor` AS `fa` ON `p`.`actor_id` = `fa`.`actor_id`) `p`) `p` ORDER BY `p`.`b` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT DISTINCT "p"."b" AS "actor_id" FROM (SELECT DISTINCT "b", "film_id" FROM (SELECT DISTINCT "p"."actor_id" AS "a", "p"."actor_id" AS "b", "fa"."film_id" AS "film_id" FROM "actor" AS "p" INNER JOIN "film_actor" AS "fa" ON "p"."actor_id" = "fa"."actor_id") "p") "p" ORDER BY "p"."b" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT DISTINCT "P"."B" AS "ACTOR_ID" FROM (SELECT DISTINCT "B", "FILM_ID" FROM (SELECT DISTINCT "P"."ACTOR_ID" AS "A", "P"."ACTOR_ID" AS "B", "FA"."FILM_ID" AS "FILM_ID" FROM "ACTOR" "P" INNER JOIN "FILM_ACTOR" "FA" ON "P"."ACTOR_ID" = "FA"."ACTOR_ID") "P") "P" ORDER BY "P"."B" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "2"), assertSinkCellString(2, 0, "3"),
			},
		},
		{
			// The subquery holds the IDs as first_name, and the first names
			// as x. The first projection's first_name is the table's, and the
			// order_by sorts on that. The second projection selects it again,
			// the same way, but can't take the first one's place: an order_by
			// that's written before a projection sorts on a column that the
			// projection reads, which would be the subquery's first_name. So
			// it reads the order_by's SELECT as a subquery.
			// ClickHouse resolves the first SELECT's first_name to its alias,
			// the IDs: see #1635.
			name: "unique-renamed-table-col-order-by-col-projection-of-table-col-range",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-, .actor_id) | .actor.first_name, .actor.actor_id | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantSQL: `SELECT "actor"."first_name", "actor"."actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor") "actor" ORDER BY "actor"."first_name" DESC, "actor"."actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:  "SELECT `actor`.`first_name`, `actor`.`actor_id` FROM (SELECT `actor`.`x` AS `first_name`, `actor`.`first_name` AS `actor_id` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `first_name` AS `x` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`first_name` DESC, `actor`.`actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:  `SELECT "actor"."first_name", "actor"."actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor") "actor" ORDER BY "actor"."first_name" DESC, "actor"."actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle: `SELECT "ACTOR"."FIRST_NAME", "ACTOR"."ACTOR_ID" FROM (SELECT "ACTOR"."X" AS "FIRST_NAME", "ACTOR"."FIRST_NAME" AS "ACTOR_ID" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "FIRST_NAME" AS "X" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR"."FIRST_NAME" DESC, "ACTOR"."ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellString(0, 1, "11"),
				assertSinkCellValue(1, 0, "WOODY"), assertSinkCellString(1, 1, "28"),
				assertSinkCellValue(2, 0, "WOODY"), assertSinkCellString(2, 1, "82"),
			},
		},
		{
			// As above, for an aggregate projection whose group_by is written
			// before it.
			name: "unique-renamed-table-col-order-by-col-group-by-aggregate-of-table-col-range",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-, .actor_id) | group_by(.actor.first_name, .actor.actor_id) | .actor.first_name, .actor.actor_id, count:n | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantSQL: `SELECT "actor"."first_name", "actor"."actor_id", count(*) AS "n" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor") "actor" GROUP BY "actor"."first_name", "actor"."actor_id" ORDER BY "actor"."first_name" DESC, "actor"."actor_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:  "SELECT `actor`.`first_name`, `actor`.`actor_id`, count(*) AS `n` FROM (SELECT `actor`.`x` AS `first_name`, `actor`.`first_name` AS `actor_id` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `first_name` AS `x` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`first_name`, `actor`.`actor_id` ORDER BY `actor`.`first_name` DESC, `actor`.`actor_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:  `SELECT "actor"."first_name", "actor"."actor_id", count(*) AS "n" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor") "actor" GROUP BY "actor"."first_name", "actor"."actor_id" ORDER BY "actor"."first_name" DESC, "actor"."actor_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle: `SELECT "ACTOR"."FIRST_NAME", "ACTOR"."ACTOR_ID", count(*) AS "N" FROM (SELECT "ACTOR"."X" AS "FIRST_NAME", "ACTOR"."FIRST_NAME" AS "ACTOR_ID" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "FIRST_NAME" AS "X" FROM "ACTOR") "ACTOR") "ACTOR" GROUP BY "ACTOR"."FIRST_NAME", "ACTOR"."ACTOR_ID" ORDER BY "ACTOR"."FIRST_NAME" DESC, "ACTOR"."ACTOR_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellString(0, 1, "11"), assertSinkCellString(0, 2, "1"),
				assertSinkCellValue(1, 0, "WOODY"), assertSinkCellString(1, 1, "28"),
				assertSinkCellValue(2, 0, "WOODY"), assertSinkCellString(2, 1, "82"),
			},
		},
		{
			// As above, for an alias: the first projection gives x to the
			// first names, and the subquery has an x too, the IDs. The second
			// projection reads the order_by's SELECT as a subquery, so the
			// order_by can't name its alias w.
			name:            "unique-alias-of-input-name-order-by-alias-and-later-alias-projection",
			in:              `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .y:x, .l | order_by(.x-, .w) | .y:x, .l:w | .[0:3]`,
			wantErrContains: "column {.w} isn't selected by the subquery",
		},
		{
			// The subquery has a column amount, and the join's projection gives
			// that name to the customer's first name: the order_by's amount could
			// be either.
			name:            "unique-join-alias-of-table-col-name-order-by-alias-same-projection-range",
			in:              `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer, .customer_id) | .payment.amount:x, .customer.first_name:amount | order_by(.amount-) | .payment.amount:x, .customer.first_name:amount | .[0:3]`,
			wantErrContains: "column {.amount} is ambiguous, in a join after unique or a row range",
		},
		{
			// The subquery has a column amount, and the join's projection gives
			// that name to the customer's first name: the order_by's amount could
			// be either. Its group_by, which is written before a second
			// projection, doesn't change that.
			name:            "unique-join-alias-of-table-col-name-order-by-alias-group-by-table-col-aggregate-range",
			in:              `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer, .customer_id) | .payment.amount:x, .customer.first_name:amount | order_by(.amount-) | group_by(.payment.amount, .customer.first_name) | .customer.first_name:amount, count:n | .[0:3]`,
			wantErrContains: "column {.amount} is ambiguous, in a join after unique or a row range",
		},
		{
			// The join's projection gives the name first_name to the payment's ID,
			// and selects the customer table's first_name with its table: the
			// order_by's first_name could be either, though the subquery has no
			// such column.
			name:            "unique-join-alias-of-joined-col-name-order-by-alias-same-projection-range",
			in:              `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | .customer.first_name:x, .payment.payment_id:first_name | order_by(.first_name-) | .customer.first_name:x, .payment.payment_id:first_name | .[0:3]`,
			wantErrContains: "column {.first_name} is ambiguous, in a join after unique or a row range",
		},
		{
			// As above, where only the group_by before an aggregate projection
			// selects the joined table's first_name with its table.
			name:            "unique-join-alias-of-joined-col-name-order-by-alias-group-by-table-col-aggregate-range",
			in:              `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | .customer.first_name:x, .payment.payment_id:first_name | order_by(.first_name-) | group_by(.customer.first_name, .payment.payment_id) | .payment.payment_id:first_name, count:n | .[0:3]`,
			wantErrContains: "column {.first_name} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection after the row range reads first_name and
			// actor_id, which the projection before the range selects with
			// their table: the table's first_name, which the subquery holds
			// as x, and not the subquery's first_name, the IDs. So it reads
			// the range's SELECT as a subquery.
			// ClickHouse resolves the first SELECT's first_name to its alias:
			// see #1635.
			name: "unique-renamed-table-col-order-by-range-projection-of-cols",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.actor.first_name-, .actor.actor_id) | .[0:3] | .first_name, .actor_id`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantSQL: `SELECT "first_name", "actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor" ORDER BY "actor"."x" DESC, "actor"."first_name" LIMIT 3 OFFSET 0) "actor" ORDER BY "actor"."first_name" DESC, "actor"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:  "SELECT `first_name`, `actor_id` FROM (SELECT /*+ NO_MERGE(`actor`) */ `actor`.`x` AS `first_name`, `actor`.`first_name` AS `actor_id` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `first_name` AS `x` FROM `actor`) `actor` ORDER BY `actor`.`x` DESC, `actor`.`first_name` LIMIT 3 OFFSET 0) `actor` ORDER BY `actor`.`first_name` DESC, `actor`.`actor_id`",
				drivertype.MSSQL:  `SELECT "first_name", "actor_id" FROM (SELECT "actor"."x" AS "first_name", "actor"."first_name" AS "actor_id" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor" ORDER BY "actor"."x" DESC, "actor"."first_name" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "actor" ORDER BY "actor"."first_name" DESC, "actor"."actor_id"`,
				drivertype.Oracle: `SELECT "FIRST_NAME", "ACTOR_ID" FROM (SELECT "ACTOR"."X" AS "FIRST_NAME", "ACTOR"."FIRST_NAME" AS "ACTOR_ID" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "FIRST_NAME" AS "X" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."X" DESC, "ACTOR"."FIRST_NAME" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "ACTOR" ORDER BY "ACTOR"."FIRST_NAME" DESC, "ACTOR"."ACTOR_ID"`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellString(0, 1, "11"),
				assertSinkCellValue(1, 0, "WOODY"), assertSinkCellString(1, 1, "28"),
				assertSinkCellValue(2, 0, "WOODY"), assertSinkCellString(2, 1, "82"),
			},
		},
		{
			// As above, where the later projection names the column with its
			// table, as the first one does: the two share the range's SELECT.
			name: "unique-renamed-table-col-order-by-range-projection-of-table-col",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.actor.first_name-, .actor.actor_id) | .[0:3] | .actor.first_name`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantSQL: `SELECT "actor"."x" AS "first_name" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor" ORDER BY "actor"."x" DESC, "actor"."first_name" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:  "SELECT /*+ NO_MERGE(`actor`) */ `actor`.`x` AS `first_name` FROM (SELECT DISTINCT `actor_id` AS `first_name`, `first_name` AS `x` FROM `actor`) `actor` ORDER BY `actor`.`x` DESC, `actor`.`first_name` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:  `SELECT "actor"."x" AS "first_name" FROM (SELECT DISTINCT "actor_id" AS "first_name", "first_name" AS "x" FROM "actor") "actor" ORDER BY "actor"."x" DESC, "actor"."first_name" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle: `SELECT "ACTOR"."X" AS "FIRST_NAME" FROM (SELECT DISTINCT "ACTOR_ID" AS "FIRST_NAME", "FIRST_NAME" AS "X" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."X" DESC, "ACTOR"."FIRST_NAME" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"), assertSinkCellValue(1, 0, "WOODY"), assertSinkCellValue(2, 0, "WOODY"),
			},
		},
		{
			// The join's table has the name of the subquery's left table. The join
			// selects no columns before its unique.
			name:            "unique-self-join-unique-table-selector",
			in:              `@sakila | .actor | .actor_id, .last_name:first_name | unique | join(.actor, .actor_id) | unique | .actor.first_name | unique | order_by(.actor.first_name-) | .[0:3]`,
			wantErrContains: "a join after unique or a row range selects no columns before {unique}",
		},
		{
			// A group_by that's written after its aggregate projection reads
			// the rows' columns too. The projection before the order_by
			// selects a constant as c, where the subquery's c holds the
			// customers' IDs: the aggregate projection and its group_by read
			// the order_by's SELECT as a subquery, and so group by the
			// constant. Sharing that SELECT, they grouped by the IDs.
			name:    "unique-alias-order-by-aggregate-keeps-alias-group-by-other-alias",
			in:      `@sakila | .payment | .payment_id:id, .staff_id:s, .customer_id:c | unique | .s:z, 1:c | order_by(.z-) | .s:z, count:n | group_by(.z, .c)`,
			wantSQL: `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "s" AS "z", 1 AS "c" FROM (SELECT DISTINCT "payment_id" AS "id", "staff_id" AS "s", "customer_id" AS "c" FROM "payment") "payment") "payment" GROUP BY "payment"."z", "payment"."c" ORDER BY "payment"."z" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `s` AS `z`, 1 AS `c` FROM (SELECT DISTINCT `payment_id` AS `id`, `staff_id` AS `s`, `customer_id` AS `c` FROM `payment`) `payment`) `payment` GROUP BY `payment`.`z`, `payment`.`c` ORDER BY `payment`.`z` DESC",
				drivertype.ClickHouse: "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `s` AS `z`, 1 AS `c` FROM (SELECT DISTINCT `payment_id` AS `id`, `staff_id` AS `s`, `customer_id` AS `c` FROM `payment`) `payment`) `payment` GROUP BY `payment`.`z`, `payment`.`c` ORDER BY `payment`.`z` DESC",
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			// As above, for a having after the aggregate projection.
			name:    "unique-alias-order-by-aggregate-keeps-alias-having-other-alias",
			in:      `@sakila | .payment | .payment_id:id, .staff_id:s, .customer_id:c | unique | .s:z, 1:c | order_by(.z-) | .s:z, count:n | group_by(.z) | having(max(.c) == 1)`,
			wantSQL: `SELECT "z" AS "z", count(*) AS "n" FROM (SELECT "s" AS "z", 1 AS "c" FROM (SELECT DISTINCT "payment_id" AS "id", "staff_id" AS "s", "customer_id" AS "c" FROM "payment") "payment") "payment" GROUP BY "payment"."z" HAVING max("payment"."c") = 1 ORDER BY "payment"."z" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `s` AS `z`, 1 AS `c` FROM (SELECT DISTINCT `payment_id` AS `id`, `staff_id` AS `s`, `customer_id` AS `c` FROM `payment`) `payment`) `payment` GROUP BY `payment`.`z` HAVING max(`payment`.`c`) = 1 ORDER BY `payment`.`z` DESC",
				drivertype.ClickHouse: "SELECT `z` AS `z`, count(*) AS `n` FROM (SELECT `s` AS `z`, 1 AS `c` FROM (SELECT DISTINCT `payment_id` AS `id`, `staff_id` AS `s`, `customer_id` AS `c` FROM `payment`) `payment`) `payment` GROUP BY `payment`.`z` HAVING max(`payment`.`c`) = 1 ORDER BY `payment`.`z` DESC",
			},
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "8057"),
			},
		},
		{
			// The subquery's columns k and K differ only in case, so it
			// renders K, the first names, as K_1. The projection before the
			// order_by gives that name to the IDs. A later projection that
			// selects the alias again doesn't replace that projection: the
			// order_by, then written before its projection, would sort on
			// the subquery's K_1.
			name:    "unique-alias-of-renamed-input-name-order-by-alias-projection-keeps-alias",
			in:      `@sakila | .actor | .actor_id:x, .actor_id:k, .first_name:K, .last_name:l | unique | .x:K_1, .l | order_by(.K_1-, .l) | .x:K_1, .l | .[0:3]`,
			wantSQL: `SELECT "K_1" AS "K_1", "l" FROM (SELECT "x" AS "K_1", "l" FROM (SELECT DISTINCT "actor_id" AS "x", "actor_id" AS "k", "first_name" AS "K_1", "last_name" AS "l" FROM "actor") "actor") "actor" ORDER BY "actor"."K_1" DESC, "actor"."l" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `K_1` AS `K_1`, `l` FROM (SELECT `x` AS `K_1`, `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `actor_id` AS `k`, `first_name` AS `K_1`, `last_name` AS `l` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`K_1` DESC, `actor`.`l` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `K_1` AS `K_1`, `l` FROM (SELECT `x` AS `K_1`, `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `actor_id` AS `k`, `first_name` AS `K_1`, `last_name` AS `l` FROM `actor`) `actor`) `actor` ORDER BY `actor`.`K_1` DESC, `actor`.`l` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "K_1" AS "K_1", "l" FROM (SELECT "x" AS "K_1", "l" FROM (SELECT DISTINCT "actor_id" AS "x", "actor_id" AS "k", "first_name" AS "K_1", "last_name" AS "l" FROM "actor") "actor") "actor" ORDER BY "actor"."K_1" DESC, "actor"."l" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "K_1" AS "K_1", "L" FROM (SELECT "X" AS "K_1", "L" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "ACTOR_ID" AS "K", "FIRST_NAME" AS "K_1", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" ORDER BY "ACTOR"."K_1" DESC, "ACTOR"."L" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "TEMPLE"),
				assertSinkCellString(1, 0, "199"), assertSinkCellValue(1, 1, "FAWCETT"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "KEITEL"),
			},
		},
		{
			// The range's projection selects two columns named customer_id.
			// A query that reads its SELECT as a subquery reads the second,
			// the customer's, as customer_id_1. The projection after the
			// range doesn't replace the range's projection: it would read
			// the customer_id_1 of the subquery that the join reads, the
			// payment IDs.
			name:    "unique-join-cols-of-one-name-order-by-range-projection-of-renamed-col",
			in:      `@sakila | .payment | .payment_id, .staff_id, .customer_id, .payment_id:customer_id_1 | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | order_by(.payment.payment_id-) | .[0:3] | .customer_id_1`,
			wantSQL: `SELECT "customer_id_1" FROM (SELECT "payment"."customer_id" AS "customer_id", "customer"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM (SELECT DISTINCT "payment_id", "staff_id", "customer_id", "payment_id" AS "customer_id_1" FROM "payment") "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "payment"."payment_id" DESC LIMIT 3 OFFSET 0) "payment" ORDER BY "payment"."payment_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer_id_1` FROM (SELECT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id`, `payment_id` AS `customer_id_1` FROM `payment`) `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `payment`.`payment_id` DESC LIMIT 3 OFFSET 0) `payment` ORDER BY `payment`.`payment_id` DESC",
				drivertype.ClickHouse: "SELECT `customer_id_1` FROM (SELECT `payment`.`customer_id` AS `customer_id`, `customer`.`customer_id` AS `customer_id_1`, `payment`.`payment_id` AS `payment_id` FROM (SELECT DISTINCT `payment_id`, `staff_id`, `customer_id`, `payment_id` AS `customer_id_1` FROM `payment`) `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` ORDER BY `payment`.`payment_id` DESC LIMIT 3 OFFSET 0) `payment` ORDER BY `payment`.`payment_id` DESC",
				drivertype.MSSQL:      `SELECT "customer_id_1" FROM (SELECT "payment"."customer_id" AS "customer_id", "customer"."customer_id" AS "customer_id_1", "payment"."payment_id" AS "payment_id" FROM (SELECT DISTINCT "payment_id", "staff_id", "customer_id", "payment_id" AS "customer_id_1" FROM "payment") "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" ORDER BY "payment"."payment_id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "payment" ORDER BY "payment"."payment_id" DESC`,
				drivertype.Oracle:     `SELECT "CUSTOMER_ID_1" FROM (SELECT "PAYMENT"."CUSTOMER_ID" AS "CUSTOMER_ID", "CUSTOMER"."CUSTOMER_ID" AS "CUSTOMER_ID_1", "PAYMENT"."PAYMENT_ID" AS "PAYMENT_ID" FROM (SELECT DISTINCT "PAYMENT_ID", "STAFF_ID", "CUSTOMER_ID", "PAYMENT_ID" AS "CUSTOMER_ID_1" FROM "PAYMENT") "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID" ORDER BY "PAYMENT"."PAYMENT_ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "PAYMENT" ORDER BY "PAYMENT"."PAYMENT_ID" DESC`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(1, 0, "2"), assertSinkCellString(2, 0, "2"),
			},
		},
		{
			// A projection after a row range reads the range's result, which
			// doesn't have a column that the range's projection didn't
			// select.
			name:            "project-order-by-range-projection-of-dropped-col",
			in:              `@sakila | .actor | .actor_id | order_by(.actor_id) | .[0:3] | .last_name`,
			wantErrContains: "column {.last_name} isn't selected by the subquery",
		},
		{
			// An alias that's the name of the table's column that it
			// selects, where the subquery holds that column under its own
			// name, gives the name no other meaning. So the later projection
			// replaces the earlier one, and shares its SELECT with the
			// order_by, which sorts on its alias fn too.
			name:    "unique-table-col-self-alias-order-by-alias-and-later-alias-projection",
			in:      `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:actor_id, .first_name | order_by(.actor_id-, .fn) | .actor.actor_id:actor_id, .first_name:fn | .[0:3]`,
			wantSQL: `SELECT "actor"."actor_id" AS "actor_id", "first_name" AS "fn" FROM (SELECT DISTINCT "actor_id", "first_name" FROM "actor") "actor" ORDER BY "actor"."actor_id" DESC, "fn" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor`.`actor_id` AS `actor_id`, `first_name` AS `fn` FROM (SELECT DISTINCT `actor_id`, `first_name` FROM `actor`) `actor` ORDER BY `actor`.`actor_id` DESC, `fn` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`actor_id` AS `actor_id`, `first_name` AS `fn` FROM (SELECT DISTINCT `actor_id`, `first_name` FROM `actor`) `actor` ORDER BY `actor`.`actor_id` DESC, `fn` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor"."actor_id" AS "actor_id", "first_name" AS "fn" FROM (SELECT DISTINCT "actor_id", "first_name" FROM "actor") "actor" ORDER BY "actor"."actor_id" DESC, "fn" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR"."ACTOR_ID" AS "ACTOR_ID", "FIRST_NAME" AS "FN" FROM (SELECT DISTINCT "ACTOR_ID", "FIRST_NAME" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."ACTOR_ID" DESC, "FN" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellValue(1, 1, "JULIA"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "MARY"),
			},
		},
		{
			// As above, where the subquery holds the table's first names as
			// x, and the IDs as first_name. The alias first_name is the
			// table's first names, so the later projection doesn't replace
			// the earlier one: the order_by would sort on the subquery's
			// first_name. Its w, which only the later projection defines, is
			// then an error.
			name:            "unique-renamed-table-col-self-alias-order-by-alias-and-later-alias-projection",
			in:              `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name:first_name, .actor.actor_id | order_by(.first_name-, .w) | .actor.first_name:first_name, .actor.actor_id:w | .[0:3]`,
			wantErrContains: "column {.w} isn't selected by the subquery",
		},
		{
			// An order_by that isn't rendered, since a later unique drops
			// its ordering, names a table that the query doesn't read. The
			// subquery selects every column of its table, so its columns
			// aren't known, but its tables are.
			name:            "unique-all-cols-order-by-unknown-table-projection-unique",
			in:              `@sakila | .actor | unique | .actor_id:z, .first_name | order_by(.z, .bogus.first_name) | .first_name | unique`,
			wantErrContains: "column {.bogus.first_name} isn't selected by the subquery",
		},
		{
			// The order_by sorts on z, the first names, which the projection
			// before it defines. The later projection selects z the same way,
			// and a group_by follows it, which names l: the first projection's
			// l, the first names too, and not the subquery's, the last names.
			// The later projection reads the order_by's SELECT as a subquery,
			// so the group_by's l is that SELECT's column.
			name:    "unique-alias-order-by-alias-projection-keeps-alias-group-by-other-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .y:z, .y:l | order_by(.z-) | .y:z | group_by(.z, .l) | .[0:3]`,
			wantSQL: `SELECT "z" AS "z" FROM (SELECT "y" AS "z", "y" AS "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z", "actor"."l" ORDER BY "actor"."z" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `z` AS `z` FROM (SELECT `y` AS `z`, `y` AS `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z`, `actor`.`l` ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `z` AS `z` FROM (SELECT `y` AS `z`, `y` AS `l` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor`) `actor` GROUP BY `actor`.`z`, `actor`.`l` ORDER BY `actor`.`z` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "z" AS "z" FROM (SELECT "y" AS "z", "y" AS "l" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor") "actor" GROUP BY "actor"."z", "actor"."l" ORDER BY "actor"."z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "Z" AS "Z" FROM (SELECT "Y" AS "Z", "Y" AS "L" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR") "ACTOR" GROUP BY "ACTOR"."Z", "ACTOR"."L" ORDER BY "ACTOR"."Z" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"),
				assertSinkCellValue(1, 0, "WOODY"),
				assertSinkCellValue(2, 0, "WILLIAM"),
			},
		},
		{
			// As above, with the group_by written before the projection.
			name:         "unique-alias-order-by-alias-group-by-other-alias-projection-keeps-alias",
			in:           `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .y:z, .y:l | order_by(.z-) | group_by(.z, .l) | .y:z | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "ZERO"),
				assertSinkCellValue(1, 0, "WOODY"),
				assertSinkCellValue(2, 0, "WILLIAM"),
			},
		},
		{
			// As above, where the group_by names the table's first_name,
			// which the order_by's SELECT doesn't select: its first_name is
			// the last names.
			name:            "unique-alias-order-by-alias-projection-keeps-alias-group-by-table-col",
			in:              `@sakila | .actor | .actor.actor_id:x, .actor.first_name:y, .actor.last_name:l | unique | .l:first_name, .x | order_by(.first_name-) | .l:first_name | group_by(.l, .actor.first_name) | .[0:3]`,
			wantErrContains: "column {.actor.first_name} isn't selected by the subquery",
		},
		{
			// The order_by sorts on actor_id, which the projection before it
			// selects with its table, from a subquery that holds that column
			// as a. Only that projection gives the name its meaning, so the
			// later projection reads the order_by's SELECT as a subquery,
			// which doesn't select n.
			name:            "unique-renamed-table-col-order-by-col-projection-of-dropped-col",
			in:              `@sakila | .actor | .actor_id:a, .first_name:n | unique | .a, .actor.actor_id | order_by(.actor_id-) | .actor.actor_id, .n | .[0:5]`,
			wantErrContains: "column {.n} isn't selected by the subquery",
		},
		{
			// The later projection gives the sort column x its own name,
			// which shadows nothing. It takes the first projection's place,
			// as it does without the alias, and reads y, which the first one
			// drops.
			name:    "unique-projection-order-by-col-projection-self-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .l, .x | order_by(.x-) | .x:x, .y | .[0:3]`,
			wantSQL: `SELECT "x" AS "x", "y" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor" ORDER BY "actor"."x" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `x` AS `x`, `y` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor` ORDER BY `actor`.`x` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`x` AS `x`, `y` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor` ORDER BY `actor`.`x` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x" AS "x", "y" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor" ORDER BY "actor"."x" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X" AS "X", "Y" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR" ORDER BY "ACTOR"."X" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellValue(1, 1, "JULIA"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "MARY"),
			},
		},
		{
			// As above, for an aggregate projection whose group_by is written
			// before it.
			name:    "unique-projection-order-by-col-group-by-aggregate-self-alias",
			in:      `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .l, .x | order_by(.x-, .y) | group_by(.x, .y) | .x:x, .y, count:n | .[0:3]`,
			wantSQL: `SELECT "x" AS "x", "y", count(*) AS "n" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor" GROUP BY "actor"."x", "actor"."y" ORDER BY "actor"."x" DESC, "actor"."y" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `x` AS `x`, `y`, count(*) AS `n` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor` GROUP BY `actor`.`x`, `actor`.`y` ORDER BY `actor`.`x` DESC, `actor`.`y` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor`.`x` AS `x`, `y`, count(*) AS `n` FROM (SELECT DISTINCT `actor_id` AS `x`, `first_name` AS `y`, `last_name` AS `l` FROM `actor`) `actor` GROUP BY `actor`.`x`, `actor`.`y` ORDER BY `actor`.`x` DESC, `actor`.`y` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "x" AS "x", "y", count(*) AS "n" FROM (SELECT DISTINCT "actor_id" AS "x", "first_name" AS "y", "last_name" AS "l" FROM "actor") "actor" GROUP BY "actor"."x", "actor"."y" ORDER BY "actor"."x" DESC, "actor"."y" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "X" AS "X", "Y", count(*) AS "N" FROM (SELECT DISTINCT "ACTOR_ID" AS "X", "FIRST_NAME" AS "Y", "LAST_NAME" AS "L" FROM "ACTOR") "ACTOR" GROUP BY "ACTOR"."X", "ACTOR"."Y" ORDER BY "ACTOR"."X" DESC, "ACTOR"."Y" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"), assertSinkCellString(0, 2, "1"),
				assertSinkCellString(1, 0, "199"), assertSinkCellValue(1, 1, "JULIA"), assertSinkCellString(1, 2, "1"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "MARY"), assertSinkCellString(2, 2, "1"),
			},
		},
		{
			// As above, for a column that the later projection selects with
			// its table: the subquery holds the table's actor_id under that
			// name.
			name:         "unique-projection-order-by-col-projection-table-col-self-alias",
			in:           `@sakila | .actor | .actor_id, .first_name, .last_name | unique | .last_name, .actor_id | order_by(.actor_id-) | .actor.actor_id:actor_id, .first_name | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "THORA"),
				assertSinkCellString(1, 0, "199"), assertSinkCellValue(1, 1, "JULIA"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "MARY"),
			},
		},
		{
			// Two projections after a row range, with nothing between them:
			// the second replaces the first, as it always has. No projection
			// precedes the range, so its rows have every column.
			name:         "order-by-range-projection-projection",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | .actor_id | .last_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "GUINESS"), assertSinkCellValue(1, 0, "WAHLBERG"), assertSinkCellValue(2, 0, "CHASE"),
			},
		},
		{
			// As above, where the first of the two has an alias, which the
			// second doesn't read.
			name:         "order-by-range-alias-projection-projection",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | .actor_id:id | .last_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "GUINESS"), assertSinkCellValue(1, 0, "WAHLBERG"), assertSinkCellValue(2, 0, "CHASE"),
			},
		},
		{
			// As above, where the second reads the first one's alias: it
			// reads the first one's SELECT as a subquery.
			name:         "order-by-range-alias-projection-projection-of-alias",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | .actor_id:id | .id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "2"), assertSinkCellString(2, 0, "3"),
			},
		},
		{
			// A projection precedes the row range, so the range's rows have
			// its columns: each projection after the range reads those, and
			// the last one replaces the one before it.
			name:         "projection-order-by-range-projection-projection",
			in:           `@sakila | .actor | .actor_id, .first_name | order_by(.actor_id) | .[0:3] | .actor_id | .first_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "PENELOPE"), assertSinkCellValue(1, 0, "NICK"), assertSinkCellValue(2, 0, "ED"),
			},
		},
		{
			// As above, for a column that the projection before the range
			// doesn't select.
			name:            "projection-order-by-range-projection-projection-of-dropped-col",
			in:              `@sakila | .actor | .actor_id | order_by(.actor_id) | .[0:3] | .actor_id | .last_name`,
			wantErrContains: "column {.last_name} isn't selected by the subquery",
		},
		{
			// The projection before the row range aggregates, and its having
			// names the aggregate's alias. A projection after the range
			// doesn't replace that one, whose having would lose its column:
			// it reads the range's SELECT as a subquery. Postgres and SQL
			// Server don't allow an alias in HAVING.
			name:                   "aggregate-having-order-by-range-projection-of-key",
			in:                     `@sakila | .payment | .customer_id, count:n | group_by(.customer_id) | having(.n > 40) | order_by(.customer_id) | .[0:3] | .customer_id`,
			minDBVersion:           groupAliasMinVersion,
			wantErrBelowMinVersion: aliasError("HAVING", "N"),
			override: driverMap{
				drivertype.Oracle: `SELECT "CUSTOMER_ID" FROM (SELECT "CUSTOMER_ID", count(*) AS "N" FROM "PAYMENT" GROUP BY "CUSTOMER_ID" HAVING "N" > 40 ORDER BY "CUSTOMER_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "PAYMENT" ORDER BY "PAYMENT"."CUSTOMER_ID"`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.MySQL,
				drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "75"), assertSinkCellString(1, 0, "144"), assertSinkCellString(2, 0, "148"),
			},
		},
		{
			// The order_by follows a projection that selects the customer table's
			// customer_id, and the subquery has a customer_id too: the name
			// could be either, for the order_by, and for the group_by after it.
			name:            "unique-join-projection-order-by-group-by-aggregate",
			in:              `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id) | group_by(.customer_id) | count:n | .[0:3]`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The order_by sorts on k, which only the projection before it
			// defines, so the projection after the join doesn't take that
			// one's place. The join then reads the order_by's SELECT as a
			// subquery too: in that SELECT, the later projection couldn't
			// select the joined table's columns. The subquery has a
			// first_name of its own, the actor's.
			name:         "unique-alias-order-by-alias-join-projection-of-joined-col",
			in:           `@sakila | .actor | .actor_id, .first_name:n | unique | .actor.actor_id:k, .first_name | order_by(.k-) | join(.customer, .actor.actor_id == .customer.customer_id) | .actor.actor_id:k, .customer.first_name | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "JEANNE"),
				assertSinkCellString(1, 0, "199"), assertSinkCellValue(1, 1, "BETH"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "ELSIE"),
			},
		},
		{
			// As above, where the subquery has no first_name.
			name:         "unique-alias-order-by-alias-join-projection-of-joined-col-only",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | join(.customer, .actor.actor_id == .customer.customer_id) | .actor.actor_id:k, .customer.first_name | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellValue(0, 1, "JEANNE"),
				assertSinkCellString(1, 0, "199"), assertSinkCellValue(1, 1, "BETH"),
				assertSinkCellString(2, 0, "198"), assertSinkCellValue(2, 1, "ELSIE"),
			},
		},
		{
			// As above, for an aggregate of the joined table's column: the
			// last of the customers' first names, and not of the actors',
			// which is ZERO.
			name:         "unique-alias-order-by-alias-join-max-of-joined-col",
			in:           `@sakila | .actor | .actor_id, .first_name:n | unique | .actor.actor_id:k, .first_name | order_by(.k-) | join(.customer, .actor.actor_id == .customer.customer_id) | max(.customer.first_name):m`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, "YVONNE")},
		},
		{
			// The projection before the row range selects staff_id without a
			// table: the subquery's column, the payment's. The customer
			// table, which the range's SELECT joins, has no such column, so
			// its selector doesn't name that result column.
			name:            "unique-join-bare-col-order-by-range-projection-of-joined-table",
			in:              `@sakila | .payment | .payment_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .staff_id, .payment_id | order_by(.payment_id-) | .[0:3] | .customer.staff_id`,
			wantErrContains: "column {.customer.staff_id} isn't selected by the subquery",
		},
		{
			// As above, for a column that the subquery renamed: first_name
			// is the subquery's n, the actor's, and not the customer's.
			name:            "unique-join-bare-renamed-col-order-by-range-projection-of-joined-table",
			in:              `@sakila | .actor | .actor_id, .first_name:n | unique | join(.customer, .actor.actor_id == .customer.customer_id) | .first_name, .actor.actor_id | order_by(.actor.actor_id-) | .[0:3] | .customer.first_name`,
			wantErrContains: "column {.customer.first_name} isn't selected by the subquery",
		},
		{
			// In a join after a unique, a column that the projection selects
			// without a table is the subquery's, which has no email: the joined
			// table's column has to name its table.
			name:            "unique-join-bare-joined-col-order-by-range-projection-of-joined-table",
			in:              `@sakila | .payment | .payment_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .email, .payment_id | order_by(.payment_id-) | .[0:3] | .customer.email`,
			wantErrContains: "column {.email} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The projection before the row range selects the customer
			// table's customer_id, so the range's rows have that column
			// under that name. The subquery holds the payment's customer_id
			// as q, which still answers to its own name: a projection after
			// the range that names customer_id without a table would select
			// that one, if it shared the range's SELECT. It reads the
			// SELECT as a subquery instead, though another projection
			// stands between it and the range. Every payment's staff_id is
			// 1 or 2, and the last payments have the staff_id 2.
			name:         "unique-join-projection-order-by-range-projection-projection-of-bare-col",
			in:           `@sakila | .payment | .payment_id, .staff_id, .customer_id:q | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.payment.payment_id-) | .[0:3] | .payment.payment_id | .payment.payment_id, .customer_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "16049"), assertSinkCellString(0, 1, "2"),
				assertSinkCellString(1, 0, "16048"), assertSinkCellString(1, 1, "2"),
				assertSinkCellString(2, 0, "16047"), assertSinkCellString(2, 1, "2"),
			},
		},
		{
			// An order_by before the projection, on a name that the subquery has,
			// and that the projection selects from the joined table: it could be
			// either column.
			name:            "unique-join-order-by-projection-of-joined-table-col",
			in:              `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | order_by(.customer_id-, .payment.payment_id) | .customer.customer_id, .payment.payment_id | .[0:3]`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// As above, where the order_by precedes the join, and follows a
			// projection of the subquery's columns. The join shares its SELECT, so
			// the name could still be either column.
			name:            "unique-projection-order-by-join-projection-of-joined-table-col",
			in:              `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | .customer_id, .staff_id, .payment_id | order_by(.customer_id-, .payment_id) | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.customer_id, .payment_id | .[0:3]`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection selects customer_id without a table, the subquery's
			// column q, and the customer table's under an alias. The order_by
			// after it names the payment table's, which is the former, and still
			// sorts on it when the same projection follows it.
			name:         "unique-join-bare-and-joined-table-col-order-by-same-projection",
			in:           `@sakila | .payment | .payment_id, .staff_id, .customer_id:q | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .customer_id, .c.customer_id:joined, .payment_id | order_by(.payment.customer_id-, .payment_id) | .customer_id, .c.customer_id:joined, .payment_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "2"), assertSinkCellString(0, 2, "16031"),
				assertSinkCellString(1, 0, "599"), assertSinkCellString(1, 1, "1"), assertSinkCellString(1, 2, "16032"),
				assertSinkCellString(2, 0, "599"), assertSinkCellString(2, 1, "2"), assertSinkCellString(2, 2, "16033"),
			},
		},
		{
			// The order_by sorts on the customer table's store_id, which the
			// projections before and after the row range name. The last
			// projection doesn't name it, so it can't share the range's
			// SELECT: it reads the range's rows as a subquery, which have
			// payment_id, and replaces the projection before it.
			name:         "join-projection-order-by-range-projection-projection-of-other-col",
			in:           `@sakila | .payment | join(.customer, .customer_id) | .customer.store_id, .payment.payment_id | order_by(.store_id, .payment.payment_id) | .[0:3] | .customer.store_id | .payment.payment_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "2"), assertSinkCellString(2, 0, "3"),
			},
		},
		{
			// An aggregate after a projection after the row range reads that
			// projection's rows, which don't have customer_id.
			name:            "unique-join-projection-order-by-range-projection-sum-of-dropped-col",
			in:              `@sakila | .payment | .payment_id, .staff_id, .customer_id:q | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.customer_id, .payment.payment_id | order_by(.payment.payment_id-) | .[0:3] | .payment.payment_id | sum(.customer_id):n`,
			wantErrContains: "column {.customer_id} isn't selected by the subquery",
		},
		{
			// As above, for rownum() after a projection that drops the sort
			// column.
			name:            "unique-join-projection-order-by-range-projection-rownum-of-dropped-col",
			in:              `@sakila | .payment | .payment_id, .staff_id, .customer_id:q | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.customer_id, .payment.payment_id | order_by(.payment.payment_id-) | .[2:5] | .c.customer_id | rownum():rn, .payment_id`,
			wantErrContains: "can't reach {rownum()}",
		},
		{
			// The order_by follows a projection that selects the customer table's
			// customer_id, and the subquery has a customer_id too, the payment's:
			// the order_by's name could be either.
			name:            "unique-join-projection-order-by-projection-of-joined-table-col",
			in:              `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id-, .payment.payment_id) | .customer.customer_id, .payment.payment_id | .[0:3]`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection before the row range selects first_name twice:
			// the customer's as cn, with its table, and then the subquery's
			// own, the actor's, as an, without a table. It selects no column
			// of the staff table, so that table's selector names neither.
			name:            "unique-joins-table-col-and-bare-col-order-by-range-count-of-other-joined-table",
			in:              `@sakila | .actor | .actor_id, .first_name:n | unique | join(.customer:c, .actor.actor_id == .c.customer_id) | left_join(.staff:s, .actor.actor_id == 1000 + .s.staff_id) | .c.first_name:cn, .first_name:an, .actor.actor_id | order_by(.actor.actor_id-) | .[0:3] | count(.s.first_name):n`,
			wantErrContains: "column {.s.first_name} isn't selected by the subquery",
		},
		{
			// The subquery selects the actor's first_name as n, so it has no
			// first_name: the one that the join's projection selects without a
			// table would be the customer's, which has to name its table.
			name:            "unique-join-table-col-and-bare-joined-col-order-by-range-projection-of-joined-table",
			in:              `@sakila | .actor | .actor_id, .actor.first_name:n | unique | join(.customer, .actor.actor_id == .customer.customer_id) | .actor.first_name:an, .first_name:cn, .actor.actor_id | order_by(.actor.actor_id-) | .[0:3] | .actor.actor_id, .customer.first_name`,
			wantErrContains: "column {.first_name} doesn't name its table, in a join after unique or a row range",
		},
		{
			// Two projections after a row range that a projection precedes:
			// the second reads the first one's alias, so it reads the first
			// one's SELECT as a subquery, and doesn't replace it.
			name:         "projection-order-by-range-alias-projection-projection-of-alias",
			in:           `@sakila | .actor | .actor_id, .first_name | order_by(.actor_id) | .[0:3] | .actor_id:id | .id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "2"), assertSinkCellString(2, 0, "3"),
			},
		},
		{
			// The projection before the row range selects the customer
			// table's customer_id as c, and then customer_id without a
			// table: the subquery's column q, the payment's, which the
			// payment table's selector names after the range.
			name:         "unique-join-table-col-alias-and-bare-col-order-by-range-projection-of-subquery-table",
			in:           `@sakila | .payment | .payment_id, .staff_id, .customer_id:q | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id:c, .customer_id, .payment_id | order_by(.payment_id-) | .[0:3] | .payment.customer_id, .c`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "2"),
				assertSinkCellString(1, 0, "599"), assertSinkCellString(1, 1, "2"),
				assertSinkCellString(2, 0, "599"), assertSinkCellString(2, 1, "2"),
			},
		},
		{
			// The order_by's customer_id is a column of the subquery, and the name
			// of a column that the projection selects with its table. That's the
			// same column here, the payment's, which sq doesn't work out: the
			// order_by has to name the table too.
			name:            "unique-join-order-by-projection-of-both-tables-col",
			in:              `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | order_by(.customer_id-, .payment_id) | .customer.customer_id:c, .payment.customer_id, .payment_id | .[0:3]`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection after the join's unique selects staff_id without a
			// table, and a later one names the customer table's, which has no such
			// column. The join selects no columns before its unique.
			name:            "unique-join-unique-bare-col-order-by-range-projection-of-joined-table",
			in:              `@sakila | .payment | .payment_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | unique | .staff_id, .payment_id | order_by(.payment_id-) | .[0:3] | .customer.staff_id`,
			wantErrContains: "a join after unique or a row range selects no columns before {unique}",
		},
		{
			// The second join reads the first, which selects no columns before its
			// unique.
			name:            "unique-join-unique-join-unique-bare-col-order-by-range-projection-of-joined-table",
			in:              `@sakila | .payment | where(.payment_id <= 8) | .payment_id, .staff_id | unique | join(.language:l, .payment.staff_id == .l.language_id) | unique | join(.actor:i, .payment.staff_id == .i.actor_id) | unique | .staff_id, .payment_id | order_by(.payment_id-) | .[0:3] | .i.staff_id`,
			wantErrContains: "a join after unique or a row range selects no columns before {unique}",
		},
		{
			// A unique follows the join, so it applies to the columns of the
			// projection before the order_by, which the join shares a SELECT
			// with: the 200 actors, and not their 5462 film_actor rows. The
			// join doesn't move to the later projection's SELECT.
			name:         "unique-alias-order-by-alias-join-unique-range-projection",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | unique | .[0:3] | .actor.actor_id:k`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// As above, for a count of the unique's rows.
			name:         "unique-alias-order-by-alias-join-unique-count",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | unique | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200")},
		},
		{
			// In a join after a unique, a column without a table is a column of
			// the unique's rows, and a column of the joined table names its
			// table.
			name:         "unique-join-where-joined-table-col-bare-subquery-col-count",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | join(.film_actor, .actor_id) | where(.film_actor.film_id < 3) | .first_name | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "14")},
		},
		{
			// The five customers who paid the most, joined to their names. Both
			// the row range's rows and the customer table have a customer_id:
			// without a table, it's the range's, and so is total.
			name:         "aggregate-range-join-where-bare-subquery-cols",
			in:           `@sakila | .payment | .customer_id, sum(.amount):total | group_by(.customer_id) | order_by(.total-) | .[0:5] | join(.customer:c, .customer_id) | where(.total > 220) | .c.first_name, .customer_id, .total`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "KARL"), assertSinkCellString(0, 1, "526")},
		},
		{
			// An order_by after the join's projection can name its alias, fn,
			// which is no column of the unique's rows.
			name:         "unique-join-alias-order-by-alias-range",
			in:           `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer:c, .customer_id) | .payment_id, .c.first_name:fn | order_by(.fn-, .payment_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkColValue(1, "ZACHARY"), assertSinkCellString(0, 0, "12926"),
				assertSinkCellString(1, 0, "12927"), assertSinkCellString(2, 0, "12928"),
			},
		},
		{
			// A function's arguments read the rows' columns, so t can't be the
			// projection's alias there: it would have to be a column of the
			// unique's rows, which it isn't.
			name:            "unique-join-having-alias-in-function",
			in:              `@sakila | .payment | .customer_id, .amount | unique | join(.customer:c, .customer_id) | .c.store_id:s, sum(.amount):t | group_by(.s) | having(max(.t) > 5)`,
			wantErrContains: "column {.t} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The projection's alias differs from the unique's amount column only
			// in case, which databases such as SQLite ignore: the order_by's
			// amount could be either.
			name:            "unique-join-alias-differs-in-case-order-by",
			in:              `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer:c, .customer_id) | .c.first_name:AMOUNT, .payment_id | order_by(.amount)`,
			wantErrContains: "column {.amount} is ambiguous, in a join after unique or a row range",
		},
		{
			// As above, for an alias of a projection that the next one replaces.
			name:            "unique-join-replaced-alias-order-by",
			in:              `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer:c, .customer_id) | .c.first_name:amount | .payment_id, .amount | order_by(.amount)`,
			wantErrContains: "column {.amount} is ambiguous, in a join after unique or a row range",
		},
		{
			// The unique's rows have a customer_id, and the group_by names the
			// customer table's: the order_by's customer_id could be either,
			// though the projection selects neither.
			name:            "unique-join-group-by-joined-table-col-order-by-bare-name",
			in:              `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | group_by(.c.customer_id) | order_by(.customer_id) | count:n`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The unique's columns aren't known, and rn is the alias of the
			// projection's rownum(): its window sorts on the bare name, which
			// the subquery doesn't have. SQLite and MySQL accept the query;
			// the other databases reject a window that sorts on its own alias.
			name:         "unique-all-cols-join-order-by-rownum-alias",
			in:           `@sakila | .payment | unique | join(.customer:c, .customer_id) | .c.first_name:fn, rownum():rn | order_by(.rn) | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.MySQL},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 1, "1"), assertSinkCellString(1, 1, "2"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// The projection selects the unique's customer_id, and the customer
			// table has a customer_id too. The ORDER BY names the subquery for
			// it, as the SELECT does: SQLite otherwise takes the bare name to be
			// ambiguous.
			name:         "unique-join-projection-bare-col-order-by-range",
			in:           `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | join(.customer:c, .staff_id == .c.customer_id) | .payment_id, .customer_id | order_by(.customer_id-, .payment_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "16031"), assertSinkCellString(0, 1, "599"),
				assertSinkCellString(1, 0, "16032"), assertSinkCellString(2, 0, "16033"),
			},
		},
		{
			// The same, where a later segment reads the row range's SELECT as
			// a subquery.
			name:         "unique-join-projection-bare-col-order-by-range-count",
			in:           `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | join(.customer:c, .staff_id == .c.customer_id) | .payment_id, .customer_id | order_by(.customer_id-, .payment_id) | .[0:3] | sum(.payment_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "48096")},
		},
		{
			// A group_by before the projection can name its alias, as one after
			// it can. The customer table has a store_id too, which the name
			// isn't: a column of the joined table names its table.
			name:         "unique-join-group-by-alias-before-projection",
			in:           `@sakila | .payment | .payment_id, .staff_id | unique | join(.customer:c, .staff_id == .c.customer_id) | group_by(.store_id) | .staff_id + 0:store_id, count:n | order_by(.n-)`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "8057"),
				assertSinkCellString(1, 0, "2"), assertSinkCellString(1, 1, "7992"),
			},
		},
		{
			// As above, for a having before the projection, and for a row range
			// over a table, whose columns aren't known: amount is the alias, and
			// not the range's column of that name.
			name:         "unique-join-group-by-having-alias-before-projection",
			in:           `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer:c, .customer_id) | group_by(.active) | having(.active > 1) | .c.store_id:active, count:n`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7301")},
		},
		{
			name:         "range-all-cols-join-group-by-alias-before-projection",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:60] | join(.customer:c, .payment.staff_id == .c.customer_id) | group_by(.amount) | .payment.payment_id:amount, count:n`,
			wantRecCount: 60,
		},
		{
			// The where follows the projection, whose customer_id is the
			// customer table's, and the unique's rows have a customer_id too: a
			// where before the projection reads that one. The name is as
			// ambiguous as it is in an order_by.
			name:            "unique-join-projection-where-name-of-both",
			in:              `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.customer_id, .payment_id | where(.customer_id == 2) | count`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection gives the name of the subquery's staff_id to the
			// customer's store_id.
			name:            "unique-join-aliased-projection-where-alias-of-subquery-col",
			in:              `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.store_id:staff_id, .payment_id | where(.staff_id == 1) | count`,
			wantErrContains: "column {.staff_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection selects the subquery's actor_id, with the table
			// that it's from: the where's actor_id is that column, and the
			// customer table has none.
			name:         "unique-join-left-table-projection-where",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | join(.customer:c, .actor.actor_id == .c.customer_id) | .actor.actor_id | where(.actor_id > 198)`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{func(tb testing.TB, sink *testh.RecordSink) {
				tb.Helper()
				// Without order_by, ClickHouse can return the IDs in either order.
				ids := []string{fmt.Sprint(sink.Recs[0][0]), fmt.Sprint(sink.Recs[1][0])}
				require.ElementsMatch(tb, []string{"199", "200"}, ids)
			}},
		},
		{
			name:         "unique-join-left-table-projection-order-by-where",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | join(.customer:c, .actor.actor_id == .c.customer_id) | .actor.actor_id | order_by(.actor.actor_id) | where(.actor_id > 198)`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "199"), assertSinkCellString(1, 0, "200")},
		},
		{
			// A where after the join's unique reads the unique's rows, which
			// have the customer table's customer_id only.
			name:         "unique-join-projection-unique-where-result-col",
			in:           `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.customer_id, .payment_id | unique | where(.customer_id == 2) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "7992")},
		},
		{
			// With an alias for the customer table's column, the where's
			// customer_id is the unique's, and the alias is the customer's.
			name:         "unique-join-aliased-projection-where-subquery-col",
			in:           `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.customer_id:cc, .payment_id | where(.customer_id == 2) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "27")},
		},
		{
			name:         "unique-join-aliased-projection-where-alias",
			in:           `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | .c.customer_id:cc, .payment_id | where(.cc == 2) | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "7992")},
		},
		{
			// The projection after the order_by gives pid to another column, so
			// the order_by's pid is the ambiguous name. Its amount isn't: the
			// alias amount names the unique's own amount column.
			name:            "unique-join-order-by-projection-self-alias-and-swapped-alias",
			in:              `@sakila | .payment | .payment_id:pid, .customer_id, .amount | unique | join(.customer:c, .customer_id) | order_by(.amount, .pid) | .amount:amount, .c.first_name:pid | .[0:3]`,
			wantErrContains: "column {.pid} is ambiguous, in a join after unique or a row range",
		},
		{
			// As above, for an alias that differs from the order_by's name in its
			// case only.
			name:            "unique-join-order-by-projection-swapped-alias-in-another-case",
			in:              `@sakila | .payment | .payment_id:pid, .customer_id, .amount | unique | join(.customer:c, .customer_id) | order_by(.pid) | .c.first_name:PID, .amount | .[0:3]`,
			wantErrContains: "column {.pid} is ambiguous, in a join after unique or a row range",
		},
		{
			// The group_by names the customer table's customer_id in another
			// case, and the order_by's customer_id is still ambiguous: databases
			// such as SQLite match names case-insensitively.
			name:            "unique-join-group-by-joined-table-col-in-another-case-order-by-bare-name",
			in:              `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer:c, .payment.staff_id == .c.customer_id) | group_by(.c.CUSTOMER_ID) | order_by(.customer_id) | count:n`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// A column of the unique's rows is named in its exact case, as it is
			// where no join follows the unique: AMOUNT could be a column of the
			// joined table.
			name:            "unique-join-bare-subquery-col-in-another-case",
			in:              `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer:c, .customer_id) | .AMOUNT, .c.first_name`,
			wantErrContains: "column {.AMOUNT} doesn't name its table, in a join after unique or a row range",
		},
		{
			// An alias is named in its exact case too: FN isn't the alias fn, so
			// it would have to be a column of the unique's rows.
			name:            "unique-join-alias-order-by-alias-in-another-case",
			in:              `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer:c, .customer_id) | .payment_id, .c.first_name:fn | order_by(.FN-, .payment_id) | .[0:3]`,
			wantErrContains: "column {.FN} doesn't name its table, in a join after unique or a row range",
		},
		{
			// fn is an alias of a projection that the next one replaced, so the
			// order_by can't name it.
			name:            "unique-join-replaced-alias-order-by-unknown-name",
			in:              `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer:c, .customer_id) | .payment_id, .c.first_name:fn | .payment_id, .c.last_name:ln | order_by(.fn) | .[0:3]`,
			wantErrContains: "column {.fn} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The alias amount names the unique's own amount column, so the
			// order_by's amount is that column either way.
			name:         "unique-join-self-alias-order-by-range",
			in:           `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer:c, .customer_id) | .amount:amount, .payment_id, .c.first_name | order_by(.amount-, .payment_id) | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 1, "342"), assertSinkCellString(0, 2, "KAREN"),
				assertSinkCellString(1, 1, "3146"), assertSinkCellString(2, 1, "5280"),
			},
		},
		{
			// film_id is a column of the joined table, which the selector has to
			// name: the row range's rows have no such column.
			name:            "range-join-bare-joined-col",
			in:              `@sakila | .actor | .actor_id, .first_name | order_by(.actor_id) | .[0:5] | join(.film_actor, .actor_id) | .first_name, .film_id`,
			wantErrContains: "column {.film_id} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The join's predicate reads the rows' columns, as a where does. k is
			// an alias of the projection that the join shares a SELECT with, and
			// no column of the unique's rows.
			name:            "unique-alias-order-by-alias-join-on-alias",
			in:              `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | join(.customer:c, .k == .c.customer_id) | unique | count`,
			wantErrContains: "column {.k} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The where reads the alias k, so it can't share the SELECT of the
			// projection that defines it. The join then shares the where's
			// SELECT, which selects no columns: its unique would apply to every
			// column of the join, and count the actors' film_actor rows.
			name:            "unique-alias-order-by-where-alias-join-unique-count",
			in:              `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | where(.k > 198) | join(.film_actor:f, .actor.actor_id == .f.actor_id) | unique | count`,
			wantErrContains: "a join after unique or a row range selects no columns before {unique}",
		},
		{
			// As above, with a where that reads the actor's column: it shares the
			// projection's SELECT, and so does the join, whose unique applies to
			// the projection's column.
			name:         "unique-alias-order-by-where-table-col-join-unique-count",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | where(.actor.actor_id > 198) | join(.film_actor:f, .actor.actor_id == .f.actor_id) | unique | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2")},
		},
		{
			// The join reads the tables, and not a subquery. The last projection
			// replaces the one before it, as it does without the row range, and
			// shares the range's SELECT: the query is the one without the first
			// projection.
			name:         "join-order-by-range-projection-projection-of-joined-table",
			in:           `@sakila | .actor | join(.customer:c, .actor.actor_id == .c.customer_id) | order_by(.actor_id) | .[0:3] | .actor.actor_id, .c.first_name | .c.first_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "MARY"), assertSinkCellString(1, 0, "PATRICIA"), assertSinkCellString(2, 0, "LINDA"),
			},
		},
		{
			// As above, for a column that the first projection doesn't select.
			name:         "join-order-by-range-projection-projection-of-other-col",
			in:           `@sakila | .actor | join(.customer:c, .actor.actor_id == .c.customer_id) | order_by(.actor_id) | .[0:3] | .actor.actor_id, .c.first_name | .c.last_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "SMITH"), assertSinkCellString(1, 0, "JOHNSON"), assertSinkCellString(2, 0, "WILLIAMS"),
			},
		},
		{
			// The first projection names the table of film_id, which the
			// order_by doesn't: the last projection still replaces it.
			name:         "join-order-by-bare-col-range-projection-projection",
			in:           `@sakila | .actor | join(.film_actor:fa, .actor_id) | order_by(.actor.actor_id, .film_id) | .[2:6] | .fa.film_id | .actor.actor_id`,
			wantRecCount: 4,
			sinkFns:      []SinkTestFunc{assertSinkColValue(0, int64(1))},
		},
		{
			// #1881. The final projection reads film_id by its original name.
			name:         "join-range-replace-projection-original-name",
			in:           `@sakila | .actor | join(.film_actor:fa, .actor_id) | order_by(.actor.actor_id, .fa.film_id) | .[0:4] | .actor.first_name, .fa.film_id:x | .first_name, .film_id`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkColValue(0, "PENELOPE"),
				assertSinkCellString(0, 1, "1"), assertSinkCellString(1, 1, "23"),
				assertSinkCellString(2, 1, "25"), assertSinkCellString(3, 1, "106"),
			},
		},
		{
			// These engines match quoted column names case-insensitively.
			name:         "join-range-replace-projection-different-case",
			in:           `@sakila | .actor | join(.film_actor:fa, .actor_id) | order_by(.actor.actor_id, .fa.film_id) | .[0:4] | .actor.first_name | .FIRST_NAME`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB},
			wantRecCount: 4,
			sinkFns:      []SinkTestFunc{assertSinkColValue(0, "PENELOPE")},
		},
		{
			// The final projection replaces both earlier projections, including
			// the one that reads email without naming its table.
			name:         "unique-join-range-replace-projection-chain",
			in:           `@sakila | .actor | .actor_id, .first_name, .last_name | unique | join(.customer:c, .actor.actor_id == .c.customer_id) | order_by(.actor.actor_id) | .[2:6] | .actor.actor_id, .email | .actor_id | .c.email`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, "LINDA.WILLIAMS@sakilacustomer.org"),
				assertSinkCellValue(1, 0, "BARBARA.JONES@sakilacustomer.org"),
				assertSinkCellValue(2, 0, "ELIZABETH.BROWN@sakilacustomer.org"),
				assertSinkCellValue(3, 0, "JENNIFER.DAVIS@sakilacustomer.org"),
			},
		},
		{
			// Selecting actor_id again as k leaves the filter unambiguous.
			name:         "unique-join-duplicate-input-self-alias-where",
			in:           `@sakila | .actor | .actor_id:k, .actor_id, .first_name | unique | join(.customer:c, .actor.actor_id == .c.customer_id) | .actor.actor_id:actor_id | order_by(.actor.actor_id) | where(.actor_id > 198)`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "199"), assertSinkCellString(1, 0, "200")},
		},
		{
			// The order_by binds to the projection before the join.
			name:         "unique-duplicate-input-order-before-join",
			in:           `@sakila | .actor | .actor_id:k, .actor_id | unique | .actor.actor_id | order_by(.actor_id-) | join(.customer:c, .actor.actor_id == .c.customer_id) | .actor.actor_id | .[0:3]`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(1, 0, "199"), assertSinkCellString(2, 0, "198"),
			},
		},
		{
			// The two filters read different projections and need separate SELECTs.
			name:         "unique-duplicate-input-filters-around-projection",
			in:           `@sakila | .actor | .actor_id:k, .actor_id | unique | where(.k > 196) | .actor.actor_id | where(.actor_id < 200) | order_by(.actor_id)`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "197"), assertSinkCellString(1, 0, "198"), assertSinkCellString(2, 0, "199"),
			},
		},
		{
			// The last projection's first_name is the column that the one before
			// it selected with its table, so it reads that one's rows.
			name:         "join-range-projection-with-table-projection-same-col",
			in:           `@sakila | .actor | join(.film_actor:fa, .actor_id) | order_by(.actor.actor_id, .fa.film_id) | .[2:6] | .actor.first_name | .first_name`,
			wantRecCount: 4,
			sinkFns:      []SinkTestFunc{assertSinkColValue(0, "PENELOPE")},
		},
		{
			// It can't read those rows if it selects a column that they don't
			// have: it replaces the projection instead.
			name:         "join-range-projection-with-table-projection-more-cols",
			in:           `@sakila | .actor | join(.film_actor:fa, .actor_id) | order_by(.actor.actor_id, .fa.film_id) | .[2:6] | .actor.first_name | .fa.actor_id, .first_name`,
			wantRecCount: 4,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1"), assertSinkColValue(1, "PENELOPE")},
		},
		{
			// The second projection reads the first one's rows, and the third
			// replaces it: the query is the one without the second, in which the
			// third replaces the first.
			name:         "join-range-projection-projection-of-its-col-projection-more-cols",
			in:           `@sakila | .actor | join(.film_actor:fa, .actor_id) | order_by(.actor.actor_id, .fa.film_id) | .[0:4] | .actor.actor_id, .actor.last_name | .last_name | .fa.actor_id, .actor.first_name, .last_name`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkColValue(1, "PENELOPE"), assertSinkColValue(2, "GUINESS"),
			},
		},
		{
			// A projection that repeats the one before it replaces only that
			// one, and not the projection whose alias that one reads: the query
			// is the one without the repeat, which is an error.
			name:            "range-alias-chain-repeated-projection",
			in:              `@sakila | .actor | order_by(.actor_id) | .[2:5] | .actor_id:k | .k:v | .v | .v`,
			wantErrContains: "column {.v} isn't selected by the subquery",
		},
		{
			name:            "range-alias-chain-repeated-projection-count",
			in:              `@sakila | .actor | order_by(.actor_id) | .[2:5] | .actor_id:k | .k:v | .v | .v | count_unique(.v)`,
			wantErrContains: "column {.v} isn't selected by the subquery",
		},
		{
			// The last projection reads the v of the second projection, which
			// the third reads, and the fourth reads the third: it replaces
			// none of them, and the query is the error that it is without
			// the last projection.
			name:            "range-alias-chain-projection-of-earlier-alias",
			in:              `@sakila | .actor | order_by(.actor_id) | .[2:5] | .actor_id:k | .k:v | .v:w | .w | .v`,
			wantErrContains: "column {.v} isn't selected by the subquery",
		},
		{
			// A projection that reads none of their aliases replaces them all,
			// as it does without the row range.
			name:         "range-alias-chain-projection-of-table-col",
			in:           `@sakila | .actor | order_by(.actor_id) | .[2:5] | .actor_id:k | .k:v | .v | .first_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "ED"), assertSinkCellString(1, 0, "JENNIFER"), assertSinkCellString(2, 0, "JOHNNY"),
			},
		},
		{
			// The projections before the row range, of which the second reads
			// the first one's alias, have nothing to do with the ones after
			// it: the last projection replaces the one before it, and reads
			// the range's actor_id.
			name:         "join-alias-chain-range-projection-projection-of-chain-alias",
			in:           `@sakila | .actor:a | join(.customer:c, .a.actor_id == .c.customer_id) | .a.actor_id:actor_id | .actor_id | .a.actor_id, .a.first_name, .c.first_name | order_by(.a.actor_id) | .[2:5] | .c.first_name | .actor_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "3"), assertSinkCellString(1, 0, "4"), assertSinkCellString(2, 0, "5"),
			},
		},
		{
			// The last projection names the column that the one before it
			// selects with its table, and reads that projection's rows: the
			// customer's first_name, though the range's rows have the actor's
			// under that name.
			name:         "join-alias-chain-range-projection-with-table-projection",
			in:           `@sakila | .actor:a | join(.customer:c, .a.actor_id == .c.customer_id) | .a.first_name:first_name | .first_name | .a.actor_id, .a.first_name, .c.first_name | order_by(.a.actor_id) | .[2:5] | .c.first_name | .first_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "LINDA"), assertSinkCellString(1, 0, "BARBARA"), assertSinkCellString(2, 0, "ELIZABETH"),
			},
		},
		{
			// The same, without the projections that are replaced before the
			// row range.
			name:         "join-projection-range-projection-with-table-projection",
			in:           `@sakila | .actor | join(.customer:c, .actor.actor_id == .c.customer_id) | .actor.first_name, .c.first_name, .actor.actor_id | order_by(.actor.actor_id) | .[0:4] | .c.first_name | .first_name`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "MARY"), assertSinkCellString(1, 0, "PATRICIA"),
				assertSinkCellString(2, 0, "LINDA"), assertSinkCellString(3, 0, "BARBARA"),
			},
		},
		{
			// The same, in a join after a unique, where a first_name without
			// a table is the unique's column.
			name:         "unique-join-range-projection-with-joined-table-projection",
			in:           `@sakila | .actor | .actor_id, .first_name, .last_name | unique | join(.customer:c, .actor.actor_id == .c.customer_id) | order_by(.actor.actor_id) | .[0:4] | .c.first_name | .first_name`,
			wantRecCount: 4,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "MARY"), assertSinkCellString(1, 0, "PATRICIA"),
				assertSinkCellString(2, 0, "LINDA"), assertSinkCellString(3, 0, "BARBARA"),
			},
		},
		{
			// The last projection names film_id with its table, and the one
			// before it selects film_id without one: the rows of a join's
			// projection hold a table's column only where the projection
			// named the table. So the last one replaces it, as it does
			// without the row range.
			name:         "join-range-projection-bare-col-projection-with-table",
			in:           `@sakila | .actor:a | join(.film_actor:f, .a.actor_id == .f.actor_id) | order_by(.a.actor_id, .f.film_id) | .[0:3] | .a.first_name, .film_id | .first_name, .f.film_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "PENELOPE"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(1, 1, "23"), assertSinkCellString(2, 1, "25"),
			},
		},
		{
			// The second projection replaces the first, so the third doesn't
			// read the first one's alias: it replaces both, and reads the
			// table's last_name. The order_by sorts on the table's actor_id.
			name:         "range-aliased-projection-projection-projection-of-col-as-sort-col",
			in:           `@sakila | .actor | order_by(.actor_id) | .[2:5] | .first_name:last_name | .actor_id | .last_name:actor_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "CHASE"), assertSinkCellString(1, 0, "DAVIS"), assertSinkCellString(2, 0, "LOLLOBRIGIDA"),
			},
		},
		{
			// The subquery joins two tables, and holds the customer's
			// customer_id as j: the projection's customer_id is that column,
			// and not the subquery's customer_id, the payment's.
			name:            "join-unique-join-projection-where-col-of-both",
			in:              `@sakila | .payment | join(.customer:c, .payment.staff_id == .c.customer_id) | .payment.payment_id, .payment.customer_id, .c.customer_id:j, .payment.staff_id | unique | join(.staff:s, .staff_id == .s.staff_id) | .c.customer_id, .payment_id | where(.customer_id == 2) | count`,
			wantErrContains: "column {.customer_id} is ambiguous, in a join after unique or a row range",
		},
		{
			// The projection selects the subquery's actor_id with its table,
			// under its own name: the where's actor_id is that column.
			name:         "unique-join-left-table-self-alias-projection-where",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | join(.customer:c, .actor.actor_id == .c.customer_id) | .actor.actor_id:actor_id | order_by(.actor.actor_id) | where(.actor_id > 198)`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "199"), assertSinkCellString(1, 0, "200")},
		},
		{
			// rownum() can't be a group key, so first_name isn't its alias.
			name:            "unique-join-group-by-rownum-alias",
			in:              `@sakila | .payment | .payment_id, .staff_id | unique | join(.customer:c, .staff_id == .c.customer_id) | group_by(.first_name) | rownum():first_name, count:n | order_by(.n-)`,
			wantErrContains: "column {.first_name} doesn't name its table, in a join after unique or a row range",
		},
		{
			// The same where the name is a column of the unique's rows, under
			// the alias q: the query groups by it, and not by the customer's
			// customer_id, which the database would find for the name.
			name:         "unique-join-group-by-rownum-alias-of-subquery-col",
			in:           `@sakila | .payment | .payment_id, .staff_id, .customer_id:q | unique | join(.customer:c, .staff_id == .c.customer_id) | rownum():customer_id, count:n | group_by(.customer_id) | order_by(.n-)`,
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "46"), assertSinkCellString(1, 1, "45")},
		},
		{
			// A projection that reads an alias of the projection before it
			// reads that projection's rows, which don't have last_name.
			name:            "range-aliased-projection-projection-of-alias-and-other-col",
			in:              `@sakila | .actor | order_by(.actor_id) | .[0:3] | .first_name:f | .f, .last_name`,
			wantErrContains: "column {.last_name} isn't selected by the subquery",
		},
		{
			// The same, after a join.
			name:            "join-range-aliased-projection-projection-of-alias-and-other-col",
			in:              `@sakila | .actor | join(.film_actor:fa, .actor_id) | order_by(.actor.actor_id, .fa.film_id) | .[0:3] | .actor.first_name:fn | .fn, .fa.film_id`,
			wantErrContains: "column {.fa.film_id} isn't selected by the subquery",
		},
		{
			// The last projection names a column of the one before it without
			// its table, and reads a column that it doesn't select: it replaces
			// that projection, in a join after a unique as in a join of tables.
			name:         "unique-join-range-projection-with-table-projection-more-cols",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | join(.film_actor:fa, .actor_id) | .actor.first_name, .fa.film_id, .actor.actor_id | order_by(.actor.actor_id, .fa.film_id) | .[0:3] | .fa.film_id | .film_id, .actor.first_name`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "23"), assertSinkCellString(2, 0, "25"),
				assertSinkColValue(1, "PENELOPE"),
			},
		},
		{
			// The same, where the last projection reads only that column: it
			// reads the rows of the projection before it.
			name:         "unique-join-range-projection-with-table-projection-same-col",
			in:           `@sakila | .actor | .actor_id, .first_name | unique | join(.film_actor:fa, .actor_id) | .actor.first_name, .fa.film_id, .actor.actor_id | order_by(.actor.actor_id, .fa.film_id) | .[0:3] | .fa.film_id | .film_id`,
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(1, 0, "23"), assertSinkCellString(2, 0, "25"),
			},
		},
		{
			// A selector that names a table finds only a column that the join's
			// projection selected with that table. It selected film_id without
			// one.
			name:            "join-projection-bare-col-range-count-table-selector",
			in:              `@sakila | .actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | count(.film_actor.film_id)`,
			wantErrContains: "column {.film_actor.film_id} isn't selected by the subquery",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_subquery_joinDupCols verifies that MySQL, MariaDB and SQL Server
// reject the duplicate column names of "SELECT *" on a join in a subquery
// (two actor_id columns here): the query errors rather than returning a wrong
// count. Projecting the join's columns, as in TestQuery_subquery's
// join-range-count-qualified case, avoids the error. See #1583.
func TestQuery_subquery_joinDupCols(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria, sakila.MS} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)

			_, err := th.QuerySLQ(src.Handle+" | .actor | join(.film_actor, .actor_id) | .[0:5] | count", nil)
			require.Error(t, err)
			require.ErrorContains(t, err, "actor_id")
		})
	}
}

// TestQuery_subquery_crossSourceJoin verifies that a cross-source join after
// a subquery is rejected: the subquery runs against its own source, which
// doesn't have the other source's table.
func TestQuery_subquery_crossSourceJoin(t *testing.T) {
	th := testh.New(t)
	src1, src2 := th.Source(sakila.SL3), th.Source(sakila.Duck)

	query := fmt.Sprintf("%s.actor | .[0:5] | join(%s.film_actor, .actor_id) | count",
		src1.Handle, src2.Handle)
	_, err := th.QuerySLQ(query, nil)
	require.Error(t, err)
	require.ErrorContains(t, err, "can't follow a subquery")
}

// TestQuery_subquery_deepTableSelector verifies that the work to trace a
// table selector through the levels of a subquery grows with the number of
// levels, and not exponentially with it. Tracing the selector twice at each
// level takes 2^levels steps, which doesn't finish at this depth.
func TestQuery_subquery_deepTableSelector(t *testing.T) {
	const levels = 40

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	query := src.Handle + ".actor | .actor_id:a, .first_name:f | unique" +
		strings.Repeat(" | .a, .f | unique", levels) +
		" | where(.actor.actor_id == 7) | .actor.actor_id"

	qc := &libsq.QueryContext{Collection: th.NewCollection(src.Handle), Grips: th.Grips()}
	done := make(chan error, 1)
	go func() {
		_, err := libsq.SLQ2SQL(th.Context, qc, query)
		done <- err
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Minute):
		t.Fatalf("rendering a table selector through %d levels of subquery didn't finish in a minute", levels)
	}

	sink, err := th.QuerySLQ(query, nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Equal(t, "7", fmt.Sprintf("%v", sink.Recs[0][0]))
}
