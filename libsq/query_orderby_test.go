package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
)

//nolint:exhaustive,lll
func TestQuery_orderby(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "order_by/single-element",
			in:      `@sakila | .actor | order_by(.first_name)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "first_name"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `first_name`",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `first_name`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "alias-ob",
			in:      `@sakila | .actor | ob(.first_name)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "first_name"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `first_name`",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `first_name`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "order_by/single-element-table-selector",
			in:      `@sakila | .actor | order_by(.actor.first_name)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "actor"."first_name"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `actor`.`first_name`",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `actor`.`first_name`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "order_by/single-element-asc",
			in:      `@sakila | .actor | order_by(.first_name+)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "first_name" ASC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `first_name` ASC",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `first_name` ASC",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "order_by/single-element-desc",
			in:      `@sakila | .actor | order_by(.first_name-)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "first_name" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `first_name` DESC",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `first_name` DESC",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "order_by/multiple-elements",
			in:      `@sakila | .actor | order_by(.first_name+, .last_name-)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "first_name" ASC, "last_name" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `first_name` ASC, `last_name` DESC",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `first_name` ASC, `last_name` DESC",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "order_by/synonym-sort-by",
			in:      `@sakila | .actor | sort_by(.first_name)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "first_name"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `first_name`",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `first_name`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// The order_by precedes the projection: it sorts on the table's
			// actor_id, not on the computed actor_id alias.
			name:    "order_by/before-shadowing-alias",
			in:      `@sakila | .actor | order_by(.actor_id) | 1000-.actor_id:actor_id`,
			wantSQL: `SELECT 1000-"actor_id" AS "actor_id" FROM "actor" ORDER BY "actor"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor`.`actor_id`",
				drivertype.ClickHouse: "SELECT 1000-`actor`.`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor`.`actor_id`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "999"), assertSinkCellString(199, 0, "800")},
		},
		{
			// The order_by follows the projection: it sorts on the computed
			// actor_id.
			name:    "order_by/after-shadowing-alias",
			in:      `@sakila | .actor | 1000-.actor_id:actor_id | order_by(.actor_id)`,
			wantSQL: `SELECT 1000-"actor_id" AS "actor_id" FROM "actor" ORDER BY "actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor_id`",
				drivertype.ClickHouse: "SELECT 1000-`actor`.`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor_id`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "800"), assertSinkCellString(199, 0, "999")},
		},
		{
			// An alias that differs from the sort column only in case would
			// shadow it on a database that matches names case-insensitively.
			name:         "order_by/before-case-only-alias",
			in:           `@sakila | .actor | order_by(.actor_id) | 1000-.actor_id:ACTOR_ID`,
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "999"), assertSinkCellString(199, 0, "800")},
		},
		{
			// The order_by names the result column X, which differs from x
			// only in case: a database that matches names case-insensitively
			// would sort on x. The ORDER BY sorts on X's expression.
			name:    "order_by/after-case-colliding-alias",
			in:      `@sakila | .actor | .actor_id:x, 1000-.actor_id:X | order_by(.X) | .[0:3]`,
			wantSQL: `SELECT "actor_id" AS "x", 1000-"actor_id" AS "X" FROM "actor" ORDER BY (1000-"actor_id") LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor_id` AS `x`, 1000-`actor_id` AS `X` FROM `actor` ORDER BY (1000-`actor_id`) LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor_id` AS `x`, 1000-`actor_id` AS `X` FROM `actor` ORDER BY (1000-`actor_id`) LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor_id" AS "x", 1000-"actor_id" AS "X" FROM "actor" ORDER BY (1000-"actor_id") OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR_ID" AS "X", 1000-"ACTOR_ID" AS "X" FROM "ACTOR" ORDER BY (1000-"ACTOR_ID") OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "800"),
				assertSinkCellString(2, 0, "198"), assertSinkCellString(2, 1, "802"),
			},
		},
		{
			// The order_by names customer_id, which an earlier result
			// column's name differs from only in case: it sorts on the
			// table's column.
			name:    "order_by/after-case-colliding-col",
			in:      `@sakila | .payment | 1000-.customer_id:CUSTOMER_ID, .customer_id, .payment_id | order_by(.customer_id-, .payment_id) | .[30:33]`,
			wantSQL: `SELECT 1000-"customer_id" AS "CUSTOMER_ID", "customer_id", "payment_id" FROM "payment" ORDER BY "payment"."customer_id" DESC, "payment_id" LIMIT 3 OFFSET 30`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`customer_id` AS `CUSTOMER_ID`, `customer_id`, `payment_id` FROM `payment` ORDER BY `payment`.`customer_id` DESC, `payment_id` LIMIT 3 OFFSET 30",
				drivertype.ClickHouse: "SELECT 1000-`payment`.`customer_id` AS `CUSTOMER_ID`, `payment`.`customer_id`, `payment_id` FROM `payment` ORDER BY `payment`.`customer_id` DESC, `payment_id` LIMIT 3 OFFSET 30",
				drivertype.MSSQL:      `SELECT 1000-"customer_id" AS "CUSTOMER_ID", "customer_id", "payment_id" FROM "payment" ORDER BY "payment"."customer_id" DESC, "payment_id" OFFSET 30 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"CUSTOMER_ID" AS "CUSTOMER_ID", "CUSTOMER_ID", "PAYMENT_ID" FROM "PAYMENT" ORDER BY "PAYMENT"."CUSTOMER_ID" DESC, "PAYMENT_ID" OFFSET 30 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "402"), assertSinkCellString(0, 1, "598"), assertSinkCellString(0, 2, "16020"),
				assertSinkCellString(2, 0, "402"), assertSinkCellString(2, 1, "598"), assertSinkCellString(2, 2, "16022"),
			},
		},
		{
			// The order_by names the result column X, a constant, which differs
			// from x only in case. Sorting on a constant doesn't order the rows,
			// and an integer in ORDER BY is a result column's position, so the
			// ORDER BY leaves the term out.
			name:    "order_by/after-case-colliding-literal",
			in:      `@sakila | .actor | .actor_id:id, .first_name:x, 1:X | order_by(.X, .id-) | .[0:3]`,
			wantSQL: `SELECT "actor_id" AS "id", "first_name" AS "x", 1 AS "X" FROM "actor" ORDER BY "id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor_id` AS `id`, `first_name` AS `x`, 1 AS `X` FROM `actor` ORDER BY `id` DESC LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `actor_id` AS `id`, `first_name` AS `x`, 1 AS `X` FROM `actor` ORDER BY `id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor_id" AS "id", "first_name" AS "x", 1 AS "X" FROM "actor" ORDER BY "id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR_ID" AS "ID", "FIRST_NAME" AS "X", 1 AS "X" FROM "ACTOR" ORDER BY "ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "THORA"),
				assertSinkCellString(2, 0, "198"), assertSinkCellString(2, 1, "MARY"),
			},
		},
		{
			// Both tables of the join have a customer_id column. The order_by
			// names the group key without its table: the ORDER BY names it in
			// full.
			name:    "order_by/join-group-key-without-table",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | group_by(.customer.customer_id) | order_by(.customer_id-) | .customer.customer_id:k, count:n | .[0:1]`,
			wantSQL: `SELECT "customer"."customer_id" AS "k", count(*) AS "n" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" GROUP BY "customer"."customer_id" ORDER BY "customer"."customer_id" DESC LIMIT 1 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer`.`customer_id` AS `k`, count(*) AS `n` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` GROUP BY `customer`.`customer_id` ORDER BY `customer`.`customer_id` DESC LIMIT 1 OFFSET 0",
				drivertype.ClickHouse: "SELECT `customer`.`customer_id` AS `k`, count(*) AS `n` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` GROUP BY `customer`.`customer_id` ORDER BY `customer`.`customer_id` DESC LIMIT 1 OFFSET 0",
				drivertype.MSSQL:      `SELECT "customer"."customer_id" AS "k", count(*) AS "n" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" GROUP BY "customer"."customer_id" ORDER BY "customer"."customer_id" DESC OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "CUSTOMER"."CUSTOMER_ID" AS "K", count(*) AS "N" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID" GROUP BY "CUSTOMER"."CUSTOMER_ID" ORDER BY "CUSTOMER"."CUSTOMER_ID" DESC OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
			},
		},
		{
			// The projection selects a joined table's column without an
			// alias, and the other table has a column of that name. The
			// order_by names the result column: the ORDER BY names its table,
			// since SQLite takes the name alone to be ambiguous.
			name:         "order_by/after-join-col-without-alias",
			in:           `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2]`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "599"), assertSinkCellString(0, 1, "16031"),
				assertSinkCellString(1, 0, "599"), assertSinkCellString(1, 1, "16032"),
			},
		},
		{
			// The projection reads the sort column under another name, and
			// gives its name to another column. ClickHouse binds aid's
			// actor_id to the alias: see #1635.
			name: "order_by/before-renamed-and-shadowing-alias",
			in:   `@sakila | .actor | order_by(.actor_id-) | .actor_id:aid, .first_name:actor_id`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle,
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "THORA")},
		},
		{
			// In a join, the projection names the sort column's table.
			name:         "order_by/join-before-shadowing-alias",
			in:           `@sakila | .actor | join(.film_actor, .actor_id) | order_by(.film_id, .actor.actor_id) | 1000-.film_actor.film_id:film_id, .actor.actor_id`,
			wantRecCount: sakila.TblFilmActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "999"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "999"), assertSinkCellString(2, 1, "20"),
			},
		},
		{
			// The order_by names the group key, which the GROUP BY also
			// names by its table.
			name:    "order_by/group-key-before-shadowing-alias",
			in:      `@sakila | .payment | order_by(.customer_id-) | group_by(.customer_id) | 1000-.customer_id:customer_id, count:n`,
			wantSQL: `SELECT 1000-"customer_id" AS "customer_id", count(*) AS "n" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1000-`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC",
				drivertype.ClickHouse: "SELECT 1000-`payment`.`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC",
			},
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "19")},
		},
		{
			// A query can't group by an aggregate, so the group_by's
			// customer_id is the table's column, though the count takes its
			// name. The order_by precedes the projection, so it sorts on that
			// key, not on the count.
			name:    "order_by/group-key-before-aggregate-alias",
			in:      `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id-) | count:customer_id`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "payment"."customer_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC",
			},
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "19"), assertSinkCellString(1, 0, "22")},
		},
		{
			// As above, with the order_by after the projection: it sorts on the
			// count, which is the result column of that name.
			name:    "order_by/aggregate-alias-after-group-key",
			in:      `@sakila | .payment | group_by(.customer_id) | count:customer_id | order_by(.customer_id-)`,
			wantSQL: `SELECT count(*) AS "customer_id" FROM "payment" GROUP BY "payment"."customer_id" ORDER BY "customer_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `customer_id` DESC",
				drivertype.ClickHouse: "SELECT count(*) AS `customer_id` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `customer_id` DESC",
			},
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "46"), assertSinkCellString(1, 0, "45")},
		},
		{
			// The order_by names the count's alias alone: no column of that
			// name is read, so it sorts on the count, as it always has.
			name:    "order_by/alias-only-before-aggregate",
			in:      `@sakila | .payment | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id)`,
			wantSQL: `SELECT "customer_id", count(*) AS "n" FROM "payment" GROUP BY "customer_id" ORDER BY "n" DESC, "customer_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `customer_id` ORDER BY `n` DESC, `customer_id`",
				drivertype.ClickHouse: "SELECT `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `customer_id` ORDER BY `n` DESC, `customer_id`",
			},
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "148"), assertSinkCellString(0, 1, "46")},
		},
		{
			name:    "order_by/error-no-selector",
			in:      `@sakila | .actor | order_by()`,
			wantErr: true,
		},
		{
			// A column that the order_by names twice is sorted on once: a
			// later term on it can't change the order of the rows, and SQL
			// Server rejects a column that's repeated in ORDER BY.
			name:    "order_by/repeated-col",
			in:      `@sakila | .actor | order_by(.actor_id-, .actor_id)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "actor_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `actor_id` DESC",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `actor_id` DESC",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200")},
		},
		{
			// As above, where one of the terms names the column's table.
			name:    "order_by/repeated-col-table-selector",
			in:      `@sakila | .actor | order_by(.actor_id, .actor.actor_id-)`,
			wantSQL: `SELECT * FROM "actor" ORDER BY "actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` ORDER BY `actor_id`",
				drivertype.ClickHouse: "SELECT * FROM `actor` ORDER BY `actor_id`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1")},
		},
		{
			// As above, where one of the terms names the column's alias.
			name:    "order_by/alias-and-its-col",
			in:      `@sakila | .actor | .actor_id:z | order_by(.z-, .actor_id)`,
			wantSQL: `SELECT "actor_id" AS "z" FROM "actor" ORDER BY "z" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor_id` AS `z` FROM `actor` ORDER BY `z` DESC",
				drivertype.ClickHouse: "SELECT `actor_id` AS `z` FROM `actor` ORDER BY `z` DESC",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "200")},
		},
		{
			// As order_by/repeated-col, in a join without a projection, where
			// sq doesn't know which table has the column: the two terms
			// render alike, so the second is left out.
			name:    "order_by/repeated-col-join",
			in:      `@sakila | .actor | join(.film_actor, .actor_id) | order_by(.film_id-, .film_id)`,
			wantSQL: `SELECT * FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id" ORDER BY "film_id" DESC`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` INNER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id` ORDER BY `film_id` DESC",
				drivertype.ClickHouse: "SELECT * FROM `actor` INNER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id` ORDER BY `film_id` DESC",
			},
			wantRecCount: sakila.TblFilmActorCount,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
