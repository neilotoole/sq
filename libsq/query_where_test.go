package libsq_test

import (
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// comparisonChainDrivers are the driver types that can compare the result of
// one comparison with another. SQL Server compares the resulting bits.
// Oracle can only from 23ai: see comparisonChainMinVersion.
var comparisonChainDrivers = []drivertype.Type{
	drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
	drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle, drivertype.MSSQL,
}

// comparisonChainMinVersion is the minDBVersion for comparing one comparison
// with another. Oracle has SQL boolean values only from 23ai.
//
//nolint:exhaustive // Only these driver types need a minimum version.
var comparisonChainMinVersion = map[drivertype.Type]string{
	drivertype.Oracle: "v23.0.0",
}

// bitwiseDrivers are the driver types whose SQL has the bitwise operators
// &, << and >>. ClickHouse and Oracle don't. See #1683.
var bitwiseDrivers = []drivertype.Type{
	drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
	drivertype.MySQL, drivertype.MSSQL,
}

// shiftMinVersion is the minDBVersion for the << and >> operators. SQL Server
// has them only from 2022.
//
//nolint:exhaustive // Only these driver types need a minimum version.
var shiftMinVersion = map[drivertype.Type]string{
	drivertype.MSSQL: "v16.0.0",
}

//nolint:exhaustive,lll
func TestQuery_where(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "operator/eq",
			in:      `@sakila | .actor | where(.actor_id == 100)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" = 100`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` = 100",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` = 100",
			},
			wantRecCount: 1,
		},
		{
			name:    "operator/ne",
			in:      `@sakila | .actor | where(.actor_id != 100)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" != 100`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` != 100",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` != 100",
			},
			wantRecCount: 199,
		},
		{
			name:    "operator/lt",
			in:      `@sakila | .actor | where(.actor_id < 100)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" < 100`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` < 100",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` < 100",
			},
			wantRecCount: 99,
		},
		{
			name:    "operator/lte",
			in:      `@sakila | .actor | where(.actor_id <= 100)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" <= 100`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` <= 100",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` <= 100",
			},
			wantRecCount: 100,
		},
		{
			name:    "operator/gt",
			in:      `@sakila | .actor | where(.actor_id > 100)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" > 100`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` > 100",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` > 100",
			},
			wantRecCount: 100,
		},
		{
			name:    "operator/gte",
			in:      `@sakila | .actor | where(.actor_id >= 100)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" >= 100`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` >= 100",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` >= 100",
			},
			wantRecCount: 101,
		},
		{
			name:    "error/no-args",
			in:      `@sakila | .actor | where()`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" = 1`,
			wantErr: true,
		},
		{
			name:    "select_alias",
			in:      `@sakila | .actor | select(.actor_id == 1)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" = 1`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` = 1",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` = 1",
			},
			wantRecCount: 1,
		},
		{
			name:    "where_compound_1",
			in:      `@sakila | .actor | where(.actor_id >= 100 && .actor_id < 150)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" >= 100 AND "actor_id" < 150`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` >= 100 AND `actor_id` < 150",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` >= 100 AND `actor_id` < 150",
			},
			wantRecCount: 50,
		},
		{
			name:    "where_compound_2",
			in:      `@sakila | .actor | where(.actor_id >= 100 || (.actor_id < 150 && .first_name == "TOM"))`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" >= 100 OR ("actor_id" < 150 AND "first_name" = 'TOM')`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` >= 100 OR (`actor_id` < 150 AND `first_name` = 'TOM')",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` >= 100 OR (`actor_id` < 150 AND `first_name` = 'TOM')",
			},
			wantRecCount: 103,
		},
		{
			// The == null must render as IS NULL when an || follows it. When the
			// grammar bound || tighter than ==, the == operand was null || ...,
			// so it rendered as = NULL, which matches no row.
			name:    "where_null_or",
			in:      `@sakila | .rental | where(.return_date == null || .rental_id == 1)`,
			wantSQL: `SELECT * FROM "rental" WHERE "return_date" IS NULL OR "rental_id" = 1`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `rental` WHERE `return_date` IS NULL OR `rental_id` = 1",
				drivertype.ClickHouse: "SELECT * FROM `rental` WHERE `return_date` IS NULL OR `rental_id` = 1",
			},
			wantRecCount: 184,
		},
		{
			name:    "where_not_null_or",
			in:      `@sakila | .rental | where(.return_date != null || .rental_id == 11496)`,
			wantSQL: `SELECT * FROM "rental" WHERE "return_date" IS NOT NULL OR "rental_id" = 11496`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `rental` WHERE `return_date` IS NOT NULL OR `rental_id` = 11496",
				drivertype.ClickHouse: "SELECT * FROM `rental` WHERE `return_date` IS NOT NULL OR `rental_id` = 11496",
			},
			wantRecCount: 15862,
		},
		{
			// A parenthesized null gets the same rewrite, and the parentheses are
			// dropped: most databases reject IS (NULL).
			name:    "where_paren_null_or",
			in:      `@sakila | .rental | where(.return_date == (null) || .rental_id == 1)`,
			wantSQL: `SELECT * FROM "rental" WHERE "return_date" IS NULL OR "rental_id" = 1`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `rental` WHERE `return_date` IS NULL OR `rental_id` = 1",
				drivertype.ClickHouse: "SELECT * FROM `rental` WHERE `return_date` IS NULL OR `rental_id` = 1",
			},
			wantRecCount: 184,
		},
		{
			// With null on the left, the operands are swapped: most databases
			// accept IS NULL only after its operand.
			name:    "where_null_left",
			in:      `@sakila | .rental | where(null == .return_date)`,
			wantSQL: `SELECT * FROM "rental" WHERE "return_date" IS NULL`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `rental` WHERE `return_date` IS NULL",
				drivertype.ClickHouse: "SELECT * FROM `rental` WHERE `return_date` IS NULL",
			},
			wantRecCount: 183,
		},
		{
			name:    "where_not_null_left_or",
			in:      `@sakila | .rental | where(null != .return_date || .rental_id == 11496)`,
			wantSQL: `SELECT * FROM "rental" WHERE "return_date" IS NOT NULL OR "rental_id" = 11496`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `rental` WHERE `return_date` IS NOT NULL OR `rental_id` = 11496",
				drivertype.ClickHouse: "SELECT * FROM `rental` WHERE `return_date` IS NOT NULL OR `rental_id` = 11496",
			},
			wantRecCount: 15862,
		},
		{
			// A comparison whose operand is a comparison renders that operand in
			// parentheses. Flat, as "actor_id" < 5 = "actor_id" < 3, MySQL and
			// ClickHouse grouped it differently from SQLite, and DuckDB,
			// Postgres and Oracle rejected it. See #1659.
			name:    "where_comparison_chain",
			in:      `@sakila | .actor | where(.actor_id < 5 == .actor_id < 3)`,
			wantSQL: `SELECT * FROM "actor" WHERE ("actor_id" < 5) = ("actor_id" < 3)`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE (`actor_id` < 5) = (`actor_id` < 3)",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE (`actor_id` < 5) = (`actor_id` < 3)",
				drivertype.MSSQL: `SELECT * FROM "actor" WHERE ` +
					`(CAST(CASE WHEN "actor_id" < 5 THEN 1 WHEN NOT ("actor_id" < 5) THEN 0 END AS bit)) = ` +
					`(CAST(CASE WHEN "actor_id" < 3 THEN 1 WHEN NOT ("actor_id" < 3) THEN 0 END AS bit))`,
			},
			onlyFor:      comparisonChainDrivers,
			minDBVersion: comparisonChainMinVersion,
			wantRecCount: 198,
		},
		{
			name:    "where_null_comparison_chain",
			in:      `@sakila | .rental | where(null == .return_date == true)`,
			wantSQL: `SELECT * FROM "rental" WHERE ("return_date" IS NULL) = true`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `rental` WHERE (`return_date` IS NULL) = true",
				drivertype.ClickHouse: "SELECT * FROM `rental` WHERE (`return_date` IS NULL) = true",
				drivertype.MSSQL: `SELECT * FROM "rental" WHERE ` +
					`(CAST(CASE WHEN "return_date" IS NULL THEN 1 ELSE 0 END AS bit)) = 1`,
			},
			onlyFor:      comparisonChainDrivers,
			minDBVersion: comparisonChainMinVersion,
			wantRecCount: 183,
		},
		{
			// Rendered flat, as "actor_id" & 6 << 1 = 8, MySQL and MariaDB
			// bound << tighter than & and returned 49 rows.
			name:    "where_bitwise_shift_operand",
			in:      `@sakila | .actor | where(.actor_id & 6 << 1 == 8)`,
			wantSQL: `SELECT * FROM "actor" WHERE (("actor_id" & 6) << 1) = 8`,
			override: driverMap{
				drivertype.MySQL: "SELECT * FROM `actor` WHERE ((`actor_id` & 6) << 1) = 8",
			},
			onlyFor:      bitwiseDrivers,
			minDBVersion: shiftMinVersion,
			wantRecCount: 50,
		},
		{
			// Rendered flat, as "actor_id" << 1+1 = 4, SQL Server put << and +
			// at one level, read ("actor_id" << 1)+1, and returned no rows.
			name:    "where_shift_arithmetic_operand",
			in:      `@sakila | .actor | where(.actor_id << 1 + 1 == 4)`,
			wantSQL: `SELECT * FROM "actor" WHERE ("actor_id" << (1+1)) = 4`,
			override: driverMap{
				drivertype.MySQL: "SELECT * FROM `actor` WHERE (`actor_id` << (1+1)) = 4",
			},
			onlyFor:      bitwiseDrivers,
			minDBVersion: shiftMinVersion,
			wantRecCount: 1,
		},
		{
			// Rendered flat, as "actor_id" & 1+2 = 1, SQL Server put & at the
			// level of + and returned no rows.
			name:    "where_bitwise_arithmetic_operand",
			in:      `@sakila | .actor | where(.actor_id & 1 + 2 == 1)`,
			wantSQL: `SELECT * FROM "actor" WHERE ("actor_id" & (1+2)) = 1`,
			override: driverMap{
				drivertype.MySQL: "SELECT * FROM `actor` WHERE (`actor_id` & (1+2)) = 1",
			},
			onlyFor:      bitwiseDrivers,
			wantRecCount: 50,
		},
		{
			// Rendered flat, as "actor_id" % -100*10 = 50, SQL Server bound the
			// sign looser than * and %, read "actor_id" % -1000, and returned
			// 1 row. Oracle has no % operator.
			name:    "where_signed_modulo_operand",
			in:      `@sakila | .actor | where(.actor_id % -100 * 10 == 50)`,
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" % (-100)*10 = 50`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` % (-100)*10 = 50",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` % (-100)*10 = 50",
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MySQL, drivertype.MSSQL, drivertype.ClickHouse,
			},
			wantRecCount: 2,
		},
		{
			// The left operand of * is -2 on every row, and the product is
			// the int minimum. Rendered flat, SQL Server bound the sign looser
			// than *, computed 2*1073741824 as an int first, and failed with
			// an arithmetic overflow. The operand is computed from the column,
			// not filtered by it, because SQL doesn't promise to evaluate a
			// filter such as "actor_id" = 2 before the product.
			name:    "where_signed_left_operand",
			in:      `@sakila | .actor | where(-(.actor_id - .actor_id + 2) * 1073741824 == -2147483648)`,
			wantSQL: `SELECT * FROM "actor" WHERE (-("actor_id"-"actor_id"+2))*1073741824 = -2147483648`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE (-(`actor_id`-`actor_id`+2))*1073741824 = -2147483648",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE (-(`actor_id`-`actor_id`+2))*1073741824 = -2147483648",
			},
			wantRecCount: 200,
		},
		{
			name:    "where_using_col_alias",
			in:      `@sakila | .actor | .first_name:given_name | where(.given_name == "TOM")`,
			wantSQL: `SELECT "first_name" AS "given_name" FROM "actor" WHERE "given_name" = 'TOM'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `first_name` AS `given_name` FROM `actor` WHERE `given_name` = 'TOM'",
				drivertype.ClickHouse: "SELECT `first_name` AS `given_name` FROM `actor` WHERE `given_name` = 'TOM'",
			},
			wantRecCount: 2,
			// Skip because this only works on SQLite, not the other SQL databases.
			// I'm not sure if this will ever be implemented. Perhaps sq could look at
			// the ".given_name" element in the where clause, and substitute in the
			// unaliased value? Could be messy. Either which way, not a high priority.
			skip: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_loneColumn checks that a column can be the whole condition of a
// where or having. Such a query was an error on every database. Oracle accepts
// a number as a condition only from 23ai: see comparisonChainMinVersion.
//
//nolint:exhaustive
func TestQuery_loneColumn(t *testing.T) {
	t.Parallel()

	for _, tc := range []queryTestCase{
		{
			name:    "where",
			in:      `@sakila | .customer | where(.active)`,
			wantSQL: `SELECT * FROM "customer" WHERE "active"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `customer` WHERE `active`",
				drivertype.ClickHouse: "SELECT * FROM `customer` WHERE `active`",
				drivertype.MSSQL:      `SELECT * FROM "customer" WHERE "active" <> 0`,
			},
			onlyFor:      comparisonChainDrivers,
			minDBVersion: comparisonChainMinVersion,
			wantRecCount: 584,
		},
		{
			name:    "where_table",
			in:      `@sakila | .customer | where(.customer.active)`,
			wantSQL: `SELECT * FROM "customer" WHERE "customer"."active"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `customer` WHERE `customer`.`active`",
				drivertype.ClickHouse: "SELECT * FROM `customer` WHERE `customer`.`active`",
				drivertype.MSSQL:      `SELECT * FROM "customer" WHERE "customer"."active" <> 0`,
			},
			onlyFor:      comparisonChainDrivers,
			minDBVersion: comparisonChainMinVersion,
			wantRecCount: 584,
		},
		{
			name:         "where_join",
			in:           `@sakila | .customer | join(.address, .address_id) | where(.customer.active) | .customer.customer_id`,
			onlyFor:      comparisonChainDrivers,
			minDBVersion: comparisonChainMinVersion,
			wantRecCount: 584,
		},
		{
			// There are two groups, and having keeps one.
			name:         "having",
			in:           `@sakila | .customer | .active, count | group_by(.active) | having(.active)`,
			onlyFor:      comparisonChainDrivers,
			minDBVersion: comparisonChainMinVersion,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellValue(0, 1, int64(584))},
		},
	} {
		t.Run(tc.name, func(t *testing.T) { execQueryTestCase(t, tc) })
	}
}
