package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
)

//nolint:exhaustive
func TestQuery_count(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "alias",
			in:      `@sakila | .actor | count:quantity`,
			wantSQL: `SELECT count(*) AS "quantity" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `quantity` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `quantity` FROM `actor`",
			},
			wantRecCount: 1,
			// count() must surface as int64 on every driver, including Oracle,
			// where the result is pinned to kind.Int (Renderer.FunctionResultKinds)
			// so it does not regress to a decimal string. See #844.
			sinkFns: []SinkTestFunc{assertSinkCellValue(0, 0, int64(sakila.TblActorCount))},
		},
		{
			name:    "count-same-alias",
			in:      `@sakila | .actor | count:count`,
			wantSQL: `SELECT count(*) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			name:    "whitespace-col",
			in:      `@sakila | .actor | count(."first name")`,
			wantSQL: `SELECT count("first name") FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(`first name`) FROM `actor`",
				drivertype.ClickHouse: "SELECT count(`first name`) FROM `actor`",
			},
			skipExec: true,
		},
		{
			name:    "select-handle-table",
			in:      `@sakila.actor | count`,
			wantSQL: `SELECT count(*) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			name:    "select-handle-table-ws-selector",
			in:      `@sakila.actor | count(."first name")`,
			wantSQL: `SELECT count("first name") FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(`first name`) FROM `actor`",
				drivertype.ClickHouse: "SELECT count(`first name`) FROM `actor`",
			},
			skipExec: true,
		},
		{
			name: "no-parens-no-args-with-alias-unique",
			// Test that the count:ALIAS form can handle the alias
			// being a reserved word (unique).
			in:      `@sakila | .actor | count:unique`,
			wantSQL: `SELECT count(*) AS "unique" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `unique` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `unique` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			name:    "no-parens-no-args-with-alias-arbitrary",
			in:      `@sakila | .actor | count:something_123`,
			wantSQL: `SELECT count(*) AS "something_123" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `something_123` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `something_123` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			name:    "parens-no-args",
			in:      `@sakila | .actor | count()`,
			wantSQL: `SELECT count(*) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			name:    "star",
			in:      `@sakila | .actor | count(*)`,
			wantSQL: `SELECT count(*) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM `actor`",
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(sakila.TblActorCount))},
		},
		{
			name:    "star-alias",
			in:      `@sakila | .actor | count(*):quantity`,
			wantSQL: `SELECT count(*) AS "quantity" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `quantity` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `quantity` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			// A proprietary function may take '*'.
			name:    "proprietary-star",
			in:      `@sakila | .actor | _count(*)`,
			wantSQL: `SELECT count(*) AS "count(*)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count(*)` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count(*)` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			// A portable function other than count may not.
			name:            "error-star-sum",
			in:              `@sakila | .actor | sum(*)`,
			wantErrContains: "unexpected '*'",
		},
		{
			name:    "single-selector",
			in:      `@sakila | .actor | count(.first_name)`,
			wantSQL: `SELECT count("first_name") FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(`first_name`) FROM `actor`",
				drivertype.ClickHouse: "SELECT count(`first_name`) FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			name:    "error-multiple-selector",
			in:      `@sakila | .actor | count(.first_name, .last_name)`,
			wantErr: true, // Only a single selector is permitted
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
			// The actor table has 128 distinct first names.
			sinkFns: []SinkTestFunc{assertSinkCellValue(0, 0, int64(128))},
		},
		{
			name:    "count_unique/alias",
			in:      `@sakila | .actor | count_unique(.first_name):names`,
			wantSQL: `SELECT count(DISTINCT "first_name") AS "names" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(DISTINCT `first_name`) AS `names` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(DISTINCT `first_name`) AS `names` FROM `actor`",
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(128))},
		},
		{
			name: "count_unique/group_by",
			in:   `@sakila | .actor | .first_name, count_unique(.last_name):n | group_by(.first_name)`,
			wantSQL: `SELECT "first_name", count(DISTINCT "last_name") AS "n" FROM "actor" ` +
				`GROUP BY "first_name"`,
			override: driverMap{
				drivertype.MySQL: "SELECT `first_name`, count(DISTINCT `last_name`) AS `n` FROM `actor` " +
					"GROUP BY `first_name`",
				drivertype.ClickHouse: "SELECT `first_name`, count(DISTINCT `last_name`) AS `n` FROM `actor` " +
					"GROUP BY `first_name`",
			},
			wantRecCount: 128,
		},
		{
			name:            "count_unique/error-no-parens",
			in:              `@sakila | .actor | count_unique`,
			wantErrContains: "unexpected end of input",
		},
		{
			name:            "count_unique/error-no-args",
			in:              `@sakila | .actor | count_unique()`,
			wantErrContains: "unexpected ')'",
		},
		{
			name:            "count_unique/error-star",
			in:              `@sakila | .actor | count_unique(*)`,
			wantErrContains: "unexpected '*'",
		},
		{
			name:            "count_unique/error-multiple-selector",
			in:              `@sakila | .actor | count_unique(.first_name, .last_name)`,
			wantErrContains: "unexpected ','",
		},
		{
			name:    "count/no-parens-no-args",
			in:      `@sakila | .actor | count`,
			wantSQL: `SELECT count(*) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM `actor`",
			},
			wantRecCount: 1,
		},
		{
			name: "count/no-parens-no-args-with-alias-count",
			// Test that the count:ALIAS form can handle the alias
			// being a reserved word (count).
			in:      `@sakila | .actor | count:count`,
			wantSQL: `SELECT count(*) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT count(*) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT count(*) AS `count` FROM `actor`",
			},
			wantRecCount: 1,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
