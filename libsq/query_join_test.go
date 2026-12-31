package libsq_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestQuery_join_args(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:          "error/missing-predicate",
			in:            `@sakila | .actor | join(.film_actor)`,
			wantErr:       true,
			repeatReplace: predicateJoinNames,
		},
		{
			name:          "error/unwanted-predicate",
			in:            `@sakila | .actor | join(.film_actor)`,
			wantErr:       true,
			repeatReplace: noPredicateJoinNames,
		},
		{
			name:          "error/too-many-args",
			in:            `@sakila | .actor | join(.film_actor, .actor_id, .first_name)`,
			wantErr:       true,
			repeatReplace: jointype.AllValues(),
		},
		{
			name:          "error/no-args",
			in:            `@sakila | .store | join()`,
			wantErr:       true,
			repeatReplace: jointype.AllValues(),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_join_inner(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:         "n1/equals-no-alias",
			in:           `@sakila | .store | join(.address, .store.address_id == .address.address_id)`,
			wantRecCount: 2,
		},
		{
			name:    "n1/equals-with-alias",
			in:      `@sakila | .store:s | join(.address:a, .s.address_id == .a.address_id)`,
			wantSQL: `SELECT * FROM "store" AS "s" INNER JOIN "address" AS "a" ON "s"."address_id" = "a"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "n2/equals-with-alias/unqualified-cols",
			in:      `@sakila | .actor:a | join(.film_actor:fa, .a.actor_id == .fa.actor_id) | join(.film:f, .fa.film_id == .f.film_id) | .first_name, .last_name, .title`,
			wantSQL: `SELECT "first_name", "last_name", "title" FROM "actor" AS "a" INNER JOIN "film_actor" AS "fa" ON "a"."actor_id" = "fa"."actor_id" INNER JOIN "film" AS "f" ON "fa"."film_id" = "f"."film_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name`, `last_name`, `title` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id` INNER JOIN `film` AS `f` ON `fa`.`film_id` = `f`.`film_id`",
				drivertype.ClickHouse: "SELECT `first_name`, `last_name`, `title` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id` INNER JOIN `film` AS `f` ON `fa`.`film_id` = `f`.`film_id`",
			},
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: innerJoins,
		},
		{
			name:    "n2/equals-with-alias/qualified-cols",
			in:      `@sakila | .actor:a | join(.film_actor:fa, .a.actor_id == .fa.actor_id) | join(.film:f, .fa.film_id == .f.film_id) | .a.first_name, .a.last_name, .f.title`,
			wantSQL: `SELECT "a"."first_name", "a"."last_name", "f"."title" FROM "actor" AS "a" INNER JOIN "film_actor" AS "fa" ON "a"."actor_id" = "fa"."actor_id" INNER JOIN "film" AS "f" ON "fa"."film_id" = "f"."film_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `a`.`first_name`, `a`.`last_name`, `f`.`title` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id` INNER JOIN `film` AS `f` ON `fa`.`film_id` = `f`.`film_id`",
				drivertype.ClickHouse: "SELECT `a`.`first_name`, `a`.`last_name`, `f`.`title` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id` INNER JOIN `film` AS `f` ON `fa`.`film_id` = `f`.`film_id`",
			},
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: innerJoins,
		},
		{
			name:    "n1/single-selector-no-alias",
			in:      `@sakila | .store | join(.address, .address_id)`,
			wantSQL: `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "n1/table-handle-single-selector-no-alias",
			in:      `@sakila.store | join(.address, .address_id)`,
			wantSQL: `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "n1/single-selector-with-alias",
			in:      `@sakila | .store:s | join(.address:a, .address_id)`,
			wantSQL: `SELECT * FROM "store" AS "s" INNER JOIN "address" AS "a" ON "s"."address_id" = "a"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		// A column with its table name is compared with the same column of the
		// other table.
		{
			name:    "single-selector-table/joined",
			in:      `@sakila | .store | join(.address, .address.address_id)`,
			wantSQL: `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "single-selector-table/left",
			in:      `@sakila | .store | join(.address, .store.address_id)`,
			wantSQL: `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "single-selector-table/joined-alias",
			in:      `@sakila | .store:s | join(.address:a, .a.address_id)`,
			wantSQL: `SELECT * FROM "store" AS "s" INNER JOIN "address" AS "a" ON "s"."address_id" = "a"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "single-selector-table/left-alias",
			in:      `@sakila | .store:s | join(.address:a, .s.address_id)`,
			wantSQL: `SELECT * FROM "store" AS "s" INNER JOIN "address" AS "a" ON "s"."address_id" = "a"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` AS `s` INNER JOIN `address` AS `a` ON `s`.`address_id` = `a`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "single-selector-table/parens",
			in:      `@sakila | .store | join(.address, ((.address.address_id)))`,
			wantSQL: `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "single-selector-table/parens-no-table",
			in:      `@sakila | .store | join(.address, ((.address_id)))`,
			wantSQL: `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
				drivertype.ClickHouse: "SELECT * FROM `store` INNER JOIN `address` ON `store`.`address_id` = `address`.`address_id`",
			},
			wantRecCount:  2,
			repeatReplace: innerJoins,
		},
		{
			name:    "single-selector-table/earlier-table",
			in:      `@sakila | .customer | join(.rental, .customer_id) | join(.address, .customer.address_id) | .customer.customer_id, .address.address`,
			wantSQL: `SELECT "customer"."customer_id", "address"."address" FROM "customer" INNER JOIN "rental" ON "customer"."customer_id" = "rental"."customer_id" INNER JOIN "address" ON "customer"."address_id" = "address"."address_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer`.`customer_id`, `address`.`address` FROM `customer` INNER JOIN `rental` ON `customer`.`customer_id` = `rental`.`customer_id` INNER JOIN `address` ON `customer`.`address_id` = `address`.`address_id`",
				drivertype.ClickHouse: "SELECT `customer`.`customer_id`, `address`.`address` FROM `customer` INNER JOIN `rental` ON `customer`.`customer_id` = `rental`.`customer_id` INNER JOIN `address` ON `customer`.`address_id` = `address`.`address_id`",
			},
			wantRecCount:  16044,
			repeatReplace: innerJoins,
		},
		{
			// The subquery has an address table too.
			name:         "single-selector-table/subquery-same-table",
			in:           `@sakila | .customer | join(.address, .address_id) | order_by(.customer.customer_id) | .customer.customer_id, .customer.address_id | .[0:5] | join(.address, .customer.address_id) | .address.address`,
			wantRecCount: 5,
		},
		{
			// Both have an address table, and .address is the joined one.
			name:         "single-selector-table/subquery-shared-name",
			in:           `@sakila | .customer | join(.address, .address_id) | order_by(.customer.customer_id) | .customer.customer_id, .address.address_id | .[0:5] | join(.address, .address.address_id) | .address.address`,
			wantRecCount: 5,
		},
		{
			name:         "single-selector-table/subquery",
			in:           `@sakila | .customer | order_by(.customer_id) | .[0:5] | join(.address, .customer.address_id) | .address.address`,
			wantRecCount: 5,
		},
		{
			name:    "cross-join/n1/no-constraint",
			in:      `@sakila | .store | cross_join(.address)`,
			wantSQL: `SELECT * FROM "store" CROSS JOIN "address"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` CROSS JOIN `address`",
				drivertype.ClickHouse: "SELECT * FROM `store` CROSS JOIN `address`",
			},
			wantRecCount:  1206,
			repeatReplace: []string{string(jointype.Cross), jointype.CrossAlias},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_join_multi_source tests joins that span sources. The additional
// sources are always embedded handles (sakila.SL3, sakila.Duck): they need no
// container, so these cases run in every CI leg. Hardcoding external engines
// here would pin the cases to a leg that has two engines live at once, which
// no leg does. See gh #1143.
//
//nolint:lll
func TestQuery_join_multi_source(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:          "n1/single-selector-table/joined",
			in:            fmt.Sprintf(`@sakila | .store | join(%s.address, .address.address_id)`, sakila.SL3),
			wantSQL:       `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			wantRecCount:  2,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinStoreAddress...),
			},
		},
		{
			name:          "n1/single-selector-table/left",
			in:            fmt.Sprintf(`@sakila | .store | join(%s.address, .store.address_id)`, sakila.SL3),
			wantSQL:       `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			wantRecCount:  2,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinStoreAddress...),
			},
		},
		{
			name: "n1/equals-no-alias",
			in: fmt.Sprintf(
				`@sakila | .store | join(%s.address, .store.address_id == .address.address_id)`,
				sakila.SL3,
			),
			wantSQL:       `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			wantRecCount:  2,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinStoreAddress...),
			},
		},
		{
			name: "n1/table-handle-equals-no-alias",
			in: fmt.Sprintf(
				`@sakila.store | join(%s.address, .store.address_id == .address.address_id)`,
				sakila.SL3,
			),
			wantSQL:       `SELECT * FROM "store" INNER JOIN "address" ON "store"."address_id" = "address"."address_id"`,
			wantRecCount:  2,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinStoreAddress...),
			},
		},
		{
			name: "n1/equals-with-alias",
			in: fmt.Sprintf(
				`@sakila | .store:s | join(%s.address:a, .s.address_id == .a.address_id)`,
				sakila.Duck,
			),
			wantRecCount:  2,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinStoreAddress...),
			},
		},
		{
			name: "n2/two-sources",
			in: fmt.Sprintf(
				`@sakila | .actor | join(%s.film_actor, .actor_id) | join(.film, .film_id) | .first_name, .last_name, .title`,
				sakila.Duck,
			),
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames("first_name", "last_name", "title"),
			},
		},
		{
			name: "n2/three-sources-no-alias-no-col-alias",
			in: fmt.Sprintf(
				`@sakila | .actor | join(%s.film_actor, .actor_id) | join(%s.film, .film_id) | .first_name, .last_name, .title`,
				sakila.Duck,
				sakila.SL3,
			),
			wantSQL:       `SELECT "first_name", "last_name", "title" FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id" INNER JOIN "film" ON "film_actor"."film_id" = "film"."film_id"`,
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames("first_name", "last_name", "title"),
			},
		},
		{
			name: "n2/three-sources-no-alias-all-cols",
			in: fmt.Sprintf(
				`@sakila | .actor | join(%s.film_actor, .actor_id) | join(%s.film, .film_id)`,
				sakila.Duck,
				sakila.SL3,
			),
			wantSQL:       `SELECT * FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id" INNER JOIN "film" ON "film_actor"."film_id" = "film"."film_id"`,
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: innerJoins,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinActorFilmActorFilm...),
			},
		},
		{
			name: "n2/equals-with-alias/unqualified-cols",
			in: fmt.Sprintf(
				`@sakila | .actor:a | join(%s.film_actor:fa, .a.actor_id == .fa.actor_id) | join(%s.film:f, .fa.film_id == .f.film_id) | .first_name, .last_name, .title`,
				sakila.Duck,
				sakila.SL3,
			),
			wantRecCount: sakila.TblFilmActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames("first_name", "last_name", "title"),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_join_others tests the join types other than INNER JOIN.
//
//nolint:exhaustive,lll
func TestQuery_join_others(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "left_join",
			in:      `@sakila | .actor | left_join(.film_actor, .actor_id)`,
			wantSQL: `SELECT * FROM "actor" LEFT JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` LEFT JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id`",
				drivertype.ClickHouse: "SELECT * FROM `actor` LEFT JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id` SETTINGS join_use_nulls = 1",
			},
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: []string{string(jointype.Left), jointype.LeftAlias},
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinActorFilmActor...),
			},
		},
		{
			name:    "left_outer_join",
			in:      `@sakila | .actor | left_outer_join(.film_actor, .actor_id)`,
			wantSQL: `SELECT * FROM "actor" LEFT OUTER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` LEFT OUTER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id`",
				drivertype.ClickHouse: "SELECT * FROM `actor` LEFT OUTER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id` SETTINGS join_use_nulls = 1",
			},
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: []string{string(jointype.LeftOuter), jointype.LeftOuterAlias},
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinActorFilmActor...),
			},
		},
		{
			name:    "right_join",
			in:      `@sakila | .actor | right_join(.film_actor, .actor_id)`,
			wantSQL: `SELECT * FROM "actor" RIGHT JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` RIGHT JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id`",
				drivertype.ClickHouse: "SELECT * FROM `actor` RIGHT JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id` SETTINGS join_use_nulls = 1",
			},
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: []string{string(jointype.Right), jointype.RightAlias},
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinActorFilmActor...),
			},
		},
		{
			name:    "right_outer_join",
			in:      `@sakila | .actor | right_outer_join(.film_actor, .actor_id)`,
			wantSQL: `SELECT * FROM "actor" RIGHT OUTER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` RIGHT OUTER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id`",
				drivertype.ClickHouse: "SELECT * FROM `actor` RIGHT OUTER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id` SETTINGS join_use_nulls = 1",
			},
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: []string{string(jointype.RightOuter), jointype.RightOuterAlias},
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinActorFilmActor...),
			},
		},
		{
			name:    "full_outer_join",
			in:      `@sakila | .actor | full_outer_join(.film_actor, .actor_id)`,
			wantSQL: `SELECT * FROM "actor" FULL OUTER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id"`,
			override: driverMap{
				drivertype.ClickHouse: "SELECT * FROM `actor` FULL OUTER JOIN `film_actor` ON `actor`.`actor_id` = `film_actor`.`actor_id` SETTINGS join_use_nulls = 1",
			},
			// Note that MySQL doesn't support full outer join.
			onlyFor:       []drivertype.Type{drivertype.SQLite, drivertype.Rqlite, drivertype.Pg, drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle},
			wantRecCount:  sakila.TblFilmActorCount,
			repeatReplace: []string{string(jointype.FullOuter), jointype.FullOuterAlias},
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinActorFilmActor...),
			},
		},
		{
			name: "full_outer_join/error-mysql",
			in:   `@sakila | .actor | full_outer_join(.film_actor, .actor_id)`,
			// Note that MySQL doesn't support full outer join.
			onlyFor:       []drivertype.Type{drivertype.MySQL},
			wantErr:       true,
			repeatReplace: []string{string(jointype.FullOuter), jointype.FullOuterAlias},
		},
		{
			name:    "cross/store-address",
			in:      `@sakila | .store | cross_join(.address)`,
			wantSQL: `SELECT * FROM "store" CROSS JOIN "address"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` CROSS JOIN `address`",
				drivertype.ClickHouse: "SELECT * FROM `store` CROSS JOIN `address`",
			},
			wantRecCount:  1206,
			repeatReplace: []string{string(jointype.Cross), jointype.CrossAlias},
		},
		{
			name:    "cross/store-staff",
			in:      `@sakila | .store | cross_join(.staff)`,
			wantSQL: `SELECT * FROM "store" CROSS JOIN "staff"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `store` CROSS JOIN `staff`",
				drivertype.ClickHouse: "SELECT * FROM `store` CROSS JOIN `staff`",
			},
			wantRecCount:  4,
			repeatReplace: []string{string(jointype.Cross), jointype.CrossAlias},
		},
		{
			name:          "cross/actor-film_actor/no-constraint",
			in:            `@sakila | .actor | cross_join(.film_actor) | .[0:10]`,
			wantRecCount:  10,
			repeatReplace: []string{string(jointype.Cross), jointype.CrossAlias},
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames(colsJoinActorFilmActor...),
			},
		},
		{
			// A dotted column alias must survive a join. Selecting actor_id
			// from both tables produces a duplicate that ClickHouse
			// disambiguates with a table qualifier (film_actor.actor_id); the
			// driver strips that qualifier so dedup yields actor_id_1. The
			// explicitly dotted alias "a.b" collides with nothing, so it must
			// be preserved verbatim rather than truncated to "b". See #834.
			name:    "gh834/dotted-alias-with-dup-cols",
			in:      `@sakila | .actor:a | join(.film_actor:fa, .a.actor_id == .fa.actor_id) | .a.actor_id, .fa.actor_id, .a.first_name:"a.b"`,
			wantSQL: `SELECT "a"."actor_id", "fa"."actor_id", "a"."first_name" AS "a.b" FROM "actor" AS "a" INNER JOIN "film_actor" AS "fa" ON "a"."actor_id" = "fa"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `a`.`actor_id`, `fa`.`actor_id`, `a`.`first_name` AS `a.b` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id`",
				drivertype.ClickHouse: "SELECT `a`.`actor_id`, `fa`.`actor_id`, `a`.`first_name` AS `a.b` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id`",
			},
			wantRecCount: sakila.TblFilmActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColMungedNames("actor_id", "actor_id_1", "a.b"),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_join_cross_source_same_table_name is a regression test for
// https://github.com/neilotoole/sq/issues/445.
//
// When two cross-source join participants share a table name, the join
// scratch DB receives two "CREATE TABLE <name>" attempts and the second
// collides; additionally, the rendered SQL references the same name on
// both sides of the join (e.g. FROM actor INNER JOIN actor ON
// actor.actor_id = actor.actor_id), which is malformed regardless of
// the collision.
//
// SL3 and SL3Whitespace are used purely as two distinct local SQLite
// sources whose schemas happen to both contain an "actor" table; the
// whitespace aspect of SL3Whitespace is incidental to this regression.
// The three-way subtest also exercises the synthesized suffix counter
// past `_2`, guarding against off-by-one regressions and ensuring a
// synthesized name doesn't shadow another participant's bare name.
func TestQuery_join_cross_source_same_table_name(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name      string
		query     string
		wantCount int
	}{
		{
			name: "two-sources",
			query: fmt.Sprintf(
				`%s.actor | join(%s.actor, .actor_id) | .first_name`,
				sakila.SL3, sakila.SL3Whitespace,
			),
			wantCount: sakila.TblActorCount,
		},
		{
			// Unqualified ".first_name" would be ambiguous across three
			// actor tables; ".actor.first_name" qualifies it against
			// the first participant, which keeps its bare name.
			name: "three-sources",
			query: fmt.Sprintf(
				`%s.actor | join(%s.actor, .actor_id) | join(%s.actor, .actor_id) | .actor.first_name`,
				sakila.SL3, sakila.SL3Whitespace, sakila.SL3,
			),
			wantCount: sakila.TblActorCount,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			sink, err := th.QuerySLQ(tc.query, nil)
			require.NoError(t, err)
			require.Len(t, sink.Recs, tc.wantCount)
			require.Equal(t, []string{"first_name"}, sink.RecMeta.MungedNames())
		})
	}
}

// TestQuery_join_cross_source_same_table_name_loneColumn verifies a join's
// condition that's only a column with its table name, in a cross-source join
// that has two tables of the same name. The second is given an alias, such as
// customer_2, after the query is parsed.
func TestQuery_join_cross_source_same_table_name_loneColumn(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		in        string // With "@a" and "@b" for the sources.
		wantOn    string
		wantCount int64
	}{
		{
			"two_tables", `@a.customer | join(@b.customer, .customer.customer_id)`,
			`"customer"."customer_id" = "customer_2"."customer_id"`, 599,
		},
		{
			"middle_table", `@a.customer | join(@b.store, .store_id) | join(@b.customer, .store.store_id)`,
			`"store"."store_id" = "customer_2"."store_id"`, 180805,
		},
		{
			"first_table", `@a.customer | join(@b.store, .store_id) | join(@b.customer, .customer.address_id)`,
			`"customer"."address_id" = "customer_2"."address_id"`, 599,
		},
		{
			"alias_is_other_table", `@a.store:address | join(@b.customer:c, .store_id) | join(@b.address, .c.address_id)`,
			`"c"."address_id" = "address_2"."address_id"`, 599,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			qc := &libsq.QueryContext{Collection: th.NewCollection(sakila.SL3, sakila.Duck), Grips: th.Grips()}
			query := strings.NewReplacer("@a", sakila.SL3, "@b", sakila.Duck).Replace(tc.in) + " | count"
			sink, err := th.QuerySLQWithContext(query, qc)
			require.NoError(t, err)
			require.Equal(t, tc.wantCount, sink.Recs[0][0])

			res, err := libsq.SLQ2SQL(th.Context, qc, query)
			require.NoError(t, err)
			require.Contains(t, res.SQL, " ON "+tc.wantOn)
		})
	}
}

// TestQuery_join_cross_source_untyped_numeric_view checks that an expression
// column in a SQLite view retains numeric storage and comparisons in the join DB.
func TestQuery_join_cross_source_untyped_numeric_view(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	query := fmt.Sprintf(
		`%s.sales_by_film_category | join(%s.category, .category == .name) | `+
			`where(.total_sales > 500) | order_by(.total_sales) | .category, .total_sales`,
		sakila.SL3, sakila.SL3Whitespace,
	)
	sink, err := th.QuerySLQ(query, nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 16)
	require.Equal(t, "Music", sink.Recs[0][0])
	require.Equal(t, "Sports", sink.Recs[15][0])
	var previous float64
	for _, rec := range sink.Recs {
		value, ok := rec[1].(float64)
		require.True(t, ok, "sales value %v is %T, not float64", rec[1], rec[1])
		require.Greater(t, value, previous)
		previous = value
	}
}

// TestQuery_join_cross_source_duplicate_user_alias asserts that two
// user-supplied table aliases that collide in a cross-source join are
// rejected with a clear error before any scratch-DB work runs, rather
// than surfacing later as an opaque CREATE TABLE failure attributed to
// the internal @join_<x> handle. Pins the contract introduced alongside
// the #445 fix.
func TestQuery_join_cross_source_duplicate_user_alias(t *testing.T) {
	t.Parallel()

	q := fmt.Sprintf(
		`%s | .actor:foo | join(%s.actor:foo, .foo.actor_id == .foo.actor_id) | .first_name`,
		sakila.SL3, sakila.SL3Whitespace,
	)

	th := testh.New(t)
	_, err := th.QuerySLQ(q, nil)
	require.Error(t, err)
	require.ErrorContains(t, err, "duplicate table alias")
}

// TestQuery_join_cross_source_strips_catalog_schema asserts that any
// Catalog/Schema overrides set on a source (in the config) are not leaked
// into the SQL rendered against the join scratch DB. The scratch DB only
// knows the bare table names copied into it; emitting `"X"."Y"."actor"`
// against it would fail with `no such table`.
func TestQuery_join_cross_source_strips_catalog_schema(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	coll := th.NewCollection(sakila.Duck, sakila.SL3Whitespace)

	// Simulate a source whose user-config carries explicit overrides.
	// The values don't exist in the DuckDB database, but the read of its table
	// has both.
	src, err := coll.Get(sakila.Duck)
	require.NoError(t, err)
	src.Catalog = "fake_catalog"
	src.Schema = "fake_schema"

	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
	q := fmt.Sprintf(
		`%s.actor | join(%s.actor, .actor_id) | .first_name`,
		sakila.Duck, sakila.SL3Whitespace,
	)
	res, err := libsq.SLQ2SQL(th.Context, qc, q)
	require.NoError(t, err)
	require.NotContains(t, res.SQL, "fake_catalog",
		"join SQL leaked source-side catalog into the scratch-DB query: %s", res.SQL)
	require.NotContains(t, res.SQL, "fake_schema",
		"join SQL leaked source-side schema into the scratch-DB query: %s", res.SQL)

	// The copy's name has neither. If the copy fails, the error has that name:
	// see TestCopyTask_errorName.
	names, err := libsq.CopyNames(th.Context, qc,
		fmt.Sprintf(`%s.actor | join(%s.film_actor, .actor_id) | .first_name`, sakila.Duck, sakila.SL3Whitespace))
	require.NoError(t, err)
	require.Equal(t, map[tablefq.T]tablefq.T{
		{Catalog: "fake_catalog", Schema: "fake_schema", Table: "actor"}: tablefq.New("actor"),
		tablefq.New("film_actor"): tablefq.New("film_actor"),
	}, names)
}

// TestQuery_join_schemaRead verifies that sq reads a table from the schema of the
// source's override when it copies the table for a cross-source join, and when it
// checks that the table has a column. DuckDB doesn't find the tables of
// information_schema by their bare names.
func TestQuery_join_schemaRead(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, query string }{
		{
			name:  "cross_source",
			query: `.tables:t | left_join(@sakila_sl3.actor:a, .t.table_name == .a.first_name) | .t.table_type`,
		},
		{
			name:  "column_check",
			query: `.tables | join(.columns, .table_name) | .[0:3] | where(.tables.table_type != "x") | .table_type`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			coll := th.NewCollection(sakila.Duck, sakila.SL3)
			src, err := coll.Get(sakila.Duck)
			require.NoError(t, err)
			src.Schema = "information_schema"

			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			sink, err := th.QuerySLQWithContext(sakila.Duck+tc.query, qc)
			require.NoError(t, err)
			require.NotEmpty(t, sink.Recs)
			require.Equal(t, []string{"table_type"}, sink.RecMeta.MungedNames())
		})
	}
}

// TestQuery_join_cross_source_case_insensitive_collision exercises the
// case-folded collision check: SQLite (the join scratch DB) compares
// identifier names case-insensitively even when double-quoted, so
// CREATE TABLE "Actor" then CREATE TABLE "actor" would collide at the
// scratch-DB level. The rename loop must therefore treat "Actor" and
// "actor" as the same name when deciding which participant gets to
// keep its bare name versus get a synthesized suffix.
func TestQuery_join_cross_source_case_insensitive_collision(t *testing.T) {
	t.Parallel()

	// SQLite resolves ".Actor" on the source side case-insensitively
	// (finds the lowercase "actor" table), so the source-side fetch
	// works. The AST then carries "Actor" (as the user typed it) into
	// the scratch DB.
	q := fmt.Sprintf(
		`%s.Actor | join(%s.actor, .actor_id) | .first_name`,
		sakila.SL3, sakila.SL3Whitespace,
	)

	th := testh.New(t)
	sink, err := th.QuerySLQ(q, nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, sakila.TblActorCount)
	require.Equal(t, []string{"first_name"}, sink.RecMeta.MungedNames())
}

// TestQuery_table_alias is tested with the joins, because table aliases
// are primarily for use with join.
//
//nolint:exhaustive,lll
func TestQuery_table_alias(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "table-alias",
			in:      `@sakila | .actor:a | .a.first_name`,
			wantSQL: `SELECT "a"."first_name" FROM "actor" AS "a"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `a`.`first_name` FROM `actor` AS `a`",
				drivertype.ClickHouse: "SELECT `a`.`first_name` FROM `actor` AS `a`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "first_name"),
			},
		},
		{
			name:    "table-whitespace-alias",
			in:      `@sakila | .actor:"oy vey" | ."oy vey".first_name`,
			wantSQL: `SELECT "oy vey"."first_name" FROM "actor" AS "oy vey"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `oy vey`.`first_name` FROM `actor` AS `oy vey`",
				drivertype.ClickHouse: "SELECT `oy vey`.`first_name` FROM `actor` AS `oy vey`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "first_name"),
			},
		},
		{
			name:    "table-whitespace-alias-with-col-alias",
			in:      `@sakila | .actor:"oy vey" | ."oy vey".first_name:given_name`,
			wantSQL: `SELECT "oy vey"."first_name" AS "given_name" FROM "actor" AS "oy vey"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `oy vey`.`first_name` AS `given_name` FROM `actor` AS `oy vey`",
				drivertype.ClickHouse: "SELECT `oy vey`.`first_name` AS `given_name` FROM `actor` AS `oy vey`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "given_name"),
			},
		},
		{
			name:    "table-whitespace-alias-with-col-whitespace-alias",
			in:      `@sakila | .actor:"oy vey" | ."oy vey".first_name:"oy vey"`,
			wantSQL: `SELECT "oy vey"."first_name" AS "oy vey" FROM "actor" AS "oy vey"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `oy vey`.`first_name` AS `oy vey` FROM `actor` AS `oy vey`",
				drivertype.ClickHouse: "SELECT `oy vey`.`first_name` AS `oy vey` FROM `actor` AS `oy vey`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "oy vey"),
			},
		},
		{
			name:    "gh633/handle-table-alias-no-join",
			in:      `@sakila.actor:a | .a.first_name`,
			wantSQL: `SELECT "a"."first_name" FROM "actor" AS "a"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `a`.`first_name` FROM `actor` AS `a`",
				drivertype.ClickHouse: "SELECT `a`.`first_name` FROM `actor` AS `a`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "first_name"),
			},
		},
		{
			name:    "gh633/handle-table-alias-single-source-join",
			in:      `@sakila.actor:a | join(.film_actor:fa, .a.actor_id == .fa.actor_id) | .a.first_name`,
			wantSQL: `SELECT "a"."first_name" FROM "actor" AS "a" INNER JOIN "film_actor" AS "fa" ON "a"."actor_id" = "fa"."actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `a`.`first_name` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id`",
				drivertype.ClickHouse: "SELECT `a`.`first_name` FROM `actor` AS `a` INNER JOIN `film_actor` AS `fa` ON `a`.`actor_id` = `fa`.`actor_id`",
			},
			wantRecCount: sakila.TblFilmActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "first_name"),
			},
		},
		{
			// Exercises the quoted (STRING) alias branch of VisitAlias
			// through the new handleTable path; the table-whitespace-alias
			// case above only covers the multi-segment `@h | .tbl:"..."` form.
			name:    "gh633/handle-table-whitespace-alias",
			in:      `@sakila.actor:"oy vey" | ."oy vey".first_name`,
			wantSQL: `SELECT "oy vey"."first_name" FROM "actor" AS "oy vey"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `oy vey`.`first_name` FROM `actor` AS `oy vey`",
				drivertype.ClickHouse: "SELECT `oy vey`.`first_name` FROM `actor` AS `oy vey`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "first_name"),
			},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.name), func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_gh633_handle_table_alias_cross_source is a regression test for
// #633: a cross-source join whose left side uses the handleTable:alias form
// (@handle.tbl:alias) must render a real join and project exactly the selected
// columns, rather than collapsing to `SELECT * FROM <tbl>`. Cross-source SQL is
// rendered through a scratch DB and not asserted as an exact string; the
// discriminator is the executed column set (2 projected columns vs SELECT *).
func TestQuery_gh633_handle_table_alias_cross_source(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	coll := th.NewCollection(sakila.SL3, sakila.SL3Whitespace)
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}

	query := fmt.Sprintf(
		`%s.actor:a | join(%s.actor:b, .a.actor_id == .b.actor_id) | .a.first_name, .b.actor_id`,
		sakila.SL3, sakila.SL3Whitespace,
	)

	res, err := libsq.SLQ2SQL(th.Context, qc, query)
	require.NoError(t, err)
	require.Contains(t, res.SQL, "JOIN",
		"cross-source join must render a JOIN, not collapse to SELECT *: %s", res.SQL)
	require.Contains(t, res.SQL, "first_name")

	sink, err := th.QuerySLQ(query, nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, sakila.TblActorCount)
	require.Equal(t, []string{"first_name", "actor_id"}, sink.RecMeta.MungedNames(),
		"must project exactly the two selected columns, not every column")
}

var (
	noPredicateJoinNames = []string{
		string(jointype.Cross),
		jointype.CrossAlias,
	}
	innerJoins = []string{
		jointype.JoinAlias,
		string(jointype.Inner),
	}
	predicateJoinNames     = lo.Without(jointype.AllValues(), noPredicateJoinNames...)
	colsJoinActorFilmActor = []string{
		"actor_id",
		"first_name",
		"last_name",
		"last_update",
		"actor_id_1",
		"film_id",
		"last_update_1",
	}
	colsJoinActorFilmActorFilm = []string{
		"actor_id",
		"first_name",
		"last_name",
		"last_update",
		"actor_id_1",
		"film_id",
		"last_update_1",
		"film_id_1",
		"title",
		"description",
		"release_year",
		"language_id",
		"original_language_id",
		"rental_duration",
		"rental_rate",
		"length",
		"replacement_cost",
		"rating",
		"special_features",
		"last_update_2",
	}
	colsJoinStoreAddress = []string{
		"store_id",
		"manager_staff_id",
		"address_id",
		"last_update",
		"address_id_1",
		"address",
		"address2",
		"district",
		"city_id",
		"postal_code",
		"phone",
		"last_update_1",
	}
)

// TestQuery_join_listedTables verifies that a table listed before a join must be
// one that a join reads. The two can name the same source in different ways: by
// its handle, as @active, or not at all, which means the leftmost table's source.
// It also tests that a source in its own segment is that of a table after it.
func TestQuery_join_listedTables(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		query   string
		wantErr string
	}{
		{query: `.actor, .film_actor | join(.film_actor, .actor_id)`},
		{query: `.actor, .film_actor | join(@sakila_sl3.film_actor, .actor_id)`},
		{query: `.actor, .film_actor | join(@active.film_actor, .actor_id)`},
		{query: `.actor, @sakila_sl3.film_actor | join(.film_actor, .actor_id)`},
		{query: `.actor, @active.film_actor | join(.film_actor, .actor_id)`},
		{query: `@sakila_duck.actor, .film_actor | join(@sakila_duck.film_actor, .actor_id)`},
		{query: `@sakila_duck.actor, @sakila_sl3.film_actor | join(@active.film_actor, .actor_id)`},
		{query: `.actor, .film_actor:fa | join(.film_actor:fa, .actor_id)`},
		{query: `.actor, .film_actor | join(.film_actor:fa, .actor_id)`},
		{query: `.actor, .film_actor, .film | join(.film_actor, .actor_id) | join(.film, .film_id)`},

		// A table without an alias can be listed before or after one with an alias.
		{
			query: `.actor, .film_actor, .film_actor:x | ` +
				`join(.film_actor:x, .actor_id) | join(.film_actor:y, .actor.actor_id == .y.actor_id) | .y.film_id`,
		},
		{
			query: `.actor, .film_actor:x, .film_actor | ` +
				`join(.film_actor:x, .actor_id) | join(.film_actor:y, .actor.actor_id == .y.actor_id) | .y.film_id`,
		},

		// The source can be in its own segment, and named again.
		{query: `@sakila_sl3 | .actor, .film_actor | join(.film_actor, .actor_id)`},
		{query: `@sakila_sl3 | .actor, @sakila_duck.film_actor | join(@sakila_duck.film_actor, .actor_id)`},
		{query: `@active | @sakila_sl3.actor, @sakila_duck.film_actor | join(@sakila_duck.film_actor, .actor_id)`},
		{query: `@sakila_duck | .actor, @active.film_actor | join(@sakila_sl3.film_actor, .actor_id)`},
		{query: `@active | @sakila_sl3.actor`},
		{query: `@sakila_sl3 | @active.actor`},
		{query: `@active | @active.actor`},

		// The source is that of a table other than the first.
		{query: `@sakila_sl3 | @sakila_duck.actor, @sakila_sl3.film_actor | join(@sakila_sl3.film_actor, .actor_id)`},
		{query: `@sakila_sl3 | @sakila_duck.actor, .film_actor | join(@active.film_actor, .actor_id)`},
		{query: `@sakila_sl3 | @sakila_duck.actor | join(@sakila_sl3.film_actor, .actor_id)`},
		{query: `@active | @sakila_duck.actor | join(@sakila_sl3.film_actor, .actor_id)`},
		{
			query:   `@active | @sakila_duck.actor`,
			wantErr: "invalid query: {@active} isn't used",
		},
		{
			query:   `@sakila_duck | @active.actor:x | .first_name`,
			wantErr: "invalid query: {@sakila_duck} isn't used",
		},
		{
			query:   `@sakila_sl3 | @sakila_duck.actor | join(.film_actor, .actor_id)`,
			wantErr: "invalid query: {@sakila_sl3} isn't used",
		},
		{
			// The listed table is from the source that the query starts with, and
			// the join's is from the source of the first table.
			query:   `@sakila_sl3 | @sakila_duck.actor, .film_actor:fa | join(.film_actor:fa, .actor_id)`,
			wantErr: "table @sakila_sl3.film_actor:fa has no matching join",
		},

		{query: `.actor, .film_actor`, wantErr: "table .film_actor has no matching join"},
		{query: `.actor, .film | join(.film_actor, .actor_id)`, wantErr: "table .film has no matching join"},
		{
			query:   `.actor, .film_actor, .film_actor | join(.film_actor, .actor_id)`,
			wantErr: "table .film_actor has no matching join",
		},
		{
			query:   `.actor, .film_actor:x | join(.film_actor:y, .actor_id)`,
			wantErr: "table .film_actor:x has no matching join",
		},
		{
			query:   `.actor, @sakila_duck.film_actor | join(.film_actor, .actor_id)`,
			wantErr: "table @sakila_duck.film_actor has no matching join",
		},
		{
			// The join reads the table of the leftmost table's source.
			query:   `@sakila_duck.actor, @sakila_sl3.film_actor | join(.film_actor, .actor_id)`,
			wantErr: "table @sakila_sl3.film_actor has no matching join",
		},
		{
			query:   `@sakila_duck.actor, .film_actor:x | join(@sakila_sl3.film_actor:x, .actor_id)`,
			wantErr: "table @sakila_duck.film_actor:x has no matching join",
		},
	} {
		t.Run(tu.Name(tc.query), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			coll := th.NewCollection(sakila.SL3, sakila.Duck)
			_, err := coll.SetActive(sakila.SL3, false)
			require.NoError(t, err)

			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			sink, err := th.QuerySLQWithContext(tc.query+" | .[0:3]", qc)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, sink.Recs, 3)
		})
	}
}

// TestQuery_join_listedTables_rows verifies that a query with listed tables reads
// each table from the right source.
func TestQuery_join_listedTables_rows(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	coll := &source.Collection{}
	for _, name := range []string{"q", "o"} {
		fpath := filepath.Join(tu.TempDir(t), name+".db")
		db, err := sql.Open("sqlite3", fpath)
		require.NoError(t, err)
		_, err = db.Exec(fmt.Sprintf(`CREATE TABLE a (id INTEGER, v TEXT); INSERT INTO a VALUES (1, '%[1]s.a');
CREATE TABLE b (id INTEGER, w TEXT); INSERT INTO b VALUES (1, '%[1]s.b');`, name))
		require.NoError(t, err)
		require.NoError(t, db.Close())
		require.NoError(t, coll.Add(&source.Source{
			Handle:   "@" + name,
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(fpath)),
		}))
	}
	_, err := coll.SetActive("@q", false)
	require.NoError(t, err)

	for _, tc := range []struct {
		query string
		want  []any
	}{
		{query: `.a, .b | join(@q.b, .id) | .a.v, .b.w`, want: []any{"q.a", "q.b"}},
		{query: `@o.a, .b | join(.b, .id) | .a.v, .b.w`, want: []any{"o.a", "o.b"}},
		{query: `@q | .a, @o.b | join(@o.b, .id) | .a.v, .b.w`, want: []any{"q.a", "o.b"}},
		{query: `@active | @q.a | join(.b, .id) | .a.v, .b.w`, want: []any{"q.a", "q.b"}},
		{query: `@o | .a, @active.b | join(@q.b, .id) | .a.v, .b.w`, want: []any{"o.a", "q.b"}},
		{query: `@q | @o.a | join(@q.b, .id) | .a.v, .b.w`, want: []any{"o.a", "q.b"}},
		{query: `@q | @o.a, .b | join(@active.b, .id) | .a.v, .b.w`, want: []any{"o.a", "q.b"}},
		{
			query: `.a, .b, .b:x | join(.b:x, .id) | join(@q.b:y, .x.id == .y.id) | .a.v, .x.w, .y.w`,
			want:  []any{"q.a", "q.b", "q.b"},
		},
		{query: `.a | .id, count | .v`, want: []any{"q.a"}},
	} {
		sink, err := th.QuerySLQWithContext(tc.query, &libsq.QueryContext{Collection: coll, Grips: th.Grips()})
		require.NoError(t, err, tc.query)
		require.Len(t, sink.Recs, 1, tc.query)
		require.Equal(t, tc.want, []any(sink.Recs[0]), tc.query)
	}
}

// TestQuery_join_unqualified_uses_leftmost_source verifies that a join
// table without a handle belongs to the source of the leftmost table, not
// to the active source or to the source of the preceding join table. The
// active source here is a CSV source that has no film_actor table. In the
// cross-source case the preceding join table is also from that CSV source,
// so film_actor resolves only against the leftmost source.
func TestQuery_join_unqualified_uses_leftmost_source(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		in   string
		want int
	}{
		{
			name: "single-source",
			in:   sakila.Duck + `.actor | join(.film_actor, .actor_id) | .first_name`,
			want: sakila.TblFilmActorCount,
		},
		{
			name: "cross-source",
			in: fmt.Sprintf(`%s.actor | join(%s.data, .actor_id) | join(.film_actor, .actor_id) | .film_id`,
				sakila.Duck, sakila.CSVActor),
			want: sakila.TblFilmActorCount,
		},
		{
			// The join follows a row range, so it joins the range's SELECT,
			// read as a subquery. The leftmost table is the one that the
			// subquery reads from. The first five actors have 117 films.
			name: "after-subquery",
			in:   sakila.Duck + `.actor | order_by(.actor_id) | .[0:5] | join(.film_actor, .actor_id) | .actor.first_name`,
			want: 117,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			coll := th.NewCollection(sakila.Duck, sakila.CSVActor)
			_, err := coll.SetActive(sakila.CSVActor, false)
			require.NoError(t, err)

			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			sink := &testh.RecordSink{}
			recw := output.NewRecordWriterAdapter(th.Context, sink)
			require.NoError(t, libsq.ExecSLQ(th.Context, qc, tc.in, recw))
			_, err = recw.Wait()
			require.NoError(t, err)
			require.Len(t, sink.Recs, tc.want)
		})
	}
}

// TestQuery_join_unary_predicate_alias_schema verifies that the unary form of a
// join predicate refers to an aliased table by its bare alias when the table
// has a schema or catalog override. Only the SQL is rendered, so the schema
// doesn't need to exist.
func TestQuery_join_unary_predicate_alias_schema(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		catalog string
		query   string
		want    string
	}{
		{
			name:  "both_aliased",
			query: `.actor:a | join(.film_actor:f, .actor_id)`,
			want: `FROM "chosen"."actor" AS "a" INNER JOIN "chosen"."film_actor" AS "f" ` +
				`ON "a"."actor_id" = "f"."actor_id"`,
		},
		{
			name:  "left_aliased",
			query: `.actor:a | join(.film_actor, .actor_id)`,
			want: `FROM "chosen"."actor" AS "a" INNER JOIN "chosen"."film_actor" ` +
				`ON "a"."actor_id" = "chosen"."film_actor"."actor_id"`,
		},
		{
			name:  "right_aliased",
			query: `.actor | join(.film_actor:f, .actor_id)`,
			want: `FROM "chosen"."actor" INNER JOIN "chosen"."film_actor" AS "f" ` +
				`ON "chosen"."actor"."actor_id" = "f"."actor_id"`,
		},
		{
			name:  "second_join",
			query: `.actor:a | join(.film_actor:f, .actor_id) | join(.film:m, .film_id)`,
			want:  `INNER JOIN "chosen"."film" AS "m" ON "f"."film_id" = "m"."film_id"`,
		},
		{
			name:    "catalog",
			catalog: "cat",
			query:   `.actor:a | join(.film_actor:f, .actor_id)`,
			want: `FROM "cat"."chosen"."actor" AS "a" INNER JOIN "cat"."chosen"."film_actor" AS "f" ` +
				`ON "a"."actor_id" = "f"."actor_id"`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			coll := th.NewCollection(sakila.Duck)
			src, err := coll.Get(sakila.Duck)
			require.NoError(t, err)
			src.Schema = "chosen"
			src.Catalog = tc.catalog

			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			res, err := libsq.SLQ2SQL(th.Context, qc, sakila.Duck+tc.query)
			require.NoError(t, err)
			require.Contains(t, res.SQL, tc.want)
		})
	}
}

// TestQuery_join_unqualified_inherits_leftmost_schema verifies that a join
// table without a handle gets the schema override of the leftmost table's
// source, not that of the active source. Only the SQL is rendered, so the
// schema doesn't need to exist.
func TestQuery_join_unqualified_inherits_leftmost_schema(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	coll := th.NewCollection(sakila.Duck, sakila.CSVActor)
	src, err := coll.Get(sakila.Duck)
	require.NoError(t, err)
	src.Schema = "chosen"
	_, err = coll.SetActive(sakila.CSVActor, false)
	require.NoError(t, err)

	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
	queries := []string{
		`.actor | join(.film_actor, .actor_id) | .first_name`,
		// The join follows a row range, so it joins a subquery.
		`.actor | order_by(.actor_id) | .[0:5] | join(.film_actor, .actor_id) | .actor.first_name`,
	}
	for _, q := range queries {
		res, err := libsq.SLQ2SQL(th.Context, qc, sakila.Duck+q)
		require.NoError(t, err, q)
		require.Contains(t, res.SQL, `"chosen"."actor"`, q)
		require.Contains(t, res.SQL, `"chosen"."film_actor"`, q)
	}
}
