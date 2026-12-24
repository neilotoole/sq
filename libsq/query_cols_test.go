package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
)

//nolint:exhaustive
func TestQuery_cols(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "cols",
			in:      `@sakila | .actor | .first_name, .last_name`,
			wantSQL: `SELECT "first_name", "last_name" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name`, `last_name` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name`, `last_name` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "cols-whitespace-single-col",
			in:      `@sakila | .actor | ."first name"`,
			wantSQL: `SELECT "first name" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first name` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first name` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			skipExec:     true,
		},
		{
			name:    "cols-whitespace-multiple-cols",
			in:      `@sakila | .actor | .actor_id, ."first name", ."last name"`,
			wantSQL: `SELECT "actor_id", "first name", "last name" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `actor_id`, `first name`, `last name` FROM `actor`",
				drivertype.ClickHouse: "SELECT `actor_id`, `first name`, `last name` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			skipExec:     true,
		},
		{
			name:    "table-whitespace",
			in:      `@sakila | ."film actor"`,
			wantSQL: `SELECT * FROM "film actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `film actor`",
				drivertype.ClickHouse: "SELECT * FROM `film actor`",
			},
			skipExec: true,
		},
		{
			name:    "cols-aliases",
			in:      `@sakila | .actor | .first_name:given_name, .last_name:family_name`,
			wantSQL: `SELECT "first_name" AS "given_name", "last_name" AS "family_name" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name` AS `given_name`, `last_name` AS `family_name` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name` AS `given_name`, `last_name` AS `family_name` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "cols-aliases-whitespace",
			in:      `@sakila | .actor | .first_name:"Given Name", .last_name:family_name`,
			wantSQL: `SELECT "first_name" AS "Given Name", "last_name" AS "family_name" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name` AS `Given Name`, `last_name` AS `family_name` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name` AS `Given Name`, `last_name` AS `family_name` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// A reserved word (e.g. :count) used as a column alias is applied,
			// not silently dropped. See issue #646.
			name:    "cols-alias-reserved-word",
			in:      `@sakila | .actor | .first_name:count`,
			wantSQL: `SELECT "first_name" AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name` AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name` AS `count` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// Every keyword can be a bare alias, not only the few that once
			// had a pre-baked token: :sum was a syntax error. See #1880.
			name:    "cols-alias-keyword-where",
			in:      `@sakila | .actor | .first_name:where`,
			wantSQL: `SELECT "first_name" AS "where" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name` AS `where` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name` AS `where` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// An argument reference (the ARG token, e.g. :$x) is not a valid
			// alias and is rejected rather than silently dropped. See #646.
			name:            "cols-alias-arg-rejected",
			in:              `@sakila | .actor | .first_name:$x`,
			wantErr:         true,
			wantErrContains: "alias may not be an argument reference",
		},
		{
			name:    "handle-table/cols",
			in:      `@sakila.actor | .first_name, .last_name`,
			wantSQL: `SELECT "first_name", "last_name" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name`, `last_name` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name`, `last_name` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "cols-select-literal-value",
			in:      `@sakila.actor | .first_name, "xxx", .last_name`,
			wantSQL: `SELECT "first_name", 'xxx' AS "xxx", "last_name" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name`, 'xxx' AS `xxx`, `last_name` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name`, 'xxx' AS `xxx`, `last_name` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "select/literal",
			in:      `@sakila.actor | .first_name, 5`,
			wantSQL: `SELECT "first_name", 5 AS "5" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name`, 5 AS `5` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name`, 5 AS `5` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
