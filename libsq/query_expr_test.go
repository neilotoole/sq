package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// SQL Server accepts predicates in WHERE but not as values. See #1679.
func TestQuery_SQLServerPredicateValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []queryTestCase{
		{
			name: "comparison",
			in:   `@sakila | .rental | where(.rental_id == 1) | .rental_id, .rental_id == 1`,
			wantSQL: `SELECT "rental_id", CAST(CASE WHEN "rental_id" = 1 THEN 1 ` +
				`WHEN NOT ("rental_id" = 1) THEN 0 END AS bit) AS ".rental_id==1"` +
				` FROM "rental" WHERE "rental_id" = 1`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColKind(1, kind.Bool), assertSinkCellValue(0, 1, true)},
		},
		{
			name: "null",
			in: `@sakila | .rental | where(.return_date == null) | ` +
				`.return_date == null:missing, .return_date == .return_date:same | .[0:1]`,
			wantSQL: `SELECT CAST(CASE WHEN "return_date" IS NULL THEN 1 ELSE 0 END AS bit) AS "missing", ` +
				`CAST(CASE WHEN "return_date" = "return_date" THEN 1 ` +
				`WHEN NOT ("return_date" = "return_date") THEN 0 END AS bit) AS "same"` +
				` FROM "rental" WHERE "return_date" IS NULL ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, true), assertSinkCellValue(0, 1, nil)},
		},
		{
			name: "function argument",
			in: `@sakila | .rental | where(.rental_id == 1) | ` +
				`_iif(.rental_id == 1, (.rental_id == 1 || .rental_id == 2) && .return_date != null, false):n`,
			wantSQL: `SELECT iif("rental_id" = 1, CAST(CASE ` +
				`WHEN ("rental_id" = 1 OR "rental_id" = 2) AND "return_date" IS NOT NULL THEN 1 ` +
				`WHEN NOT (("rental_id" = 1 OR "rental_id" = 2) AND "return_date" IS NOT NULL) THEN 0 END AS bit), 0) AS "n"` +
				` FROM "rental" WHERE "rental_id" = 1`,
			wantRecCount: 1,
		},
		{
			// The operand of ! stays a predicate, but !x is itself converted.
			name: "not",
			in:   `@sakila | .rental | where(!(.rental_id > 1)) | !(.rental_id == 1):n`,
			wantSQL: `SELECT CAST(CASE WHEN NOT ("rental_id" = 1) THEN 1 ` +
				`WHEN NOT (NOT ("rental_id" = 1)) THEN 0 END AS bit) AS "n"` +
				` FROM "rental" WHERE NOT ("rental_id" > 1)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColKind(0, kind.Bool), assertSinkCellValue(0, 0, false)},
		},
		{
			name: "null variable",
			in:   `@sakila | .rental | where(.rental_id == 1) | .return_date == $v:n`,
			args: map[string]any{"v": nil},
			wantSQL: `SELECT CAST(CASE WHEN "return_date" IS NULL THEN 1 ELSE 0 END AS bit) AS "n"` +
				` FROM "rental" WHERE "rental_id" = 1`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, false)},
		},
		{
			// As a filter, or the condition of iif, it stays a predicate.
			name: "match function",
			in: `@sakila | .actor | where(startswith(.first_name, "PEN") && .actor_id == 1) | ` +
				`startswith(.first_name, "PEN"):x, !startswith(.first_name, "PEN"):y, ` +
				`_iif(startswith(.first_name, "PEN"), 5, 6):z`,
			wantSQL: `SELECT CAST(CASE WHEN "first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN%' ESCAPE '|' THEN 1 ` +
				`WHEN NOT ("first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN%' ESCAPE '|') THEN 0 END AS bit) AS "x", ` +
				`CAST(CASE WHEN NOT ("first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN%' ESCAPE '|') THEN 1 ` +
				`WHEN NOT (NOT ("first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN%' ESCAPE '|')) THEN 0 END AS bit) AS "y", ` +
				`iif("first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN%' ESCAPE '|', 5, 6) AS "z" ` +
				`FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN%' ESCAPE '|' AND "actor_id" = 1`,
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColKind(0, kind.Bool),
				assertSinkCellValue(0, 0, true),
				assertSinkCellValue(0, 1, false),
				assertSinkCellValue(0, 2, int64(5)),
			},
		},
		{
			// The operand of NOT stays a predicate too.
			name:         "native not/comparison",
			in:           `@sakila | .actor | where(_not(.actor_id == 1))`,
			wantSQL:      `SELECT * FROM "actor" WHERE not("actor_id" = 1)`,
			wantRecCount: sakila.TblActorCount - 1,
		},
		{
			name:         "native not/match function",
			in:           `@sakila | .actor | where(_not((contains(.first_name, "AN"))) && _NOT(.actor_id == 1))`,
			wantRecCount: sakila.TblActorCount - 27,
		},
		{
			name: "native not/iif",
			in: `@sakila | .actor | where(.actor_id == 1) | ` +
				`_iif(_not(contains(.first_name, "AN")), 5, 6):x`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, int64(5))},
		},
		{
			name:         "match function of null",
			in:           `@sakila | .address | where(.address2 == null) | contains(.address2, "x"):x | .[0:1]`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColKind(0, kind.Bool), assertSinkCellValue(0, 0, nil)},
		},
		{
			name: "match function in group_by",
			in: `@sakila | .actor | contains(.first_name, "AN"):x, count:n | ` +
				`group_by(contains(.first_name, "AN")) | order_by(.x)`,
			wantRecCount: 2,
			sinkFns: []SinkTestFunc{
				assertSinkCellValue(0, 0, false), assertSinkCellValue(0, 1, int64(174)),
				assertSinkCellValue(1, 0, true), assertSinkCellValue(1, 1, int64(26)),
			},
		},
	} {
		tc.onlyFor = []drivertype.Type{drivertype.MSSQL}
		t.Run(tc.name, func(t *testing.T) { execQueryTestCase(t, tc) })
	}
}

// SQL Server accepts only a predicate as a condition, not a value such as a bit
// column.
func TestQuery_SQLServerValueCondition(t *testing.T) {
	t.Parallel()
	for _, tc := range []queryTestCase{
		{
			name:         "column",
			in:           `@sakila | .customer | where(.active && .customer_id < 50)`,
			wantSQL:      `SELECT * FROM "customer" WHERE "active" <> 0 AND "customer_id" < 50`,
			wantRecCount: 48,
		},
		{
			// An operand of == isn't a condition, and a comparison is already a
			// predicate.
			name:         "comparison",
			in:           `@sakila | .customer | where(.active == true && !(.customer_id >= 50))`,
			wantSQL:      `SELECT * FROM "customer" WHERE "active" = 1 AND NOT ("customer_id" >= 50)`,
			wantRecCount: 48,
		},
		{
			name:         "parentheses",
			in:           `@sakila | .customer | where((.active))`,
			wantSQL:      `SELECT * FROM "customer" WHERE ("active") <> 0`,
			wantRecCount: 584,
		},
		{
			name:         "literal",
			in:           `@sakila | .customer | where(.customer_id < 50 && true || false)`,
			wantSQL:      `SELECT * FROM "customer" WHERE "customer_id" < 50 AND 1 <> 0 OR 0 <> 0`,
			wantRecCount: 49,
		},
		{
			name:         "literal alone",
			in:           `@sakila | .customer | where(true)`,
			wantSQL:      `SELECT * FROM "customer" WHERE 1 <> 0`,
			wantRecCount: 599,
		},
		{
			name:         "variable",
			in:           `@sakila | .customer | where(.customer_id < 50 && $v)`,
			args:         map[string]any{"v": true},
			wantSQL:      `SELECT * FROM "customer" WHERE "customer_id" < 50 AND 1 <> 0`,
			wantRecCount: 49,
		},
		{
			// A null is unknown, so neither the condition nor its negation is true.
			name:         "null",
			in:           `@sakila | .customer | where(!(.customer_id < 50 && $v) && .customer_id < 60)`,
			args:         map[string]any{"v": nil},
			wantRecCount: 10,
		},
		{
			name: "arithmetic",
			in:   `@sakila | .customer | where(.customer_id - 1 && (.customer_id - 2) && .customer_id < 50)`,
			wantSQL: `SELECT * FROM "customer" WHERE ("customer_id"-1) <> 0 ` +
				`AND ("customer_id"-2) <> 0 AND "customer_id" < 50`,
			wantRecCount: 47,
		},
		{
			// It's passed to the database as it is, because it may be a predicate.
			name:         "native function",
			in:           `@sakila | .customer | where(_not(.customer_id == 1) && .active)`,
			wantSQL:      `SELECT * FROM "customer" WHERE not("customer_id" = 1) AND "active" <> 0`,
			wantRecCount: 583,
		},
		{
			name: "result column",
			in:   `@sakila | .customer | where(.customer_id == 1) | .active && .store_id:x`,
			wantSQL: `SELECT CAST(CASE WHEN "active" <> 0 AND "store_id" <> 0 THEN 1 ` +
				`WHEN NOT ("active" <> 0 AND "store_id" <> 0) THEN 0 END AS bit) AS "x" ` +
				`FROM "customer" WHERE "customer_id" = 1`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColKind(0, kind.Bool), assertSinkCellValue(0, 0, true)},
		},
		{
			name: "join",
			in: `@sakila | .customer | join(.address, ` +
				`.customer.address_id == .address.address_id && .customer.active) | .customer.customer_id`,
			wantRecCount: 584,
		},
		{
			name:         "having",
			in:           `@sakila | .customer | .store_id, count:n | group_by(.store_id) | having(.store_id && .store_id < 2)`,
			wantRecCount: 1,
		},
	} {
		tc.onlyFor = []drivertype.Type{drivertype.MSSQL}
		t.Run(tc.name, func(t *testing.T) { execQueryTestCase(t, tc) })
	}
}

//nolint:exhaustive
func TestQuery_expr_where(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "literal/string",
			in:      `@sakila | .actor | where(.first_name == "TOM")`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" = 'TOM'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` = 'TOM'",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` = 'TOM'",
			},
			wantRecCount: 2,
		},
		{
			name:    "literal/two-strings",
			in:      `@sakila | .actor | where(.first_name == "TOM" && .last_name == "MIRANDA")`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" = 'TOM' AND "last_name" = 'MIRANDA'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` = 'TOM' AND `last_name` = 'MIRANDA'",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` = 'TOM' AND `last_name` = 'MIRANDA'",
			},
			wantRecCount: 1,
		},
		{
			name:    "literal/integer",
			in:      `@sakila | .actor | where(.actor_id == 1)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" = 1`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` = 1",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` = 1",
			},
			wantRecCount: 1,
		},
		{
			name:    "is_null",
			in:      `@sakila | .address | where(.postal_code == null)`,
			wantSQL: `SELECT * FROM "address" WHERE "postal_code" IS NULL`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `address` WHERE `postal_code` IS NULL",
				drivertype.ClickHouse: "SELECT * FROM `address` WHERE `postal_code` IS NULL",
			},
			wantRecCount: 4,
			// skipExec because mysql sakila db doesn't have the same null values.
			// This is a bug in the dataset.
			skipExec: true,
		},
		{
			name:    "is_not_null",
			in:      `@sakila | .address | where(.postal_code != null)`,
			wantSQL: `SELECT * FROM "address" WHERE "postal_code" IS NOT NULL`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `address` WHERE `postal_code` IS NOT NULL",
				drivertype.ClickHouse: "SELECT * FROM `address` WHERE `postal_code` IS NOT NULL",
			},
			wantRecCount: 599,
			// skipExec because mysql sakila db doesn't have the same null values.
			// This is a bug in the dataset.
			skipExec: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive
func TestQuery_expr_literal(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "table/col_and_literal",
			in:      `@sakila | .actor | .first_name, 1`,
			wantSQL: `SELECT "first_name", 1 AS "1" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name`, 1 AS `1` FROM `actor`",
				drivertype.ClickHouse: "SELECT `first_name`, 1 AS `1` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkColInt(1, 1)},
		},
		{
			name:    "table/literal",
			in:      `@sakila | .actor | 1`,
			wantSQL: `SELECT 1 AS "1" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1 AS `1` FROM `actor`",
				drivertype.ClickHouse: "SELECT 1 AS `1` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 1)},
		},
		{
			name:    "no-table/literal",
			in:      `@sakila | 1`,
			wantSQL: `SELECT 1 AS "1"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1 AS `1`",
				drivertype.ClickHouse: "SELECT 1 AS `1`",
				drivertype.Oracle:     `SELECT 1 AS "1" FROM DUAL`,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 1)},
		},
		{
			name:    "no-table/literal_addition",
			in:      `@sakila | 1+1`,
			wantSQL: `SELECT 1+1 AS "1+1"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1+1 AS `1+1`",
				drivertype.ClickHouse: "SELECT 1+1 AS `1+1`",
				drivertype.Oracle:     `SELECT 1+1 AS "1+1" FROM DUAL`,
			},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 2)},
		},
		{
			name:    "table/literal_parens",
			in:      `@sakila | .actor | (1)`,
			wantSQL: `SELECT (1) AS "(1)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (1) AS `(1)` FROM `actor`",
				drivertype.ClickHouse: "SELECT (1) AS `(1)` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 1)},
		},
		{
			name:    "table/addition",
			in:      `@sakila | .actor | 1+2`,
			wantSQL: `SELECT 1+2 AS "1+2" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1+2 AS `1+2` FROM `actor`",
				drivertype.ClickHouse: "SELECT 1+2 AS `1+2` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 3)},
		},
		{
			name:    "table/addition_whitespace",
			in:      `@sakila | .actor | 1+ 2 +  3`,
			wantSQL: `SELECT 1+2+3 AS "1+2+3" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1+2+3 AS `1+2+3` FROM `actor`",
				drivertype.ClickHouse: "SELECT 1+2+3 AS `1+2+3` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 6)},
		},
		{
			name:    "table/math_parens",
			in:      `@sakila | .actor | ((2+2) *  3)`,
			wantSQL: `SELECT ((2+2)*3) AS "((2+2)*3)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT ((2+2)*3) AS `((2+2)*3)` FROM `actor`",
				drivertype.ClickHouse: "SELECT ((2+2)*3) AS `((2+2)*3)` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns:      []SinkTestFunc{assertSinkColInt(0, 12)},
		},
		{
			name:    "table/literal_alias",
			in:      `@sakila | .actor | 1:total`,
			wantSQL: `SELECT 1 AS "total" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT 1 AS `total` FROM `actor`",
				drivertype.ClickHouse: "SELECT 1 AS `total` FROM `actor`",
			},
			wantRecCount: sakila.TblActorCount,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "total"),
				assertSinkColInt(0, 1),
			},
		},
		{
			name:    "table/addition_alias",
			in:      `@sakila | .actor | (1+2):total`,
			wantSQL: `SELECT (1+2) AS "total" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (1+2) AS `total` FROM `actor`",
				drivertype.ClickHouse: "SELECT (1+2) AS `total` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, 3),
				assertSinkColName(0, "total"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// A reserved word as an expression alias is applied, and the
			// expression is no longer mangled into the alias. See issue #646.
			name:    "table/addition_alias_reserved_word",
			in:      `@sakila | .actor | (1+2):count`,
			wantSQL: `SELECT (1+2) AS "count" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (1+2) AS `count` FROM `actor`",
				drivertype.ClickHouse: "SELECT (1+2) AS `count` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, 3),
				assertSinkColName(0, "count"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// The lexer doesn't include the sign in a number token: -1 is unary
			// minus applied to 1, which the parser folds into a literal. See #1497.
			name:    "literal/negative-integer",
			in:      `@sakila | .actor | where(.actor_id > -1)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" > -1`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` > -1",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` > -1",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "literal/negative-float",
			in:      `@sakila | .actor | where(.actor_id > -1.5)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" > -1.5`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` > -1.5",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` > -1.5",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "literal/negative-exponent",
			in:      `@sakila | .actor | where(.actor_id > -3e4)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" > -3e4`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` > -3e4",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` > -3e4",
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// Without whitespace, "-1" must still lex as the subtraction
			// operator followed by 1, not as the literal -1. See #1497.
			name:    "subtraction/no-whitespace",
			in:      `@sakila | .actor | where(.actor_id-1 == 0)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id"-1 = 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id`-1 = 0",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id`-1 = 0",
			},
			wantRecCount: 1,
		},
		{
			// Constant operands: Sakila's actor_id is unsigned on MySQL, where
			// actor_id*-1 is out of range.
			name:    "multiplication/negative-operand",
			in:      `@sakila | .actor | (2*-1):n`,
			wantSQL: `SELECT (2*(-1)) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (2*(-1)) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT (2*(-1)) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, -2),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// "2--1" would start a SQL comment, so the renderer separates the
			// two minus signs. See #1530.
			name:    "subtraction/negative-operand",
			in:      `@sakila | .actor | (2 - -1):n`,
			wantSQL: `SELECT (2- -1) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (2- -1) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT (2- -1) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, 3),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "subtraction/negative-operand-no-whitespace",
			in:      `@sakila | .actor | (2--1):n`,
			wantSQL: `SELECT (2- -1) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (2- -1) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT (2- -1) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, 3),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "subtraction/negative-operand-spaced",
			in:      `@sakila | .actor | (2 - - 1):n`,
			wantSQL: `SELECT (2- -1) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (2- -1) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT (2- -1) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, 3),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// Unary minus on an expression, not just a number literal.
			name:    "unary-minus/parens",
			in:      `@sakila | .actor | -(2*3):n`,
			wantSQL: `SELECT -(2*3) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT -(2*3) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT -(2*3) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, -6),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "unary-minus/spaced-parens",
			in:      `@sakila | .actor | - (2*3):n`,
			wantSQL: `SELECT -(2*3) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT -(2*3) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT -(2*3) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, -6),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "unary-plus/parens",
			in:      `@sakila | .actor | +(2*3):n`,
			wantSQL: `SELECT +(2*3) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT +(2*3) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT +(2*3) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, 6),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// Oracle rejects consecutive signs, so the operand is parenthesized.
			// The result type varies (MySQL returns a DECIMAL), so only the SQL
			// and record count are checked.
			name:    "unary-minus/double",
			in:      `@sakila | .actor | - -(2*3):n`,
			wantSQL: `SELECT -(-(2*3)) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT -(-(2*3)) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT -(-(2*3)) AS `n` FROM `actor`",
			},
			sinkFns:      []SinkTestFunc{assertSinkColName(0, "n")},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "unary-minus/negative-literal",
			in:      `@sakila | .actor | - -1:n`,
			wantSQL: `SELECT -(-1) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT -(-1) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT -(-1) AS `n` FROM `actor`",
			},
			sinkFns:      []SinkTestFunc{assertSinkColName(0, "n")},
			wantRecCount: sakila.TblActorCount,
		},
		{
			name:    "unary-minus/subtract",
			in:      `@sakila | .actor | (1 - -(2*3)):n`,
			wantSQL: `SELECT (1- -(2*3)) AS "n" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT (1- -(2*3)) AS `n` FROM `actor`",
				drivertype.ClickHouse: "SELECT (1- -(2*3)) AS `n` FROM `actor`",
			},
			sinkFns: []SinkTestFunc{
				assertSinkColInt(0, 7),
				assertSinkColName(0, "n"),
			},
			wantRecCount: sakila.TblActorCount,
		},
		{
			// rental_rate is signed on every engine; actor_id is unsigned on MySQL.
			name:    "unary-minus/selector-where",
			in:      `@sakila | .film | where(-.rental_rate < 0)`,
			wantSQL: `SELECT * FROM "film" WHERE -"rental_rate" < 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `film` WHERE -`rental_rate` < 0",
				drivertype.ClickHouse: "SELECT * FROM `film` WHERE -`rental_rate` < 0",
			},
			wantRecCount: sakila.TblFilmCount,
		},
		{
			name:    "unary-minus/func-arg",
			in:      `@sakila | .film | max(-.rental_rate):n`,
			wantSQL: `SELECT max(-"rental_rate") AS "n" FROM "film"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT max(-`rental_rate`) AS `n` FROM `film`",
				drivertype.ClickHouse: "SELECT max(-`rental_rate`) AS `n` FROM `film`",
			},
			wantRecCount: 1,
		},
		{
			name:    "unary-minus/func",
			in:      `@sakila | .film | -max(.rental_rate):n`,
			wantSQL: `SELECT -max("rental_rate") AS "n" FROM "film"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT -max(`rental_rate`) AS `n` FROM `film`",
				drivertype.ClickHouse: "SELECT -max(`rental_rate`) AS `n` FROM `film`",
			},
			wantRecCount: 1,
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.name), func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_oracle_fractionalNumber guards #844 end-to-end: on Oracle a computed
// NUMBER with a fractional value (here, division) must surface as a decimal rather
// than crash an int64 scan. Oracle-only because division semantics and the result
// type differ across drivers (#838), so a cross-driver value assertion is not
// meaningful; the integer-division drivers would truncate to 7, not 7.25.
func TestQuery_oracle_fractionalNumber(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:         "division",
			in:           `@sakila | .actor | where(.actor_id == 58) | (.actor_id / 8)`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColDecimal(0, "7.25", nil)},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_expr_unary_not verifies that the unary operators ! and ~ work on
// each database, including those without a ~ operator. See #1546.
//
//nolint:exhaustive
func TestQuery_expr_unary_not(t *testing.T) {
	t.Parallel()

	// signedNot is the drivers for which ~x is negative for a positive x.
	signedNot := []drivertype.Type{
		drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg, drivertype.MySQL,
		drivertype.MSSQL, drivertype.Oracle, drivertype.Databricks, drivertype.BigQuery,
		drivertype.Cassandra,
	}

	testCases := []queryTestCase{
		{
			name:    "logical/comparison",
			in:      `@sakila | .actor | where(!(.actor_id > 2))`,
			wantSQL: `SELECT * FROM "actor" WHERE NOT ("actor_id" > 2)`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE NOT (`actor_id` > 2)",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE NOT (`actor_id` > 2)",
			},
			wantRecCount: 2,
		},
		{
			name:    "logical/and",
			in:      `@sakila | .actor | where(.actor_id < 3 && !(.first_name == "NICK"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" < 3 AND NOT ("first_name" = 'NICK')`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` < 3 AND NOT (`first_name` = 'NICK')",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` < 3 AND NOT (`first_name` = 'NICK')",
			},
			wantRecCount: 1,
		},
		{
			// There's no .actor.is_alive: see TestQuery_expr_where_bool.
			name:    "logical/column",
			in:      `@sakila | .actor | where(!.is_alive)`,
			wantSQL: `SELECT * FROM "actor" WHERE NOT ("is_alive")`,
			override: driverMap{
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE ("is_alive") = 0`,
				drivertype.Oracle:     `SELECT * FROM "ACTOR" WHERE ("IS_ALIVE") = 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE NOT (`is_alive`)",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE NOT (`is_alive`)",
			},
			skipExec: true,
		},
		{
			name:         "logical/column_exec",
			in:           `@sakila | .customer | where(!.active)`,
			wantRecCount: 15,
		},
		{
			// On ClickHouse, ~x is unsigned if x is. ~(~x) is x either way.
			name:    "bitwise/double",
			in:      `@sakila | .actor | where(~(~.actor_id) == 100)`,
			wantSQL: `SELECT * FROM "actor" WHERE (~(~"actor_id")) = 100`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE (CAST(~((CAST(~(`actor_id`) AS SIGNED))) AS SIGNED)) = 100",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE (bitNot((bitNot(`actor_id`)))) = 100",
				drivertype.Oracle:     `SELECT * FROM "ACTOR" WHERE (-((-("ACTOR_ID")-1))-1) = 100`,
			},
			wantRecCount: 1,
		},
		{
			// MySQL's own ~ returns an unsigned integer, which never equals
			// a negative number.
			name:         "bitwise/negative",
			in:           `@sakila | .actor | where(~.actor_id == -101)`,
			onlyFor:      signedNot,
			wantRecCount: 1,
		},
		{
			// With an unsigned ~, MySQL fails: the sum is out of range.
			name:         "bitwise/arithmetic",
			in:           `@sakila | .actor | where(~.actor_id + 2 == 0)`,
			onlyFor:      signedNot,
			wantRecCount: 1,
		},
		{
			// In ClickHouse, actor_id is a UInt16.
			name:         "bitwise/unsigned",
			in:           `@sakila | .actor | where(~.actor_id == 65434)`,
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 1,
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.name), func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive
func TestQuery_expr_where_bool(t *testing.T) {
	t.Parallel()
	// Note that there's no actual field .actor.is_alive, thus we're only testing
	// the query rendering, so skipExec=true. Unfortunately sakila doesn't have
	// a table with a bool column, so it's not trivial to test the query execution
	// given this test harness.
	testCases := []queryTestCase{
		{
			name:    "true",
			in:      `@sakila | .actor | where(.is_alive == true)`,
			wantSQL: `SELECT * FROM "actor" WHERE "is_alive" = true`,
			override: driverMap{
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "is_alive" = 1`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `is_alive` = true",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `is_alive` = true",
			},
			skipExec: true,
		},
		{
			name:    "false",
			in:      `@sakila | .actor | where(.is_alive == false)`,
			wantSQL: `SELECT * FROM "actor" WHERE "is_alive" = false`,
			override: driverMap{
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "is_alive" = 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `is_alive` = false",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `is_alive` = false",
			},
			skipExec: true,
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.name), func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
