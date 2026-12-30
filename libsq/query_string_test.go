package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/samber/lo"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestQuery_string_backslashes(t *testing.T) { //nolint:tparallel // execQueryTestCase calls t.Parallel.
	t.Parallel()
	const join = "CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), "
	const mysqlFrom = "SELECT * FROM (SELECT " + join + "'C:', 'Books', SPACE(0))" +
		" AS `path` FROM `actor` LIMIT 1 OFFSET 0) `actor` WHERE "
	const clickHouseFrom = "SELECT * FROM (SELECT 'C:\\\\Books\\\\'" +
		" AS `path` FROM `actor` LIMIT 1 OFFSET 0) `actor` WHERE "
	const fixture = `@sakila.actor | .[0] | "C:\\Books\\":path | where(`
	const col = "`actor`.`path`"

	testCases := []struct {
		fn, pattern, mysql, clickhouse string
	}{
		{
			"contains", `"\\Books"`, col + " LIKE BINARY " + join + "'%', 'Books%') ESCAPE '|'",
			"position(" + col + ", '\\\\Books') > 0",
		},
		{
			"startswith", `"C:\\"`, col + " LIKE BINARY " + join + "'C:', '%') ESCAPE '|'",
			"startsWith(" + col + ", 'C:\\\\')",
		},
		{
			"endswith", `"Books\\"`, col + " LIKE BINARY " + join + "'%Books', SPACE(0)) ESCAPE '|'",
			"endsWith(" + col + ", 'Books\\\\')",
		},
		{
			"icontains", `"\\books"`, "LOWER(" + col + ") LIKE LOWER(" + join + "'%', 'books%')) ESCAPE '|'",
			"positionCaseInsensitive(" + col + ", '\\\\books') > 0",
		},
		{
			"istartswith", `"c:\\"`, "LOWER(" + col + ") LIKE LOWER(" + join + "'c:', '%')) ESCAPE '|'",
			"startsWith(lower(" + col + "), lower('c:\\\\'))",
		},
		{
			"iendswith", `"books\\"`, "LOWER(" + col + ") LIKE LOWER(" + join + "'%books', SPACE(0))) ESCAPE '|'",
			"endsWith(lower(" + col + "), lower('books\\\\'))",
		},
		// MySQL and MariaDB accept a trailing backslash in a LIKE pattern in both modes.
		{"like", `"C:%\\"`, col + " LIKE BINARY " + join + "'C:%', SPACE(0))", ""},
		{"ilike", `"c:%\\"`, "LOWER(" + col + ") LIKE LOWER(" + join + "'c:%', SPACE(0)))", ""},
		// ClickHouse requires two backslashes in the pattern to match a single backslash.
		{"like", `"C:%\\\\"`, "", col + " LIKE 'C:%\\\\\\\\'"},
		{"ilike", `"c:%\\\\"`, "", col + " ILIKE 'c:%\\\\\\\\'"},
	}
	for _, tc := range testCases {
		t.Run(tc.fn, func(t *testing.T) {
			overrides := make(driverMap)
			var drivers []drivertype.Type
			if tc.mysql != "" {
				overrides[drivertype.MySQL] = mysqlFrom + tc.mysql
				drivers = append(drivers, drivertype.MySQL)
			}
			if tc.clickhouse != "" {
				overrides[drivertype.ClickHouse] = clickHouseFrom + tc.clickhouse
				drivers = append(drivers, drivertype.ClickHouse)
			}
			execQueryTestCase(t, queryTestCase{
				in:           fixture + tc.fn + `(.path, ` + tc.pattern + `))`,
				onlyFor:      drivers,
				override:     overrides,
				wantRecCount: 1,
				sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 0, `C:\Books\`)},
			})
		})
	}
}

// BigQuery has no LIKE ... ESCAPE, so contains(), startswith(), endswith() and
// their case-insensitive forms have BigQuery overrides, here and in the tests
// below: they render as STRPOS, STARTS_WITH and ENDS_WITH, whose text needs no
// LIKE escapes.
//
//nolint:exhaustive,lll
func TestQuery_string_contains(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Case-sensitive: uppercase 'AN' matches several sakila first_names
			// (ANGELA, ANGELINA, DAN, EVAN, ...). We assert SQL shape; row count
			// is asserted by the case-sensitive-pair tests below.
			name:    "contains/basic",
			in:      `@sakila | .actor | where(contains(.first_name, "AN"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%AN%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", 'AN') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%AN%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%AN%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, 'AN') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, 'AN') > 0",
			},
			skipExec: true,
		},
		{
			// Pair test: uppercase pattern matches both ANGELA rows in sakila
			// (ANGELA HUDSON, ANGELA WITHERSPOON).
			name:    "contains/case-sensitive-uppercase",
			in:      `@sakila | .actor | where(contains(.first_name, "ANGELA"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%ANGELA%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", 'ANGELA') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%ANGELA%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%ANGELA%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, 'ANGELA') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, 'ANGELA') > 0",
			},
			wantRecCount: 2,
		},
		{
			// Pair test: lowercase pattern matches zero rows on all drivers
			// because sakila first_names are stored UPPERCASE. This is the
			// behavioral assertion that proves case sensitivity.
			name:    "contains/case-sensitive-lowercase-no-match",
			in:      `@sakila | .actor | where(contains(.first_name, "angela"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%angela%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", 'angela') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%angela%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%angela%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, 'angela') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, 'angela') > 0",
			},
			wantRecCount: 0,
		},
		{
			name:    "contains/escapes-percent",
			in:      `@sakila | .actor | where(contains(.first_name, "50%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%50|%%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", '50%') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%50|%%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%50|%%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, '50%') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, '50%') > 0",
			},
			wantRecCount: 0,
		},
		{
			name:    "contains/escapes-underscore",
			in:      `@sakila | .actor | where(contains(.first_name, "a_b"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%a|_b%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", 'a_b') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%a|_b%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%a|_b%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, 'a_b') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, 'a_b') > 0",
			},
			wantRecCount: 0,
		},
		{
			name:    "contains/escapes-pipe",
			in:      `@sakila | .actor | where(contains(.first_name, "a|b"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%a||b%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", 'a|b') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%a||b%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%a||b%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, 'a|b') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, 'a|b') > 0",
			},
			wantRecCount: 0,
		},
		{
			name:    "contains/escapes-single-quote",
			in:      `@sakila | .actor | where(contains(.last_name, "O'B"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "last_name" LIKE '%O''B%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("last_name", 'O''B') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `last_name` LIKE BINARY '%O''B%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_BIN2 LIKE '%O''B%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`last_name`, 'O''B') > 0",
				drivertype.Databricks: "SELECT * FROM `actor` WHERE `last_name` LIKE '%O\\'B%' ESCAPE '|'",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`last_name`, 'O\\'B') > 0",
			},
			wantRecCount: 0,
		},
		{
			// SLQ STRING tokens support JSON-style backslash escapes (see
			// grammar/SLQ.g4 STRING/ESC). The renderer decodes them via
			// unquoteLiteral so `"\n"` is a real newline in the search
			// pattern, not the two characters `\` + `n`. Sakila first_names
			// contain no embedded newlines, so the count is 0.
			name:    "contains/decodes-newline-escape",
			in:      `@sakila | .actor | where(contains(.first_name, "a\nb"))`,
			wantSQL: "SELECT * FROM \"actor\" WHERE \"first_name\" LIKE '%a\nb%' ESCAPE '|'",
			override: driverMap{
				drivertype.SQLite:     "SELECT * FROM \"actor\" WHERE instr(\"first_name\", 'a\nb') > 0",
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%a\nb%' ESCAPE '|'",
				drivertype.MSSQL:      "SELECT * FROM \"actor\" WHERE \"first_name\" COLLATE Latin1_General_BIN2 LIKE '%a\nb%' ESCAPE '|'",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, 'a\nb') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, 'a\\nb') > 0",
			},
			wantRecCount: 0,
		},
		{
			// Empty pattern matches every non-NULL row on all drivers.
			// SQLite's instr-based path already returns this naturally:
			// instr(col, '') = 1, so the `> 0` test is true for any
			// non-NULL row. Tested here to lock in the cross-driver
			// invariant alongside startswith/endswith.
			name:    "contains/empty-pattern-matches-all",
			in:      `@sakila | .actor | where(contains(.first_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%%' ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" LIKE '%%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", '') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, '') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE LENGTH(`first_name`) >= 0",
			},
			wantRecCount: 200,
		},
		{
			// SQL Server's LIKE treats `[...]` as a character-class
			// wildcard (e.g. `[A-Z]` matches any uppercase letter). The
			// SQL Server renderer escapes `[` and `]` so the literal
			// substring semantics hold. Sakila first_names contain no
			// literal `[A-Z]` substring, so the expected count is 0; if
			// bracket escaping regressed, this query would match every
			// row whose first_name has an uppercase letter (all 200).
			name:    "contains/sqlserver-bracket-class-is-literal",
			in:      `@sakila | .actor | where(contains(.first_name, "[A-Z]"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%[A-Z]%' ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" LIKE '%[A-Z]%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE instr("first_name", '[A-Z]') > 0`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%[A-Z]%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%|[A-Z|]%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE position(`first_name`, '[A-Z]') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(`first_name`, '[A-Z]') > 0",
			},
			wantRecCount: 0,
		},
		{
			name:            "contains/wrong-arg-count",
			in:              `@sakila | .actor | where(contains(.first_name))`,
			wantErrContains: "contains() requires exactly 2 arguments",
		},
		{
			// The contains family rejects an unquoted (numeric) literal RHS:
			// 42 is a *ast.LiteralNode, but unquoteLiteral reports
			// wasQuoted == false, so ParseLikeArgs hits its quoted-literal
			// branch (distinct from the non-literal branch the cases below
			// cover). Mirrors like/numeric-rhs-rejected; without it the
			// contains family's wasQuoted guard is otherwise untested.
			name:            "contains/numeric-rhs-rejected",
			in:              `@sakila | .actor | where(contains(.first_name, 42))`,
			wantErrContains: "contains() second argument must be a quoted string or a variable, got: ",
		},
		{
			// ParseLikeArgs is shared by all six contains-family functions
			// (contains/startswith/endswith and their i-variants), so the
			// contains RHS rejection tests guard the literal dispatch for
			// the whole family. like / ilike use ParseLikePatternArgs and
			// are pinned separately under TestQuery_string_like.
			name:            "contains/non-literal-pattern",
			in:              `@sakila | .actor | where(contains(.first_name, .last_name))`,
			wantErrContains: "contains() second argument must be a quoted string or a variable, got: .last_name",
		},
		{
			// #640: a 1-arg function around the RHS is no longer
			// silently walked through. With `max(.last_name)` here the
			// inner leaf is itself non-literal, so the user-visible
			// error message is the same pre- and post-#640 — what
			// changed is the dispatch path (pre-#640 the type assertion
			// failed on `.last_name`; post-#640 it fails on the FuncNode
			// itself because unwrapExpr stops there). The genuinely
			// silent-strip case is when the inner leaf IS a literal —
			// pinned separately by `contains/function-wrapped-literal-rhs-rejected`.
			name:            "contains/function-wrapped-rhs-rejected",
			in:              `@sakila | .actor | where(contains(.first_name, max(.last_name)))`,
			wantErrContains: "contains() second argument must be a quoted string or a variable, got: max(.last_name)",
		},
		{
			// #640: the canonical silent-strip pre-fix case. Pre-fix a
			// 1-arg function around a string literal was walked through
			// and the inner literal silently accepted — so
			// `contains(.first_name, _strftime("X"))` would have
			// rendered as `... LIKE '%X%' ESCAPE '|'` as if the user
			// had typed `contains(.first_name, "X")`. Post-#640
			// unwrapExpr stops at the FuncNode and the literal type
			// assertion fails. Uses a SLQ PROPRIETARY_FUNC_NAME (which
			// the grammar admits without arity gating) so a real
			// 1-arg-function-over-literal input is reachable.
			name:            "contains/function-wrapped-literal-rhs-rejected",
			in:              `@sakila | .actor | where(contains(.first_name, _strftime("X")))`,
			wantErrContains: "contains() second argument must be a quoted string or a variable, got: _strftime(",
		},
		{
			// #640: a 1-arg function around the column LHS is no longer
			// silently stripped. parseLikeColArg is shared across all 8
			// like-family functions, so this single test guards the LHS
			// dispatch for contains/startswith/endswith and their
			// i-variants, plus like/ilike.
			name:            "contains/function-wrapped-lhs-rejected",
			in:              `@sakila | .actor | where(contains(max(.first_name), "X"))`,
			wantErrContains: "contains() first argument must be a column, got: max(.first_name)",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_string_startswith(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Pair test: uppercase prefix "GU" matches 3 sakila last_names
			// (GUINESS, GUARDINO, GUERIN). Executed to prove the renderer
			// actually matches non-empty prefixes — without a row-count
			// assertion, a renderer that never matched any prefix would
			// still pass the lowercase no-match case below.
			name:    "startswith/basic-uppercase",
			in:      `@sakila | .actor | where(startswith(.last_name, "GU"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "last_name" LIKE 'GU%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE substr("last_name", 1, 2) = 'GU'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `last_name` LIKE BINARY 'GU%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_BIN2 LIKE 'GU%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE startsWith(`last_name`, 'GU')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STARTS_WITH(`last_name`, 'GU')",
			},
			wantRecCount: 3,
		},
		{
			name:    "startswith/case-sensitive-lowercase-no-match",
			in:      `@sakila | .actor | where(startswith(.last_name, "gu"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "last_name" LIKE 'gu%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE substr("last_name", 1, 2) = 'gu'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `last_name` LIKE BINARY 'gu%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_BIN2 LIKE 'gu%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE startsWith(`last_name`, 'gu')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STARTS_WITH(`last_name`, 'gu')",
			},
			wantRecCount: 0,
		},
		{
			name:    "startswith/escapes-percent",
			in:      `@sakila | .actor | where(startswith(.first_name, "50%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '50|%%' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE substr("first_name", 1, 3) = '50%'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '50|%%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '50|%%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE startsWith(`first_name`, '50%')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STARTS_WITH(`first_name`, '50%')",
			},
			wantRecCount: 0,
		},
		{
			// Empty pattern matches every non-NULL row on all drivers.
			// SQLite's substr(col, 1, 0) returns '', which equals ''
			// naturally — no special-case needed (unlike endswith).
			name:    "startswith/empty-pattern-matches-all",
			in:      `@sakila | .actor | where(startswith(.last_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE "last_name" LIKE '%' ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" LIKE '%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE substr("last_name", 1, 0) = ''`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `last_name` LIKE BINARY '%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_BIN2 LIKE '%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE startsWith(`last_name`, '')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE LENGTH(`last_name`) >= 0",
			},
			wantRecCount: 200,
		},
		{
			name:            "startswith/wrong-arg-count",
			in:              `@sakila | .actor | where(startswith(.last_name))`,
			wantErrContains: "startswith() requires exactly 2 arguments",
		},
		{
			name:            "startswith/non-literal-pattern",
			in:              `@sakila | .actor | where(startswith(.last_name, .first_name))`,
			wantErrContains: "startswith() second argument must be a quoted string or a variable, got: ",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_string_endswith(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Pair test: uppercase suffix "SON" matches 9 sakila last_names
			// (JACKSON, JOHANSSON, NEESON, DAVIS-SON variants, etc.).
			// Executed to prove the renderer actually matches non-empty
			// suffixes — without this assertion, a renderer that never
			// matched any suffix would still pass the lowercase no-match
			// case below.
			name:    "endswith/basic-uppercase",
			in:      `@sakila | .actor | where(endswith(.last_name, "SON"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "last_name" LIKE '%SON' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE substr("last_name", -3) = 'SON'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `last_name` LIKE BINARY '%SON' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_BIN2 LIKE '%SON' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE endsWith(`last_name`, 'SON')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE ENDS_WITH(`last_name`, 'SON')",
			},
			wantRecCount: 9,
		},
		{
			name:    "endswith/case-sensitive-lowercase-no-match",
			in:      `@sakila | .actor | where(endswith(.last_name, "son"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "last_name" LIKE '%son' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE substr("last_name", -3) = 'son'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `last_name` LIKE BINARY '%son' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_BIN2 LIKE '%son' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE endsWith(`last_name`, 'son')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE ENDS_WITH(`last_name`, 'son')",
			},
			wantRecCount: 0,
		},
		{
			name:    "endswith/escapes-underscore",
			in:      `@sakila | .actor | where(endswith(.first_name, "_x"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '%|_x' ESCAPE '|'`,
			override: driverMap{
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE substr("first_name", -2) = '_x'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '%|_x' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '%|_x' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE endsWith(`first_name`, '_x')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE ENDS_WITH(`first_name`, '_x')",
			},
			wantRecCount: 0,
		},
		{
			// Empty pattern matches every non-NULL row on all drivers.
			// SQLite's substr-based path would naively be false for every
			// row (substr(col, -0) returns the full string); the renderer
			// special-cases this to `col LIKE '%'` so NULL handling matches
			// the LIKE-based drivers (including under negation, where
			// `col IS NOT NULL` would diverge). See
			// drivers/sqlite3/render.go:renderFuncEndsWithSubstr.
			name:    "endswith/empty-pattern-matches-all",
			in:      `@sakila | .actor | where(endswith(.last_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE "last_name" LIKE '%' ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" LIKE '%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "last_name" LIKE '%'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `last_name` LIKE BINARY '%' ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_BIN2 LIKE '%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE endsWith(`last_name`, '')",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE LENGTH(`last_name`) >= 0",
			},
			wantRecCount: 200,
		},
		{
			name:            "endswith/wrong-arg-count",
			in:              `@sakila | .actor | where(endswith(.last_name))`,
			wantErrContains: "endswith() requires exactly 2 arguments",
		},
		{
			name:            "endswith/non-literal-pattern",
			in:              `@sakila | .actor | where(endswith(.last_name, .first_name))`,
			wantErrContains: "endswith() second argument must be a quoted string or a variable, got: ",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_string_icontains(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Pair test: lowercase pattern matches 2 ANGELA rows in
			// sakila despite the data being stored UPPERCASE. This
			// proves case-insensitivity is wired through correctly.
			name:    "icontains/case-insensitive-lowercase-match",
			in:      `@sakila | .actor | where(icontains(.first_name, "angela"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('%angela%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE '%angela%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE '%angela%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE '%angela%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('%angela%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE '%angela%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE positionCaseInsensitive(`first_name`, 'angela') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(LOWER(`first_name`), LOWER('angela')) > 0",
			},
			wantRecCount: 2,
		},
		{
			// Pair test: uppercase pattern also matches the same 2 rows
			// — case is ignored on both sides.
			name:    "icontains/case-insensitive-uppercase-match",
			in:      `@sakila | .actor | where(icontains(.first_name, "ANGELA"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('%ANGELA%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE '%ANGELA%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE '%ANGELA%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE '%ANGELA%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('%ANGELA%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE '%ANGELA%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE positionCaseInsensitive(`first_name`, 'ANGELA') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(LOWER(`first_name`), LOWER('ANGELA')) > 0",
			},
			wantRecCount: 2,
		},
		{
			// Pair test: pattern that exists nowhere returns 0 rows.
			name:         "icontains/no-match",
			in:           `@sakila | .actor | where(icontains(.first_name, "xyzzy"))`,
			wantRecCount: 0,
		},
		{
			// Escape semantics still apply (% is auto-escaped) — same as
			// contains. Sakila first_names contain no literal %.
			name:    "icontains/escapes-percent",
			in:      `@sakila | .actor | where(icontains(.first_name, "50%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('%50|%%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE '%50|%%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE '%50|%%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE '%50|%%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('%50|%%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE '%50|%%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE positionCaseInsensitive(`first_name`, '50%') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STRPOS(LOWER(`first_name`), LOWER('50%')) > 0",
			},
			wantRecCount: 0,
		},
		{
			name:    "icontains/empty-pattern-matches-all",
			in:      `@sakila | .actor | where(icontains(.first_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('%%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE '%%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE '%%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE '%%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('%%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE '%%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE positionCaseInsensitive(`first_name`, '') > 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE LENGTH(`first_name`) >= 0",
			},
			wantRecCount: 200,
		},
		{
			// ClickHouse NULL-propagation test for the position*Insensitive
			// path. icontains on ClickHouse emits positionCaseInsensitive(col,
			// pat) > 0, which is a different mechanism than the length(col)
			// >= 0 guard used by istartswith/iendswith for empty patterns.
			// positionCaseInsensitive(NULL, '') returns NULL, NULL > 0 is
			// NULL, WHERE filters NULL → returns only the non-NULL rows.
			// Sakila's ClickHouse address table has 599 non-NULL address2
			// values out of 603 rows, proving icontains NULL-propagates
			// correctly through positionCaseInsensitive.
			name:         "icontains/null-column-empty-pattern-propagates-null-ch",
			in:           `@sakila | .address | where(icontains(.address2, ""))`,
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 599,
		},
		{
			name:            "icontains/wrong-arg-count",
			in:              `@sakila | .actor | where(icontains(.first_name))`,
			wantErrContains: "icontains() requires exactly 2 arguments",
		},
		{
			name:            "icontains/non-literal-pattern",
			in:              `@sakila | .actor | where(icontains(.first_name, .last_name))`,
			wantErrContains: "icontains() second argument must be a quoted string or a variable, got: ",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_string_istartswith(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Pair test: lowercase prefix matches 3 sakila last_names
			// (GUINESS, GUARDINO, GUERIN) despite storage being UPPERCASE.
			name:    "istartswith/case-insensitive-lowercase-match",
			in:      `@sakila | .actor | where(istartswith(.last_name, "gu"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("last_name") LIKE LOWER('gu%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" ILIKE 'gu%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "last_name" ILIKE 'gu%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "last_name" LIKE 'gu%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`last_name`) LIKE LOWER('gu%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_CI_AS LIKE 'gu%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE startsWith(lower(`last_name`), lower('gu'))",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STARTS_WITH(LOWER(`last_name`), LOWER('gu'))",
			},
			wantRecCount: 3,
		},
		{
			// Pair test: uppercase prefix matches the same 3 rows.
			name:    "istartswith/case-insensitive-uppercase-match",
			in:      `@sakila | .actor | where(istartswith(.last_name, "GU"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("last_name") LIKE LOWER('GU%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" ILIKE 'GU%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "last_name" ILIKE 'GU%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "last_name" LIKE 'GU%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`last_name`) LIKE LOWER('GU%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_CI_AS LIKE 'GU%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE startsWith(lower(`last_name`), lower('GU'))",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STARTS_WITH(LOWER(`last_name`), LOWER('GU'))",
			},
			wantRecCount: 3,
		},
		{
			// Pair test: prefix that exists nowhere returns 0 rows.
			name:         "istartswith/no-match",
			in:           `@sakila | .actor | where(istartswith(.last_name, "xyzzy"))`,
			wantRecCount: 0,
		},
		{
			// Escape semantics still apply (% is auto-escaped).
			name:    "istartswith/escapes-percent",
			in:      `@sakila | .actor | where(istartswith(.first_name, "50%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('50|%%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE '50|%%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE '50|%%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE '50|%%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('50|%%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE '50|%%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE startsWith(lower(`first_name`), lower('50%'))",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE STARTS_WITH(LOWER(`first_name`), LOWER('50%'))",
			},
			wantRecCount: 0,
		},
		{
			name:    "istartswith/empty-pattern-matches-all",
			in:      `@sakila | .actor | where(istartswith(.last_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("last_name") LIKE LOWER('%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" ILIKE '%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "last_name" ILIKE '%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "last_name" LIKE '%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`last_name`) LIKE LOWER('%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_CI_AS LIKE '%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE length(`last_name`) >= 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE LENGTH(`last_name`) >= 0",
			},
			wantRecCount: 200,
		},
		{
			name:            "istartswith/wrong-arg-count",
			in:              `@sakila | .actor | where(istartswith(.last_name))`,
			wantErrContains: "istartswith() requires exactly 2 arguments",
		},
		{
			name:            "istartswith/non-literal-pattern",
			in:              `@sakila | .actor | where(istartswith(.last_name, .first_name))`,
			wantErrContains: "istartswith() second argument must be a quoted string or a variable, got: ",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_string_iendswith(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Pair test: lowercase suffix matches 9 sakila last_names
			// (JACKSON, JOHANSSON, NEESON, …) despite storage being UPPERCASE.
			name:    "iendswith/case-insensitive-lowercase-match",
			in:      `@sakila | .actor | where(iendswith(.last_name, "son"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("last_name") LIKE LOWER('%son') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" ILIKE '%son' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "last_name" ILIKE '%son' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "last_name" LIKE '%son' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`last_name`) LIKE LOWER('%son') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_CI_AS LIKE '%son' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE endsWith(lower(`last_name`), lower('son'))",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE ENDS_WITH(LOWER(`last_name`), LOWER('son'))",
			},
			wantRecCount: 9,
		},
		{
			// Pair test: uppercase suffix matches the same 9 rows.
			name:    "iendswith/case-insensitive-uppercase-match",
			in:      `@sakila | .actor | where(iendswith(.last_name, "SON"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("last_name") LIKE LOWER('%SON') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" ILIKE '%SON' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "last_name" ILIKE '%SON' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "last_name" LIKE '%SON' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`last_name`) LIKE LOWER('%SON') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_CI_AS LIKE '%SON' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE endsWith(lower(`last_name`), lower('SON'))",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE ENDS_WITH(LOWER(`last_name`), LOWER('SON'))",
			},
			wantRecCount: 9,
		},
		{
			// Pair test: suffix that exists nowhere returns 0 rows.
			name:         "iendswith/no-match",
			in:           `@sakila | .actor | where(iendswith(.last_name, "xyzzy"))`,
			wantRecCount: 0,
		},
		{
			// Escape semantics still apply (_ is auto-escaped).
			name:    "iendswith/escapes-underscore",
			in:      `@sakila | .actor | where(iendswith(.first_name, "_x"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('%|_x') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE '%|_x' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE '%|_x' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE '%|_x' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('%|_x') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE '%|_x' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE endsWith(lower(`first_name`), lower('_x'))",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE ENDS_WITH(LOWER(`first_name`), LOWER('_x'))",
			},
			wantRecCount: 0,
		},
		{
			// Empty pattern matches every non-NULL row. ClickHouse special-cases
			// this to length(col) >= 0, which is true for every non-NULL row,
			// and length(NULL) = NULL so the expression NULL-propagates correctly
			// under negation.
			name:    "iendswith/empty-pattern-matches-all",
			in:      `@sakila | .actor | where(iendswith(.last_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("last_name") LIKE LOWER('%') ESCAPE '|'`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "last_name" ILIKE '%' ESCAPE '|'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "last_name" ILIKE '%' ESCAPE '|'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "last_name" LIKE '%' ESCAPE '|'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`last_name`) LIKE LOWER('%') ESCAPE '|'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "last_name" COLLATE Latin1_General_CI_AS LIKE '%' ESCAPE '|'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE length(`last_name`) >= 0",
				drivertype.BigQuery:   "SELECT * FROM `actor` AS `sq_tbl_actor` WHERE LENGTH(`last_name`) >= 0",
			},
			wantRecCount: 200,
		},
		{
			// NULL-propagation regression: in the SQLite sakila, all 603
			// address rows have NULL address2. With correct NULL
			// propagation, iendswith(NULL, "") = NULL, which is excluded
			// by WHERE, so the result must be 0 rows. A buggy
			// implementation that uses col IS NOT NULL instead of
			// length(col) >= 0 on ClickHouse would return all rows under
			// negation; the ClickHouse SQL shape for the empty-pattern
			// case is separately pinned by iendswith/empty-pattern-matches-all.
			name:         "iendswith/null-column-empty-pattern-propagates-null",
			in:           `@sakila | .address | where(iendswith(.address2, ""))`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 0,
		},
		{
			// ClickHouse companion to the SQLite NULL test above. On ClickHouse,
			// iendswith(.col, "") emits `length(col) >= 0`, which evaluates as
			// TRUE for non-NULL rows and NULL-propagates (NULL >= 0 = NULL,
			// filtered out by WHERE) for NULL rows. Sakila's ClickHouse address
			// table has 599 non-NULL address2 values, so the empty-pattern query
			// returns exactly those — proving NULL doesn't leak as TRUE under
			// the `length(col) >= 0` guard.
			name:         "iendswith/null-column-empty-pattern-propagates-null-ch",
			in:           `@sakila | .address | where(iendswith(.address2, ""))`,
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 599,
		},
		{
			name:            "iendswith/wrong-arg-count",
			in:              `@sakila | .actor | where(iendswith(.last_name))`,
			wantErrContains: "iendswith() requires exactly 2 arguments",
		},
		{
			name:            "iendswith/non-literal-pattern",
			in:              `@sakila | .actor | where(iendswith(.last_name, .first_name))`,
			wantErrContains: "iendswith() second argument must be a quoted string or a variable, got: ",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_string_like(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Basic wildcard prefix matches 4 PENELOPE rows on all CS
			// drivers. On SQLite (ASCII-CI), the same query matches the
			// same 4 rows (see SQLite-quirk pair test below).
			name:    "like/wildcard-prefix-uppercase",
			in:      `@sakila | .actor | where(like(.first_name, "PEN%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE 'PEN%'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY 'PEN%'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN%'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE 'PEN%'",
			},
			wantRecCount: 4,
		},
		{
			// SQLite-specific quirk: `like` is ASCII-CI by default, so
			// a lowercase pattern matches uppercase data.
			name:         "like/sqlite-ascii-ci-quirk",
			in:           `@sakila | .actor | where(like(.first_name, "pen%"))`,
			wantSQL:      `SELECT * FROM "actor" WHERE "first_name" LIKE 'pen%'`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 4,
		},
		{
			// Companion to like/sqlite-ascii-ci-quirk: on case-sensitive
			// drivers, lowercase pattern matches zero rows because data is
			// stored UPPERCASE. SQLite is excluded via onlyFor because its
			// default LIKE is ASCII-CI (covered by the sqlite-ascii-ci-quirk
			// test above).
			name:         "like/wildcard-prefix-lowercase-non-sqlite-no-match",
			in:           `@sakila | .actor | where(like(.first_name, "pen%"))`,
			onlyFor:      []drivertype.Type{drivertype.Pg, drivertype.DuckDB, drivertype.MySQL, drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle},
			wantRecCount: 0,
		},
		{
			// `PEN_LOPE` has a single-char wildcard (`_`) in position 4,
			// matching the 4 PENELOPE rows in sakila. Demonstrates that
			// `_` is treated as a wildcard, not auto-escaped.
			name:    "like/single-char-wildcard",
			in:      `@sakila | .actor | where(like(.first_name, "PEN_LOPE"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE 'PEN_LOPE'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY 'PEN_LOPE'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE 'PEN_LOPE'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE 'PEN_LOPE'",
			},
			wantRecCount: 4,
		},
		{
			// Empty pattern matches only empty strings (real LIKE
			// semantics), unlike contains/icontains which match every
			// non-NULL row. Sakila has no empty first_names → 0 rows.
			name:    "like/empty-pattern-matches-empty-strings-only",
			in:      `@sakila | .actor | where(like(.first_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE ''`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY ''",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE ''`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE ''",
			},
			wantRecCount: 0,
		},
		{
			// `|` is a literal character on every driver: no `ESCAPE '|'`
			// clause is emitted, so `a|b` matches the literal substring
			// `a|b` (no sakila actor first_name contains it → 0 rows).
			// Pinning this shape guards against the pre-#629 regression
			// where `ESCAPE '|'` made bare `|` either a runtime error
			// or a silently-dropped character depending on the driver.
			// Other driver-default escape semantics (e.g. MySQL's `\`)
			// are out of scope and unchanged.
			name:    "like/bare-pipe-is-literal",
			in:      `@sakila | .actor | where(like(.first_name, "a|b"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE 'a|b'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY 'a|b'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE 'a|b'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE 'a|b'",
			},
			wantRecCount: 0,
		},
		{
			// Stronger discriminator than like/bare-pipe-is-literal: this
			// pattern would have returned 4 rows on pre-#629 MySQL (the
			// lenient driver, which silently dropped a bare `|` not
			// followed by a meta-char), because `|PEN%` collapsed to
			// `PEN%` and matched the 4 PENELOPEs. Post-#629 every driver
			// treats `|` as literal, so `|PEN%` only matches names
			// starting with `|PEN` — none in sakila → 0 rows. Pre-#629
			// strict drivers (PG/DuckDB/Oracle/SQLite/SQL Server) would
			// have raised a runtime "invalid escape sequence" here.
			name:    "like/literal-pipe-prefix",
			in:      `@sakila | .actor | where(like(.first_name, "|PEN%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE '|PEN%'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY '|PEN%'",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE '|PEN%'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE '|PEN%'",
			},
			wantRecCount: 0,
		},
		{
			// Column-as-pattern (#628): RHS is a column selector, not a
			// quoted literal. No actor in sakila has first_name equal to
			// last_name (pattern has no wildcards, so plain LIKE is an
			// exact match on case-sensitive drivers; SQLite's default
			// LIKE is ASCII-CI but still no exact case-insensitive
			// match exists either) → 0 rows on every driver.
			name:    "like/column-rhs",
			in:      `@sakila | .actor | where(like(.first_name, .last_name))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE "last_name"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY `last_name`",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE "last_name"`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE `last_name`",
			},
			wantRecCount: 0,
		},
		{
			// Positive-match column-RHS: every row matches itself. No
			// wildcards, so plain LIKE is an exact match — and a row's
			// first_name is always exactly equal to its own first_name
			// → all 200 sakila actors match on every driver. Catches
			// regressions where column-RHS renders syntactically valid
			// SQL but evaluates false for every row (which the 0-row
			// tests above could not distinguish from "feature broken").
			name:    "like/column-rhs-self-reference-matches-all",
			in:      `@sakila | .actor | where(like(.first_name, .first_name))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE "first_name"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY `first_name`",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE "first_name"`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE `first_name`",
			},
			wantRecCount: 200,
		},
		{
			// Column-as-pattern with table-qualified selectors. Pins
			// that *ast.TblColSelectorNode renders correctly on the RHS
			// (not just the LHS, which the literal-pattern tests above
			// already covered implicitly).
			name:    "like/column-rhs-table-prefixed",
			in:      `@sakila | .actor | where(like(.actor.first_name, .actor.last_name))`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor"."first_name" LIKE "actor"."last_name"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor`.`first_name` LIKE BINARY `actor`.`last_name`",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "actor"."first_name" COLLATE Latin1_General_BIN2 LIKE "actor"."last_name"`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor`.`first_name` LIKE `actor`.`last_name`",
			},
			wantRecCount: 0,
		},
		{
			// NULL semantics for column-RHS: sakila's address.address2
			// is nullable and mostly NULL. `col LIKE NULL` returns NULL
			// on every driver, and WHERE treats NULL as false, so those
			// rows are filtered out. Non-NULL address2 values never
			// equal their address column either → 0 rows total.
			// Documents standard SQL behavior (issue #628 open
			// question 3) and pins that column-RHS doesn't error on
			// NULL pattern values.
			name:    "like/column-rhs-null-handling",
			in:      `@sakila | .address | where(like(.address, .address2))`,
			wantSQL: `SELECT * FROM "address" WHERE "address" LIKE "address2"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `address` WHERE `address` LIKE BINARY `address2`",
				drivertype.MSSQL:      `SELECT * FROM "address" WHERE "address" COLLATE Latin1_General_BIN2 LIKE "address2"`,
				drivertype.ClickHouse: "SELECT * FROM `address` WHERE `address` LIKE `address2`",
			},
			wantRecCount: 0,
		},
		{
			name:            "like/wrong-arg-count",
			in:              `@sakila | .actor | where(like(.first_name))`,
			wantErrContains: "like() requires exactly 2 arguments",
		},
		{
			// Numeric (unquoted) literal RHS is still rejected post-#628;
			// only quoted strings, variables and columns are accepted.
			name:            "like/numeric-rhs-rejected",
			in:              `@sakila | .actor | where(like(.first_name, 42))`,
			wantErrContains: "like() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// A negative numeric literal is rejected like a positive one.
			// Per the grammar (NUMBER: '-'? INTF) `-42` lexes as a single
			// signed-number token, so it reaches ParseLikePatternArgs as
			// one *ast.LiteralNode and is rejected as unquoted — it is NOT
			// a unary-operator expression (the multi-child operator/
			// expression case is pinned by `like/expression-rhs-rejected`
			// above). Guards against a future lexer change that split
			// `-42` into a `-` operator and `42`, which would alter the
			// dispatch path.
			name:            "like/negative-numeric-rhs-rejected",
			in:              `@sakila | .actor | where(like(.first_name, -42))`,
			wantErrContains: "like() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// A binary-expression RHS (here, a comparison) is rejected:
			// unwrapExpr sees branching (>1 children) and stops on the
			// ExprNode, so the literal type assertion fails and the
			// selector renderer rejects the ExprNode itself. Pins the
			// non-literal-non-selector branch of the
			// ParseLikePatternArgs RHS dispatch — the numeric test
			// above only covers the unquoted-literal branch.
			name:            "like/expression-rhs-rejected",
			in:              `@sakila | .actor | where(like(.first_name, .last_name == .first_name))`,
			wantErrContains: "like() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// #640: pre-fix, a 1-arg function around a column on the RHS
			// was silently stripped to the inner selector — so
			// `like(.first_name, max(.last_name))` rendered the RHS as
			// a bare column reference to `.last_name`. Post-fix,
			// unwrapExpr stops at the FuncNode and renderSelectorNode
			// rejects it with the user-friendly framing. The most
			// consequential regression guard for the strict-unwrap
			// change against the column-RHS dispatch.
			name:            "like/function-wrapped-rhs-rejected",
			in:              `@sakila | .actor | where(like(.first_name, max(.last_name)))`,
			wantErrContains: "like() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// #640 mirror for the literal RHS dispatch: pre-fix a 1-arg
			// function around a string literal was walked through and
			// the inner literal was silently accepted as the pattern.
			// Post-fix unwrapExpr stops at the FuncNode and the literal
			// type assertion fails. Uses a PROPRIETARY_FUNC_NAME
			// (admitted by the grammar without arity gating) for a
			// realistic 1-arg-function-over-literal input.
			name:            "like/function-wrapped-literal-rhs-rejected",
			in:              `@sakila | .actor | where(like(.first_name, _strftime("X")))`,
			wantErrContains: "like() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// In an expression, `.actor` is a column, even if a table has that
			// name. The query isn't executed, because there's no such column.
			name:    "like/table-selector-rhs-renders-as-identifier",
			in:      `@sakila | .actor | where(like(.first_name, .actor))`,
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" LIKE "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` LIKE BINARY `actor`",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_BIN2 LIKE "actor"`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` LIKE `actor`",
			},
			skipExec: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:exhaustive,lll
func TestQuery_string_ilike(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			// Pair test: lowercase wildcard pattern matches 4 PENELOPEs
			// on every driver, demonstrating case-insensitive wildcard
			// matching.
			name:    "ilike/wildcard-prefix-lowercase-match",
			in:      `@sakila | .actor | where(ilike(.first_name, "pen%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('pen%')`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE 'pen%'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE 'pen%'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE 'pen%'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('pen%')",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE 'pen%'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` ILIKE 'pen%'",
			},
			wantRecCount: 4,
		},
		{
			// Pair test: uppercase wildcard pattern also matches the
			// same 4 PENELOPEs.
			name:    "ilike/wildcard-prefix-uppercase-match",
			in:      `@sakila | .actor | where(ilike(.first_name, "PEN%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('PEN%')`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE 'PEN%'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE 'PEN%'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE 'PEN%'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('PEN%')",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE 'PEN%'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` ILIKE 'PEN%'",
			},
			wantRecCount: 4,
		},
		{
			// No-match: pattern that exists nowhere returns 0 rows.
			name:         "ilike/no-match",
			in:           `@sakila | .actor | where(ilike(.first_name, "xyzzy%"))`,
			wantRecCount: 0,
		},
		{
			// User-controlled `_` wildcard, mixed case — pen_lope matches
			// 4 PENELOPEs on every driver under CI.
			name:    "ilike/single-char-wildcard-mixed-case",
			in:      `@sakila | .actor | where(ilike(.first_name, "pen_LOPE"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('pen_LOPE')`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE 'pen_LOPE'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE 'pen_LOPE'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE 'pen_LOPE'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('pen_LOPE')",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE 'pen_LOPE'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` ILIKE 'pen_LOPE'",
			},
			wantRecCount: 4,
		},
		{
			// Empty pattern matches only empty strings (real LIKE
			// semantics). Sakila has no empty first_names → 0 rows.
			name:    "ilike/empty-pattern-matches-empty-strings-only",
			in:      `@sakila | .actor | where(ilike(.first_name, ""))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('')`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE ''`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE ''`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE ''`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('')",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE ''`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` ILIKE ''",
			},
			wantRecCount: 0,
		},
		{
			// ILIKE-renderer mirror of like/literal-pipe-prefix. Catches
			// any future re-introduction of a default `ESCAPE '|'` on the
			// ILIKE path (which would silently drop the leading `|` on
			// MySQL via the LOWER-wrap default renderer and surface 4
			// PENELOPEs instead of 0).
			name:    "ilike/literal-pipe-prefix",
			in:      `@sakila | .actor | where(ilike(.first_name, "|pen%"))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER('|pen%')`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE '|pen%'`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE '|pen%'`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE '|pen%'`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER('|pen%')",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE '|pen%'`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` ILIKE '|pen%'",
			},
			wantRecCount: 0,
		},
		{
			// Column-as-pattern (#628) for ilike. Case-insensitive
			// column-vs-column comparison: no actor has first_name
			// matching last_name case-insensitively → 0 rows on
			// every driver. Pins the LOWER-wrap on both sides
			// (default / MySQL / Oracle paths) and the native
			// ILIKE variants (PG / DuckDB / ClickHouse).
			name:    "ilike/column-rhs",
			in:      `@sakila | .actor | where(ilike(.first_name, .last_name))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER("last_name")`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE "last_name"`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE "last_name"`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE "last_name"`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER(`last_name`)",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE "last_name"`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` ILIKE `last_name`",
			},
			wantRecCount: 0,
		},
		{
			// Positive-match column-RHS for ilike (mirror of the like
			// equivalent). Every row matches itself case-insensitively
			// → all 200 actors. Catches the same regression class on
			// the ILIKE renderer path: column-RHS renders valid SQL
			// but evaluates false for every row.
			name:    "ilike/column-rhs-self-reference-matches-all",
			in:      `@sakila | .actor | where(ilike(.first_name, .first_name))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("first_name") LIKE LOWER("first_name")`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "first_name" ILIKE "first_name"`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "first_name" ILIKE "first_name"`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "first_name" LIKE "first_name"`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`first_name`) LIKE LOWER(`first_name`)",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "first_name" COLLATE Latin1_General_CI_AS LIKE "first_name"`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` ILIKE `first_name`",
			},
			wantRecCount: 200,
		},
		{
			// Column-as-pattern with table-qualified selectors for ilike.
			// Pins TblColSelectorNode rendering on the RHS under LOWER
			// wrap (where applicable) and inside the COLLATE clause.
			name:    "ilike/column-rhs-table-prefixed",
			in:      `@sakila | .actor | where(ilike(.actor.first_name, .actor.last_name))`,
			wantSQL: `SELECT * FROM "actor" WHERE LOWER("actor"."first_name") LIKE LOWER("actor"."last_name")`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "actor" WHERE "actor"."first_name" ILIKE "actor"."last_name"`,
				drivertype.DuckDB:     `SELECT * FROM "actor" WHERE "actor"."first_name" ILIKE "actor"."last_name"`,
				drivertype.SQLite:     `SELECT * FROM "actor" WHERE "actor"."first_name" LIKE "actor"."last_name"`,
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE LOWER(`actor`.`first_name`) LIKE LOWER(`actor`.`last_name`)",
				drivertype.MSSQL:      `SELECT * FROM "actor" WHERE "actor"."first_name" COLLATE Latin1_General_CI_AS LIKE "actor"."last_name"`,
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor`.`first_name` ILIKE `actor`.`last_name`",
			},
			wantRecCount: 0,
		},
		{
			// NULL semantics for ilike column-RHS, mirroring the like
			// equivalent. Most address2 values are NULL → ILIKE NULL
			// is NULL → WHERE filters → 0 rows.
			name:    "ilike/column-rhs-null-handling",
			in:      `@sakila | .address | where(ilike(.address, .address2))`,
			wantSQL: `SELECT * FROM "address" WHERE LOWER("address") LIKE LOWER("address2")`,
			override: driverMap{
				drivertype.Pg:         `SELECT * FROM "address" WHERE "address" ILIKE "address2"`,
				drivertype.DuckDB:     `SELECT * FROM "address" WHERE "address" ILIKE "address2"`,
				drivertype.SQLite:     `SELECT * FROM "address" WHERE "address" LIKE "address2"`,
				drivertype.MySQL:      "SELECT * FROM `address` WHERE LOWER(`address`) LIKE LOWER(`address2`)",
				drivertype.MSSQL:      `SELECT * FROM "address" WHERE "address" COLLATE Latin1_General_CI_AS LIKE "address2"`,
				drivertype.ClickHouse: "SELECT * FROM `address` WHERE `address` ILIKE `address2`",
			},
			wantRecCount: 0,
		},
		{
			name:            "ilike/wrong-arg-count",
			in:              `@sakila | .actor | where(ilike(.first_name))`,
			wantErrContains: "ilike() requires exactly 2 arguments",
		},
		{
			// Numeric (unquoted) literal RHS is still rejected post-#628;
			// only quoted strings, variables and columns are accepted.
			name:            "ilike/numeric-rhs-rejected",
			in:              `@sakila | .actor | where(ilike(.first_name, 42))`,
			wantErrContains: "ilike() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// Mirror of like/expression-rhs-rejected for the ILIKE
			// renderer path.
			name:            "ilike/expression-rhs-rejected",
			in:              `@sakila | .actor | where(ilike(.first_name, .last_name == .first_name))`,
			wantErrContains: "ilike() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// #640 mirror: 1-arg function around a column on the RHS is
			// no longer silently stripped to the inner selector. Pre-fix
			// `ilike(.first_name, max(.last_name))` would have rendered
			// the RHS as a bare column reference to `.last_name`
			// (dialect-specific quoting) via the silent strip. Post-fix
			// unwrapExpr stops at the FuncNode and the renderer rejects.
			name:            "ilike/function-wrapped-rhs-rejected",
			in:              `@sakila | .actor | where(ilike(.first_name, max(.last_name)))`,
			wantErrContains: "ilike() second argument must be a quoted string, a variable or a column, got: ",
		},
		{
			// #640 mirror of like/function-wrapped-literal-rhs-rejected:
			// pre-fix a 1-arg function around a string literal was
			// walked through and the inner literal silently accepted.
			name:            "ilike/function-wrapped-literal-rhs-rejected",
			in:              `@sakila | .actor | where(ilike(.first_name, _strftime("X")))`,
			wantErrContains: "ilike() second argument must be a quoted string, a variable or a column, got: ",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_string_operand checks that contains, like and the similar functions
// give the right result on either side of a comparison. Most render as a
// comparison themselves, so without parentheses, SQLite and rqlite grouped
// true = "first_name" LIKE 'AN%' from the left, and returned the wrong rows.
// ClickHouse and Oracle returned the wrong rows or an error. SQL Server is left
// out because it can't compare the result of one: see #2380.
func TestQuery_string_operand(t *testing.T) {
	t.Parallel()

	onlyFor := lo.Without(comparisonChainDrivers, drivertype.MSSQL)

	for _, fn := range []struct {
		call string
		want int
	}{
		{`contains(.first_name, "AN")`, 26},
		{`icontains(.first_name, "an")`, 26},
		{`startswith(.first_name, "AN")`, 4},
		{`istartswith(.first_name, "an")`, 4},
		{`endswith(.first_name, "AN")`, 16},
		{`iendswith(.first_name, "an")`, 16},
		{`like(.first_name, "AN%")`, 4},
		{`ilike(.first_name, "an%")`, 4},
	} {
		for _, tc := range []struct {
			where string
			want  int
		}{
			{`true == ` + fn.call, fn.want},
			{fn.call + ` < true`, sakila.TblActorCount - fn.want},
		} {
			t.Run(tc.where, func(t *testing.T) {
				execQueryTestCase(t, queryTestCase{
					in:           `@sakila | .actor | where(` + tc.where + `)`,
					onlyFor:      onlyFor,
					minDBVersion: comparisonChainMinVersion,
					wantRecCount: tc.want,
				})
			})
		}
	}
}
