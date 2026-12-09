package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
)

//nolint:exhaustive,lll
func TestQuery_orderby(t *testing.T) {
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
				drivertype.ClickHouse: "SELECT 1000-`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor`.`actor_id`",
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
				drivertype.ClickHouse: "SELECT 1000-`actor_id` AS `actor_id` FROM `actor` ORDER BY `actor_id`",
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
				drivertype.ClickHouse: "SELECT 1000-`customer_id` AS `customer_id`, count(*) AS `n` FROM `payment` GROUP BY `payment`.`customer_id` ORDER BY `payment`.`customer_id` DESC",
			},
			wantRecCount: 599,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "401"), assertSinkCellString(0, 1, "19")},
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
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
