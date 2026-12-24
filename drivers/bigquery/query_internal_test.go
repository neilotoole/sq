package bigquery

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// slqToSQL returns the SQL that sq renders slq as for a BigQuery source.
func slqToSQL(t *testing.T, slq string) (string, error) {
	t.Helper()
	f := newFakeBQ(t)
	drvrs := driver.NewRegistry(lg.Discard())
	drvrs.AddProvider(Type, providerFunc(func() driver.Driver { return newTestDriver(f) }))
	grips := driver.NewGrips(drvrs, nil, nil, nil)
	t.Cleanup(func() { require.NoError(t, grips.Close()) })

	src := testSource()
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	res, err := libsq.SLQ2SQL(t.Context(), &libsq.QueryContext{Collection: coll, Grips: grips}, src.Handle+" | "+slq)
	if err != nil {
		return "", err
	}
	return res.SQL, nil
}

// providerFunc is a driver.Provider that returns the function's result.
type providerFunc func() driver.Driver

// DriverFor implements driver.Provider.
func (fn providerFunc) DriverFor(drivertype.Type) (driver.Driver, error) { return fn(), nil }

// queryTest is a test case that renders a query.
type queryTest struct {
	name string
	in   string
	want string
}

// testQueries checks the SQL of each of testCases.
func testQueries(t *testing.T, testCases []queryTest) {
	t.Helper()
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := slqToSQL(t, tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestQuery_TableAlias checks that every table and subquery has an alias that
// starts with fromAliasPrefix, and that qualified columns use it. BigQuery reads
// the name of a table in the FROM clause as the whole row, a STRUCT, even if the
// table has a column of that name.
func TestQuery_TableAlias(t *testing.T) {
	testQueries(t, []queryTest{
		{name: "table", in: ".city", want: "SELECT * FROM `city` AS `sq_tbl_city`"},
		{name: "select", in: ".city | .city, .city_id", want: "SELECT `city`, `city_id` FROM `city` AS `sq_tbl_city`"},
		{
			name: "qualified", in: ".city | .city.city",
			want: "SELECT `sq_tbl_city`.`city` FROM `city` AS `sq_tbl_city`",
		},
		{name: "other_case", in: ".CITY | .city", want: "SELECT `city` FROM `CITY` AS `sq_tbl_CITY`"},
		{
			name: "user_alias", in: ".address:city | .city, .city.address",
			want: "SELECT `city`, `sq_tbl_city`.`address` FROM `address` AS `sq_tbl_city`",
		},
		{name: "wildcard", in: `."events_*" | .x`, want: "SELECT `x` FROM `events_*` AS `sq_tbl_events_*`"},
		{
			name: "illegal_char", in: `.city:"a.b" | ."a.b".city`,
			want: "SELECT `ǃǃsq_tbl_aǃ2eb`.`city` FROM `city` AS `ǃǃsq_tbl_aǃ2eb`",
		},
		{
			name: "where", in: `.city | where(.city == null || contains(.city, "a"))`,
			want: "SELECT * FROM `city` AS `sq_tbl_city` WHERE `city` IS NULL OR STRPOS(`city`, 'a') > 0",
		},
		{
			// The sort key isn't selected by the projection.
			name: "hidden_sort_key", in: ".city | .city, .country_id | order_by(.city_id) | .[0:5] | where(.country_id > 3)",
			want: "SELECT `city`, `country_id` FROM " +
				"(SELECT `city`, `country_id`, `sq_tbl_city`.`city_id` AS `sq_order` FROM `city` AS `sq_tbl_city` " +
				"ORDER BY `city_id` LIMIT 5 OFFSET 0) `sq_tbl_city` " +
				"WHERE `sq_tbl_city`.`country_id` > 3 ORDER BY `sq_tbl_city`.`sq_order`",
		},
		{
			name: "join_on",
			in: `.city | left_join(.country, .city.country_id == .country.country_id && .city == null) ` +
				`| .country.country`,
			want: "SELECT `sq_tbl_country`.`country` FROM `city` AS `sq_tbl_city` " +
				"LEFT JOIN `country` AS `sq_tbl_country` " +
				"ON `sq_tbl_city`.`country_id` = `sq_tbl_country`.`country_id` AND `city` IS NULL",
		},
		{
			name: "join_on_not_null",
			in: `.city | left_join(.country, .city.country_id == .country.country_id && .city != null) ` +
				`| .country.country`,
			want: "SELECT `sq_tbl_country`.`country` FROM `city` AS `sq_tbl_city` " +
				"LEFT JOIN `country` AS `sq_tbl_country` " +
				"ON `sq_tbl_city`.`country_id` = `sq_tbl_country`.`country_id` AND `city` IS NOT NULL",
		},
		{
			name: "join_on_func",
			in: `.city | left_join(.country, .city.country_id == .country.country_id && contains(.city, "a")) ` +
				`| .country.country`,
			want: "SELECT `sq_tbl_country`.`country` FROM `city` AS `sq_tbl_city` " +
				"LEFT JOIN `country` AS `sq_tbl_country` " +
				"ON `sq_tbl_city`.`country_id` = `sq_tbl_country`.`country_id` AND STRPOS(`city`, 'a') > 0",
		},
		{
			name: "join_col", in: ".city | join(.country, .country_id) | .city.city, .country.country | order_by(.city)",
			want: "SELECT `sq_tbl_city`.`city`, `sq_tbl_country`.`country` FROM `city` AS `sq_tbl_city` " +
				"INNER JOIN `country` AS `sq_tbl_country` " +
				"ON `sq_tbl_city`.`country_id` = `sq_tbl_country`.`country_id` ORDER BY `sq_tbl_city`.`city`",
		},
		{
			name: "self_join", in: ".actor:a | join(.actor:b, .a.actor_id == .b.actor_id) | .a.first_name, .b.last_name",
			want: "SELECT `sq_tbl_a`.`first_name`, `sq_tbl_b`.`last_name` FROM `actor` AS `sq_tbl_a` " +
				"INNER JOIN `actor` AS `sq_tbl_b` ON `sq_tbl_a`.`actor_id` = `sq_tbl_b`.`actor_id`",
		},
		{
			name: "group_by_func", in: ".address | max(.address):address, count:n | group_by(_to_json_string(.address))",
			want: "SELECT max(`address`) AS `address`, count(*) AS `n` FROM `address` AS `sq_tbl_address` " +
				"GROUP BY to_json_string(`address`)",
		},
		{
			name: "subquery_where", in: ".city | order_by(.city_id) | .[0:5] | where(.city_id > 3)",
			want: "SELECT * FROM (SELECT * FROM `city` AS `sq_tbl_city` ORDER BY `city_id` LIMIT 5 OFFSET 0) `sq_tbl_city` " +
				"WHERE `sq_tbl_city`.`city_id` > 3 ORDER BY `sq_tbl_city`.`city_id`",
		},
		{
			name: "subquery_group_by", in: ".city | unique | .city, count:n | group_by(.city)",
			want: "SELECT `city`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `city` AS `sq_tbl_city`) `sq_tbl_city` " +
				"GROUP BY `sq_tbl_city`.`city`",
		},
		{
			name: "order_by_other_col", in: ".city | .city, .country_id | order_by(.city.country_id)",
			want: "SELECT `city`, `country_id` FROM `city` AS `sq_tbl_city` ORDER BY `sq_tbl_city`.`country_id`",
		},
		{
			name: "order_by_star", in: ".city | order_by(.city)",
			want: "SELECT * FROM `city` AS `sq_tbl_city` ORDER BY `city`",
		},
		{
			name: "rownum", in: ".city | .city:x, rownum():n | order_by(.x)",
			want: "SELECT `city` AS `x`, (row_number() OVER (ORDER BY `city`)) AS `n` " +
				"FROM `city` AS `sq_tbl_city` ORDER BY `x`",
		},
	})
}

// TestQuery_HavingAlias checks that a HAVING names a result column that's an
// expression by its alias. BigQuery rejects the expression there, even if the
// query groups by it.
func TestQuery_HavingAlias(t *testing.T) {
	got, err := slqToSQL(t, ".payment | .payment_id, .staff_id | unique | "+
		".staff_id+10:k, count:n | group_by(.k) | having(.k*2 > 22)")
	require.NoError(t, err)
	require.Equal(t, "SELECT `staff_id`+10 AS `k`, count(*) AS `n` "+
		"FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` "+
		"GROUP BY (`sq_tbl_payment`.`staff_id`+10) HAVING `k`*2 > 22", got)
}

// TestQuery_ResultColTakesName checks a name that both a column of the table and
// a result column have. BigQuery reads it as the result column in a HAVING, even
// in a function's arguments, and as a key of a GROUP BY. Where SLQ means the
// table's column, it's named with its table.
func TestQuery_ResultColTakesName(t *testing.T) {
	testQueries(t, []queryTest{
		{
			name: "having_renamed", in: ".payment | .staff_id:amount, count:n | group_by(.staff_id) | having(max(.amount) > 5)",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `staff_id` HAVING max(`sq_tbl_payment`.`amount`) > 5",
		},
		{
			name: "having_aggregate",
			in:   ".payment | .customer_id, sum(.amount):amount | group_by(.customer_id) | having(sum(.amount) > 100)",
			want: "SELECT `customer_id`, CAST(sum(`amount`) AS BIGNUMERIC) AS `amount` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `customer_id` HAVING CAST(sum(`sq_tbl_payment`.`amount`) AS BIGNUMERIC) > 100",
		},
		{
			name: "having_named_as_table",
			in:   `.address | .district:address, count:n | group_by(.district) | having(max(.address) > "M")`,
			want: "SELECT `district` AS `address`, count(*) AS `n` FROM `address` AS `sq_tbl_address` " +
				"GROUP BY `district` HAVING max(`sq_tbl_address`.`address`) > 'M'",
		},
		{
			name: "having_other_case_in_expr",
			in:   ".payment | .staff_id:AMOUNT, count:n | group_by(.staff_id) | having(max(.amount + 1) > 5)",
			want: "SELECT `staff_id` AS `AMOUNT`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `staff_id` HAVING max(`sq_tbl_payment`.`amount`+1) > 5",
		},
		{
			// No other result column has the name.
			name: "having_same_col", in: ".payment | .amount, count:n | group_by(.amount) | having(max(.amount) > 5)",
			want: "SELECT `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `amount` HAVING max(`amount`) > 5",
		},
		{
			// The projection names the column's table.
			name: "having_join",
			in: ".payment | join(.staff, .staff_id) | .staff.last_name:amount, sum(.payment.amount):total " +
				"| group_by(.staff.last_name) | having(max(.amount) > 5)",
			want: "SELECT `sq_tbl_staff`.`last_name` AS `amount`, " +
				"CAST(sum(`sq_tbl_payment`.`amount`) AS BIGNUMERIC) AS `total` FROM `payment` AS `sq_tbl_payment` " +
				"INNER JOIN `staff` AS `sq_tbl_staff` ON `sq_tbl_payment`.`staff_id` = `sq_tbl_staff`.`staff_id` " +
				"GROUP BY `sq_tbl_staff`.`last_name` HAVING max(`sq_tbl_payment`.`amount`) > 5",
		},
		{
			// A group_by before the projection names the table's column.
			name: "group_by_before_projection",
			in:   ".payment | group_by(.amount, .staff_id) | having(.amount > 3) | .staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `sq_tbl_payment`.`amount`, `staff_id` HAVING `sq_tbl_payment`.`amount` > 3",
		},
		{
			// One after it names the result column.
			name: "group_by_after_projection",
			in:   ".payment | .staff_id:amount, count:n | group_by(.amount)",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP BY `amount`",
		},
	})
}

// TestQuery_ResultColTakesName_Join checks a name whose table isn't known, in a
// query that joins tables, and that a result column has too.
func TestQuery_ResultColTakesName_Join(t *testing.T) {
	const join = ".payment | join(.staff, .staff_id) "
	for _, in := range []string{
		join + "| .staff.last_name:amount, count:n | group_by(.staff.last_name) | having(max(.amount) > 5)",
		join + "| .staff.last_name, sum(.amount):amount | group_by(.staff.last_name) | having(sum(.amount) > 5)",
		join + "| group_by(.amount, .staff.last_name) | .staff.last_name:amount, count:n",
	} {
		t.Run(in, func(t *testing.T) {
			got, err := slqToSQL(t, in)
			require.Error(t, err, got)
			require.ErrorContains(t, err, "column {.amount} is ambiguous")
		})
	}

	// The result column is the same column, or no result column has the name.
	for _, in := range []string{
		join + "| .amount, count:n | group_by(.amount) | having(max(.amount) > 5)",
		join + "| .staff.last_name, count:n | group_by(.staff.last_name) | having(max(.amount) > 5)",
	} {
		t.Run(in, func(t *testing.T) {
			got, err := slqToSQL(t, in)
			require.NoError(t, err)
			require.Contains(t, got, "HAVING max(`amount`) > 5")
		})
	}
}
