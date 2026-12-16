package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

//nolint:exhaustive,lll
func TestQuery_groupby(t *testing.T) {
	testCases := []queryTestCase{
		{
			// Both columns are keys. Replacing customer_id with staff_id
			// would collapse the customer groups into two staff groups.
			name:         "group_by/oracle-alias-shadows-second-input",
			in:           `@sakila | .payment | .staff_id:customer_id, count:n | group_by(.customer_id, .staff_id)`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1198,
		},
		{
			// Oracle binds the HAVING to the group key in either case.
			name:         "group_by/oracle-having-shadowed-key",
			in:           `@sakila | .payment | count:staff_id | group_by(.STAFF_ID) | having(.staff_id == 2)`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "7992")},
		},
		{
			// The literal hides an input column that still splits groups.
			name:         "group_by/oracle-literal-shadows-key",
			in:           `@sakila | .payment | .customer_id, .staff_id | unique | 1:staff_id | group_by(.staff_id, .customer_id)`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1198,
		},
		{
			name:    "group_by/single-term",
			in:      `@sakila | .payment | .customer_id, sum(.amount) | group_by(.customer_id)`,
			wantSQL: `SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.MySQL:      "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.MSSQL:      `SELECT "customer_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.ClickHouse: "SELECT `customer_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Databricks: "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID"`,
			},
			wantRecCount: 599,
		},
		{
			name:    "alias-gb",
			in:      `@sakila | .payment | .customer_id, sum(.amount) | gb(.customer_id)`,
			wantSQL: `SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.MySQL:      "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.MSSQL:      `SELECT "customer_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.ClickHouse: "SELECT `customer_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Databricks: "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID"`,
			},
			wantRecCount: 599,
		},
		{
			name:    "group_by/multiple_terms",
			in:      `@sakila | .payment | .customer_id, .staff_id, sum(.amount) | group_by(.customer_id, .staff_id)`,
			wantSQL: `SELECT "customer_id", "staff_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id", "staff_id"`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", "staff_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id", "staff_id"`,
				drivertype.MySQL:      "SELECT `customer_id`, `staff_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`, `staff_id`",
				drivertype.MSSQL:      `SELECT "customer_id", "staff_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id", "staff_id"`,
				drivertype.ClickHouse: "SELECT `customer_id`, `staff_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`, `staff_id`",
				drivertype.Databricks: "SELECT `customer_id`, `staff_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`, `staff_id`",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", "STAFF_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID", "STAFF_ID"`,
			},
			wantRecCount: 1198,
		},
		{
			name:         "group_by/with_func/sqlite",
			in:           `@sakila | .payment | _date("month", .payment_date):month, count(.payment_id):count | group_by(_date("month", .payment_date))`,
			wantSQL:      `SELECT date('month', "payment_date") AS "month", count("payment_id") AS "count" FROM "payment" GROUP BY date('month', "payment_date")`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 1,
		},
		{
			name:    "group_by/having",
			in:      `@sakila | .payment | .customer_id, sum(.amount) | group_by(.customer_id) | having(sum(.amount) > 100)`,
			wantSQL: `SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id" HAVING sum("amount") > 100`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id" HAVING CAST(sum("amount") AS NUMERIC) > 100`,
				drivertype.MySQL:      "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id` HAVING CAST(sum(`amount`) AS DECIMAL(65, 30)) > 100",
				drivertype.MSSQL:      `SELECT "customer_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id" HAVING sum(CAST("amount" AS DECIMAL(38, 6))) > 100`,
				drivertype.ClickHouse: "SELECT `customer_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id` HAVING CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) > 100",
				drivertype.Databricks: "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id` HAVING CAST(sum(`amount`) AS DECIMAL(38, 6)) > 100",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID" HAVING CAST(sum("AMOUNT") AS NUMBER(38, 6)) > 100`,
			},
			wantRecCount: 395,
		},
		{
			// Both tables of the join have a customer_id column. The having
			// names the group key without its table: the HAVING names it in
			// full.
			name:    "group_by/having-join-group-key-without-table",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | group_by(.customer.customer_id) | having(.customer_id == 2) | .customer.customer_id:k, count:n`,
			wantSQL: `SELECT "customer"."customer_id" AS "k", count(*) AS "n" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" GROUP BY "customer"."customer_id" HAVING "customer"."customer_id" = 2`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer`.`customer_id` AS `k`, count(*) AS `n` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` GROUP BY `customer`.`customer_id` HAVING `customer`.`customer_id` = 2",
				drivertype.ClickHouse: "SELECT `customer`.`customer_id` AS `k`, count(*) AS `n` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` GROUP BY `customer`.`customer_id` HAVING `customer`.`customer_id` = 2",
				drivertype.Oracle:     `SELECT "CUSTOMER"."CUSTOMER_ID" AS "K", count(*) AS "N" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID" GROUP BY "CUSTOMER"."CUSTOMER_ID" HAVING "CUSTOMER"."CUSTOMER_ID" = 2`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
			},
		},
		{
			// The having names the result column x, the count, which differs from
			// X only in case: a database that matches names case-insensitively
			// would filter on X. The HAVING filters on x's expression.
			name:    "group_by/having-case-colliding-alias",
			in:      `@sakila | .payment | group_by(.staff_id, .customer_id) | having(.x > 16) | .staff_id, max(.payment_id):X, count:x, .customer_id | order_by(.customer_id, .staff_id) | .[0:3]`,
			wantSQL: `SELECT "staff_id", max("payment_id") AS "X", count(*) AS "x", "customer_id" FROM "payment" GROUP BY "staff_id", "customer_id" HAVING (count(*)) > 16 ORDER BY "customer_id", "staff_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `staff_id`, max(`payment_id`) AS `X`, count(*) AS `x`, `customer_id` FROM `payment` GROUP BY `staff_id`, `customer_id` HAVING (count(*)) > 16 ORDER BY `customer_id`, `staff_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `staff_id`, max(`payment_id`) AS `X`, count(*) AS `x`, `customer_id` FROM `payment` GROUP BY `staff_id`, `customer_id` HAVING (count(*)) > 16 ORDER BY `customer_id`, `staff_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "staff_id", max("payment_id") AS "X", count(*) AS "x", "customer_id" FROM "payment" GROUP BY "staff_id", "customer_id" HAVING (count(*)) > 16 ORDER BY "customer_id", "staff_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "STAFF_ID", max("PAYMENT_ID") AS "X", count(*) AS "X", "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "STAFF_ID", "CUSTOMER_ID" HAVING (count(*)) > 16 ORDER BY "CUSTOMER_ID", "STAFF_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "32"), assertSinkCellString(0, 2, "17"), assertSinkCellString(0, 3, "1"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "142"), assertSinkCellString(1, 2, "17"), assertSinkCellString(1, 3, "5"),
				assertSinkCellString(2, 0, "2"), assertSinkCellString(2, 1, "145"), assertSinkCellString(2, 2, "21"), assertSinkCellString(2, 3, "5"),
			},
		},
		{
			// No result column is named sid, as the group_by writes it. An
			// aggregate has that name in another case, and so does a column
			// that isn't one, which a query can group by. So the name isn't
			// known to be a column of the table, and it's left for the
			// database to bind, as on master. SQLite binds it to the first
			// alias that matches; the other databases reject the query.
			name:         "group_by/name-of-col-alias-and-aggregate-alias-in-other-case",
			in:           `@sakila | .payment | .staff_id:Sid, count:SID | group_by(.sid)`,
			wantSQL:      `SELECT "staff_id" AS "Sid", count(*) AS "SID" FROM "payment" GROUP BY "sid"`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 2,
		},
		{
			// A query can't group by rownum() either, which numbers the
			// groups: customer_id is the table's column, though rownum()
			// takes its name.
			name:         "group_by/name-of-rownum-alias",
			in:           `@sakila | .payment | rownum():customer_id, count:n | group_by(.customer_id) | order_by(.n-) | .[0:2]`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "46"), assertSinkCellString(1, 1, "45")},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
