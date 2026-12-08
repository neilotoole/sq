package libsq_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
		assert.Equal(tb, want, fmt.Sprintf("%v", sink.Recs[rowi][coli]),
			"record[%d:%d] (%s)", rowi, coli, sink.RecMeta[coli].Name())
	}
}

// TestQuery_subquery tests that SLQ segments apply in pipeline order. SQL
// applies a SELECT's clauses in a fixed order (WHERE, aggregation, DISTINCT,
// ORDER BY, LIMIT), so a segment that SQL would apply too early renders as
// a subquery. Each row range follows an order_by, so that the range selects
// the same rows on every database. See #1583 and #1604.
//
//nolint:exhaustive,lll
func TestQuery_subquery(t *testing.T) {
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
			name:    "order-by-count",
			in:      `@sakila | .actor | order_by(.first_name) | count`,
			wantSQL: `SELECT count(*) AS "count" FROM (SELECT * FROM "actor") "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM (SELECT * FROM `actor`) `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM (SELECT * FROM `actor`) `actor`",
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(200))},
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
			in:           `@sakila | .actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | count(.film_actor.film_id)`,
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
			wantSQL: `SELECT * FROM (SELECT * FROM "actor" LIMIT 3 OFFSET 0) "actor" ORDER BY "actor_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM (SELECT * FROM `actor` LIMIT 3 OFFSET 0) `actor` ORDER BY `actor_id` DESC",
				drivertype.ClickHouse: "SELECT * FROM (SELECT * FROM `actor` LIMIT 3 OFFSET 0) `actor` ORDER BY `actor_id` DESC",
				drivertype.MSSQL:      `SELECT * FROM (SELECT * FROM "actor" ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "actor" ORDER BY "actor_id" DESC`,
				drivertype.Oracle:     `SELECT * FROM (SELECT * FROM "ACTOR" ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY) "ACTOR" ORDER BY "ACTOR_ID" DESC`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{func(tb testing.TB, sink *testh.RecordSink) {
				tb.Helper()
				for i := 1; i < len(sink.Recs); i++ {
					assert.Greater(tb, fmt.Sprintf("%010v", sink.Recs[i-1][0]),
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
			name:         "where-where",
			in:           `@sakila | .actor | where(.actor_id < 3) | where(.actor_id > 1)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(2))},
		},
		{
			// Five customers have more than 40 payments.
			name:         "group-by-where",
			in:           `@sakila | .payment | .customer_id, count | group_by(.customer_id) | where(.count > 40)`,
			wantRecCount: 5,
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
			// A proprietary function may be an aggregate, so it reads from
			// the rows that the range selects. SQLite's total() returns a
			// float.
			name:         "range-proprietary-aggregate",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:3] | _total(.actor_id)`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, float64(6))},
		},
		{
			name:            "table-after-subquery",
			in:              `.actor | .[0:5] | count | @sakila.film`,
			wantErrContains: "can't follow a subquery",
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
