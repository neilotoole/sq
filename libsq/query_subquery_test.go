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

// TestQuery_subquery tests queries that aggregate after a unique or a row
// range. SQL applies DISTINCT and LIMIT after aggregation, so such a query
// renders the segments before the aggregation as a subquery. See #1583.
//
//nolint:exhaustive,lll
func TestQuery_subquery(t *testing.T) {
	testCases := []queryTestCase{
		{
			name:    "unique-count",
			in:      `@sakila | .actor | .first_name | unique | count`,
			wantSQL: `SELECT count(*) AS "count" FROM (SELECT DISTINCT "first_name" FROM "actor") "sq_subquery"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `sq_subquery`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `sq_subquery`",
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
			wantSQL: `SELECT count(*) AS "count" FROM (SELECT DISTINCT "first_name" FROM "actor") "sq_subquery"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `sq_subquery`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM (SELECT DISTINCT `first_name` FROM `actor`) `sq_subquery`",
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(128))},
		},
		{
			name:    "range-count",
			in:      `@sakila | .actor | .[0:5] | count`,
			wantSQL: `SELECT count(*) AS "count" FROM (SELECT * FROM "actor" LIMIT 5 OFFSET 0) "sq_subquery"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM (SELECT * FROM `actor` LIMIT 5 OFFSET 0) `sq_subquery`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM (SELECT * FROM `actor` LIMIT 5 OFFSET 0) `sq_subquery`",
				drivertype.MSSQL:      `SELECT count(*) AS "count" FROM (SELECT * FROM "actor" ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "sq_subquery"`,
				drivertype.Oracle:     `SELECT count(*) AS "COUNT" FROM (SELECT * FROM "ACTOR" ORDER BY (SELECT 0 FROM DUAL) OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY) "SQ_SUBQUERY"`,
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
			name:         "order-by-range-sum",
			in:           `@sakila | .actor | order_by(.actor_id) | .[0:5] | sum(.actor_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "15")},
		},
		{
			// Payments 1 to 10 all belong to customer 1.
			name:         "order-by-range-group-by",
			in:           `@sakila | .payment | order_by(.payment_id) | .[0:10] | .customer_id, count | group_by(.customer_id)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(1)), assertSinkCellValue(0, 1, int64(10))},
		},
		{
			// The join's columns are projected: MySQL and SQL Server reject
			// the duplicate column names of "SELECT *" in a subquery.
			name:         "join-range-count",
			in:           `@sakila | .actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | count`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(5))},
		},
		{
			// "SELECT *" on the join yields two actor_id columns (and two
			// last_update columns) in the subquery. These engines accept the
			// duplicate names.
			name: "join-star-range-count",
			in:   `@sakila | .actor | join(.film_actor, .actor_id) | .[0:5] | count`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(5))},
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
			name:            "table-after-subquery",
			in:              `@sakila.actor | .[0:5] | count | @other.film`,
			wantErrContains: "table selector {.film} follows an aggregation",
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
// join-range-count case, avoids the error. See #1583.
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
