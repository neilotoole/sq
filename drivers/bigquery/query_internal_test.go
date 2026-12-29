package bigquery

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// fakeCols holds the columns of the tables that fakeColCheck knows.
var fakeCols = map[string][]string{
	"address":  {"address_id", "address", "address2", "district", "city_id"},
	"city":     {"city_id", "city", "country_id", "last_update"},
	"customer": {"customer_id", "store_id", "first_name", "last_name", "address_id", "last_update"},
	"payment":  {"payment_id", "customer_id", "staff_id", "rental_id", "amount", "payment_date", "last_update"},
	"staff":    {"staff_id", "first_name", "last_name", "address_id", "store_id", "last_update"},
}

var (
	fakeColCheckRe = regexp.MustCompile("^SELECT `([^`]+)` FROM .* WHERE FALSE$")
	// fakeColSchema is the schema of fakeColCheck's result, which has no rows.
	fakeColSchema = &bq.TableSchema{Fields: []*bq.TableFieldSchema{{Name: "x", Type: "STRING"}}}

	fakeFromRe = regexp.MustCompile("(?:FROM|JOIN) `([^`]+)`")
)

// fakeColCheck handles jobs.query for the query with which the driver asks
// whether a query's input has a column. Any other query is an error.
func fakeColCheck(r *fakeReq) fakeResp {
	var req bq.QueryRequest
	if err := json.Unmarshal(r.Body, &req); err != nil {
		return respErr(http.StatusBadRequest, reasonInvalid, err.Error())
	}
	m := fakeColCheckRe.FindStringSubmatch(req.Query)
	if m == nil {
		return respErr(http.StatusBadRequest, reasonInvalid, "Unexpected query: "+req.Query)
	}
	for _, from := range fakeFromRe.FindAllStringSubmatch(req.Query, -1) {
		if slices.ContainsFunc(fakeCols[from[1]], func(col string) bool { return strings.EqualFold(col, m[1]) }) {
			return queryResult("job1", fakeColSchema, "")
		}
	}
	return respErr(http.StatusBadRequest, reasonInvalidQuery, "Unrecognized name: "+m[1]+" at [1:8]")
}

// renderSLQ returns the SQL that sq renders slq as for a BigQuery source. It
// also returns the queries that this sent to the server, which answers them with
// handler. If handler is nil, any query fails the test.
func renderSLQ(t *testing.T, handler fakeHandler, slq string) (query string, asked []string, err error) {
	t.Helper()
	f := newFakeBQ(t)
	if handler != nil {
		f.handle(routeQuery, handler)
		f.handle(routeResults, func(*fakeReq) fakeResp { return resultPage("job1", fakeColSchema, "") })
	}
	drvrs := driver.NewRegistry(lg.Discard())
	drvrs.AddProvider(Type, providerFunc(func() driver.Driver { return newTestDriver(f) }))
	grips := driver.NewGrips(drvrs, nil, nil, driver.ScratchEngines{})
	t.Cleanup(func() { require.NoError(t, grips.Close()) })

	src := testSource()
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	res, err := libsq.SLQ2SQL(t.Context(), &libsq.QueryContext{Collection: coll, Grips: grips}, src.Handle+" | "+slq)
	for _, r := range f.requests(routeQuery) {
		var req bq.QueryRequest
		r.decode(t, &req)
		asked = append(asked, req.Query)
	}
	if err != nil {
		return "", asked, err
	}
	return res.SQL, asked, nil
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

	// asks holds the queries that rendering sends to BigQuery.
	asks []string
}

// testQueries checks the SQL of each of testCases.
func testQueries(t *testing.T, testCases []queryTest) {
	t.Helper()
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var handler fakeHandler
			if len(tc.asks) > 0 {
				handler = fakeColCheck
			}
			got, asked, err := renderSLQ(t, handler, tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.asks, asked)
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
	got, _, err := renderSLQ(t, nil, ".payment | .payment_id, .staff_id | unique | "+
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
			asks: []string{"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE"},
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
			asks: []string{"SELECT `address` FROM `address` AS `sq_tbl_address` WHERE FALSE"},
		},
		{
			name: "having_other_case_in_expr",
			in:   ".payment | .staff_id:AMOUNT, count:n | group_by(.staff_id) | having(max(.amount + 1) > 5)",
			want: "SELECT `staff_id` AS `AMOUNT`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `staff_id` HAVING max(`sq_tbl_payment`.`amount`+1) > 5",
			asks: []string{"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE"},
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
			asks: []string{"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE"},
		},
		{
			// So does one after it, though the result column has that name.
			name: "group_by_after_projection",
			in:   ".payment | .staff_id:amount, count:n | group_by(.amount)",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `sq_tbl_payment`.`amount`",
			asks: []string{"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE"},
		},
	})
}

// TestQuery_GroupKeyTaken checks a name in a GROUP BY or HAVING that a result
// column has too, if the query doesn't show whether the input has a column of
// that name. Then sq asks BigQuery. If the input has the column, the name means
// that column, and otherwise the result column.
func TestQuery_GroupKeyTaken(t *testing.T) {
	testQueries(t, []queryTest{
		{
			name: "unique",
			in:   ".payment | unique | group_by(.amount, .staff_id) | .staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment` " +
				"AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY `sq_tbl_payment`.`amount`, " +
				"`sq_tbl_payment`.`staff_id`",
			asks: []string{
				"SELECT `amount` FROM (SELECT * FROM `payment` AS `sq_tbl_payment`) `sq_tbl_sq_subquery` " +
					"WHERE FALSE",
			},
		},
		{
			name: "unique_having",
			in: ".payment | unique | group_by(.amount, .staff_id) | having(.amount > 3) | " +
				".staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment` " +
				"AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY `sq_tbl_payment`.`amount`, " +
				"`sq_tbl_payment`.`staff_id` HAVING `sq_tbl_payment`.`amount` > 3",
			asks: []string{
				"SELECT `amount` FROM (SELECT * FROM `payment` AS `sq_tbl_payment`) `sq_tbl_sq_subquery` " +
					"WHERE FALSE",
			},
		},
		{
			name: "range",
			in: ".payment | order_by(.payment_id) | .[0:100] | group_by(.amount, .staff_id) | " +
				".staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM (SELECT * FROM `payment` AS " +
				"`sq_tbl_payment` ORDER BY `payment_id` LIMIT 100 OFFSET 0) `sq_tbl_payment` GROUP BY " +
				"`sq_tbl_payment`.`amount`, `sq_tbl_payment`.`staff_id`",
			asks: []string{
				"SELECT `amount` FROM (SELECT * FROM `payment` AS `sq_tbl_payment`) `sq_tbl_sq_subquery` " +
					"WHERE FALSE",
			},
		},
		{
			name: "unique_named_as_table",
			in:   ".city | unique | group_by(.city, .country_id) | .country_id:city, count:n",
			want: "SELECT `country_id` AS `city`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `city` AS " +
				"`sq_tbl_city`) `sq_tbl_city` GROUP BY `sq_tbl_city`.`city`, `sq_tbl_city`.`country_id`",
			asks: []string{
				"SELECT `city` FROM (SELECT * FROM `city` AS `sq_tbl_city`) `sq_tbl_sq_subquery` WHERE " +
					"FALSE",
			},
		},
		{
			name: "other_case",
			in:   ".payment | .staff_id:AMOUNT, count:n | group_by(.amount, .staff_id)",
			want: "SELECT `staff_id` AS `AMOUNT`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id`",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "other_case_having",
			in: ".payment | .staff_id:AMOUNT, count:n | group_by(.amount, .staff_id) | having(.amount > " +
				"3)",
			want: "SELECT `staff_id` AS `AMOUNT`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id` HAVING `sq_tbl_payment`.`amount` > 3",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "other_case_unique",
			in:   ".payment | unique | .staff_id:AMOUNT, count:n | group_by(.amount, .staff_id)",
			want: "SELECT `staff_id` AS `AMOUNT`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment` " +
				"AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY `sq_tbl_payment`.`amount`, " +
				"`sq_tbl_payment`.`staff_id`",
			asks: []string{
				"SELECT `amount` FROM (SELECT * FROM `payment` AS `sq_tbl_payment`) `sq_tbl_sq_subquery` " +
					"WHERE FALSE",
			},
		},
		{
			name: "other_case_join",
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:AMOUNT, count:n | " +
				"group_by(.amount, .customer.store_id)",
			want: "SELECT `sq_tbl_customer`.`store_id` AS `AMOUNT`, count(*) AS `n` FROM `payment` AS " +
				"`sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON " +
				"`sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id` GROUP BY " +
				"`sq_tbl_payment`.`amount`, `sq_tbl_customer`.`store_id`",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `amount` FROM `customer` AS `sq_tbl_customer` WHERE FALSE",
			},
		},
		{
			name: "join",
			in: ".payment | join(.staff, .staff_id) | group_by(.amount, .staff.last_name) | " +
				".staff.last_name:amount, count:n",
			want: "SELECT `sq_tbl_staff`.`last_name` AS `amount`, count(*) AS `n` FROM `payment` AS " +
				"`sq_tbl_payment` INNER JOIN `staff` AS `sq_tbl_staff` ON `sq_tbl_payment`.`staff_id` = " +
				"`sq_tbl_staff`.`staff_id` GROUP BY `sq_tbl_payment`.`amount`, `sq_tbl_staff`.`last_name`",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `amount` FROM `staff` AS `sq_tbl_staff` WHERE FALSE",
			},
		},
		{
			name: "unique_of_join",
			in: ".payment | join(.customer, .customer_id) | unique | group_by(.amount, .staff_id) | " +
				".staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment` " +
				"AS `sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON " +
				"`sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id`) `sq_tbl_payment` " +
				"GROUP BY `sq_tbl_payment`.`amount`, `sq_tbl_payment`.`staff_id`",
			asks: []string{
				"SELECT `amount` FROM (SELECT * FROM `payment` AS `sq_tbl_payment` INNER JOIN `customer` " +
					"AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = " +
					"`sq_tbl_customer`.`customer_id`) `sq_tbl_sq_subquery` WHERE FALSE",
			},
		},
		{
			name: "not_a_col",
			in:   ".payment | group_by(.k) | .customer_id:k, count:n",
			want: "SELECT `customer_id` AS `k`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `k`",
			asks: []string{
				"SELECT `k` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "not_a_col_unique",
			in:   ".payment | unique | group_by(.k) | .customer_id:k, count:n",
			want: "SELECT `customer_id` AS `k`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment` AS " +
				"`sq_tbl_payment`) `sq_tbl_payment` GROUP BY `k`",
			asks: []string{
				"SELECT `k` FROM (SELECT * FROM `payment` AS `sq_tbl_payment`) `sq_tbl_sq_subquery` " +
					"WHERE FALSE",
			},
		},
		{
			name: "not_a_col_join",
			in:   ".payment | join(.customer, .customer_id) | group_by(.k) | .customer.store_id:k, count:n",
			want: "SELECT `sq_tbl_customer`.`store_id` AS `k`, count(*) AS `n` FROM `payment` AS " +
				"`sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON " +
				"`sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id` GROUP BY `k`",
			asks: []string{
				"SELECT `k` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `k` FROM `customer` AS `sq_tbl_customer` WHERE FALSE",
			},
		},
		{
			name: "not_a_col_other_case",
			in:   ".payment | .customer_id:K, count:n | group_by(.k)",
			want: "SELECT `customer_id` AS `K`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `k`",
			asks: []string{
				"SELECT `k` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "not_a_col_having_arg",
			in:   ".payment | .staff_id:k, count:n | group_by(.k) | having(max(.k) > 1)",
			want: "SELECT `staff_id` AS `k`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP BY " +
				"`k` HAVING max(`k`) > 1",
			asks: []string{
				"SELECT `k` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "having_arg_join",
			in: ".payment | join(.staff, .staff_id) | .staff.last_name:amount, count:n | " +
				"group_by(.staff.last_name) | having(max(.amount) > 5)",
			want: "SELECT `sq_tbl_staff`.`last_name` AS `amount`, count(*) AS `n` FROM `payment` AS " +
				"`sq_tbl_payment` INNER JOIN `staff` AS `sq_tbl_staff` ON `sq_tbl_payment`.`staff_id` = " +
				"`sq_tbl_staff`.`staff_id` GROUP BY `sq_tbl_staff`.`last_name` HAVING " +
				"max(`sq_tbl_payment`.`amount`) > 5",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `amount` FROM `staff` AS `sq_tbl_staff` WHERE FALSE",
			},
		},
		{
			name: "having_sum_join",
			in: ".payment | join(.staff, .staff_id) | .staff.last_name, sum(.amount):amount | " +
				"group_by(.staff.last_name) | having(sum(.amount) > 5)",
			want: "SELECT `sq_tbl_staff`.`last_name`, CAST(sum(`amount`) AS BIGNUMERIC) AS `amount` FROM " +
				"`payment` AS `sq_tbl_payment` INNER JOIN `staff` AS `sq_tbl_staff` ON " +
				"`sq_tbl_payment`.`staff_id` = `sq_tbl_staff`.`staff_id` GROUP BY " +
				"`sq_tbl_staff`.`last_name` HAVING CAST(sum(`sq_tbl_payment`.`amount`) AS BIGNUMERIC) > 5",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `amount` FROM `staff` AS `sq_tbl_staff` WHERE FALSE",
			},
		},
		{
			name: "own_name_join",
			in: ".payment | join(.customer, .customer_id) | .amount:amount, count:n | group_by(.amount) " +
				"| having(max(.amount) > 5)",
			want: "SELECT `amount` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` INNER " +
				"JOIN `customer` AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = " +
				"`sq_tbl_customer`.`customer_id` GROUP BY `amount` HAVING max(`amount`) > 5",
		},
		{
			name: "own_name_join_before",
			in: ".payment | join(.customer, .customer_id) | group_by(.amount) | having(max(.amount) > 5) " +
				"| .amount:amount, count:n",
			want: "SELECT `amount` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` INNER " +
				"JOIN `customer` AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = " +
				"`sq_tbl_customer`.`customer_id` GROUP BY `amount` HAVING max(`amount`) > 5",
		},
		{
			name: "order_by_key",
			in:   ".payment | group_by(.amount, .staff_id) | order_by(.amount) | .staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id` ORDER BY `sq_tbl_payment`.`amount`",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			// BigQuery gets k's expression, in which amount is the payment table's.
			name: "having_expr_join",
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, max(.amount):k, count:K | " +
				"group_by(.customer.store_id) | having(.k > 11.5)",
			want: "SELECT `sq_tbl_customer`.`store_id` AS `amount`, max(`amount`) AS `k`, count(*) AS `K` FROM " +
				"`payment` AS `sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON " +
				"`sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id` GROUP BY " +
				"`sq_tbl_customer`.`store_id` HAVING (max(`sq_tbl_payment`.`amount`)) > 11.5",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `amount` FROM `customer` AS `sq_tbl_customer` WHERE FALSE",
			},
		},
		{
			// BigQuery gets the alias of k, so sq doesn't ask for amount.
			name: "having_alias_join",
			in: ".payment | join(.customer, .customer_id) | .amount:k, .customer.store_id:amount, count:K | " +
				"group_by(.k, .customer.store_id) | having(.k > 3)",
			want: "SELECT `amount` AS `k`, `sq_tbl_customer`.`store_id` AS `amount`, count(*) AS `K` FROM " +
				"`payment` AS `sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON " +
				"`sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id` GROUP BY `k`, " +
				"`sq_tbl_customer`.`store_id` HAVING `k` > 3",
		},
		{
			name: "having_expr",
			in: ".payment | .payment_id, .staff_id | unique | .staff_id:k, .staff_id+10:STAFF_ID, " +
				"count:n | group_by(.k) | having(.STAFF_ID > 11)",
			want: "SELECT `staff_id` AS `k`, `staff_id`+10 AS `STAFF_ID`, count(*) AS `n` FROM (SELECT " +
				"DISTINCT `payment_id`, `staff_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` " +
				"GROUP BY `sq_tbl_payment`.`staff_id` HAVING (`sq_tbl_payment`.`staff_id`+10) > 11",
		},
		{
			// The HAVING holds the expression of k, since K has the same name.
			name: "having_expr_reads_col",
			in: ".payment | 100-.staff_id:staff_id, (.staff_id+max(.amount)):k, count:K | group_by(.staff_id) | " +
				"having(.k > 13.5) | .[0:5] | where(.K > 0)",
			want: "SELECT * FROM (SELECT 100-`staff_id` AS `staff_id`, (`staff_id`+max(`amount`)) AS `k`, " +
				"count(*) AS `K_1` FROM `payment` AS `sq_tbl_payment` GROUP BY `sq_tbl_payment`.`staff_id` " +
				"HAVING ((`sq_tbl_payment`.`staff_id`+max(`amount`))) > 13.5 LIMIT 5 OFFSET 0) `sq_tbl_payment` " +
				"WHERE `sq_tbl_payment`.`K_1` > 0",
		},
		{
			// The key k is a column of a table that isn't known, whose name
			// another result column takes.
			name: "result_col_of_unknown_table",
			in: ".payment | join(.customer, .customer_id) | .amount:k, .customer.store_id:amount, count:K | " +
				"group_by(.k, .customer.store_id) | having(.k > 3) | .[0:99] | where(.K > 1)",
			want: "SELECT * FROM (SELECT `amount` AS `k`, `sq_tbl_customer`.`store_id` AS `amount`, count(*) AS `K_1` " +
				"FROM `payment` AS `sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` " +
				"ON `sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id` " +
				"GROUP BY `k`, `sq_tbl_customer`.`store_id` HAVING `k` > 3 LIMIT 99 OFFSET 0) `sq_tbl_payment` " +
				"WHERE `sq_tbl_payment`.`K_1` > 1",
		},
		{
			name: "aggregate_join",
			in:   ".payment | join(.customer, .customer_id) | max(.amount):store_id, count:n | group_by(.store_id)",
			want: "SELECT max(`amount`) AS `store_id`, count(*) AS `n` " +
				"FROM `payment` AS `sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` " +
				"ON `sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id` " +
				"GROUP BY `sq_tbl_customer`.`store_id`",
			asks: []string{
				"SELECT `store_id` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `store_id` FROM `customer` AS `sq_tbl_customer` WHERE FALSE",
			},
		},
		{
			// The GROUP BY can't name a rownum(), so nothing is asked.
			name: "rownum", in: ".payment | group_by(.customer_id) | order_by(.customer_id) | rownum():customer_id",
			want: "SELECT (row_number() OVER (ORDER BY `sq_tbl_payment`.`customer_id`)) AS `customer_id` " +
				"FROM `payment` AS `sq_tbl_payment` GROUP BY `sq_tbl_payment`.`customer_id` " +
				"ORDER BY `sq_tbl_payment`.`customer_id`",
		},
	})
}

// TestQuery_TakenName_Clauses checks names in a GROUP BY and HAVING that a result
// column takes, for each way in which the names of the two clauses, the group key
// and the result column can relate.
func TestQuery_TakenName_Clauses(t *testing.T) {
	testQueries(t, []queryTest{
		{
			name: "having_key_other_case",
			in:   ".payment | group_by(.amount, .staff_id) | having(.AMOUNT > 3) | .staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id` HAVING `sq_tbl_payment`.`amount` > 3",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "having_key_other_case_before",
			in:   ".payment | group_by(.AMOUNT, .staff_id) | having(.amount > 3) | .staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`AMOUNT`, `staff_id` HAVING `sq_tbl_payment`.`AMOUNT` > 3",
			asks: []string{
				"SELECT `AMOUNT` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "having_key_with_table",
			in: ".payment | .staff_id:amount, count:n | group_by(.payment.amount, .staff_id) | " +
				"having(.amount > 1)",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id` HAVING `sq_tbl_payment`.`amount` > 1",
		},
		{
			name: "having_key_with_table_expr",
			in: ".payment | group_by(.payment.amount, .staff_id) | having((.AMOUNT+1) > 4) | " +
				".staff_id:amount, count:n",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id` HAVING (`sq_tbl_payment`.`amount`+1) > 4",
		},
		{
			name: "having_key_with_table_join",
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, count:n | " +
				"group_by(.payment.amount, .customer.store_id) | having(.Amount > 3)",
			want: "SELECT `sq_tbl_customer`.`store_id` AS `amount`, count(*) AS `n` FROM `payment` AS " +
				"`sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = " +
				"`sq_tbl_customer`.`customer_id` GROUP BY `sq_tbl_payment`.`amount`, `sq_tbl_customer`.`store_id` " +
				"HAVING `sq_tbl_payment`.`amount` > 3",
		},
		{
			// The key k is the column that the HAVING names.
			name: "having_input_of_key",
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, (.amount):k, count:n " +
				"| group_by(.k, .customer.store_id) | having(.amount > 3)",
			want: "SELECT `sq_tbl_customer`.`store_id` AS `amount`, (`amount`) AS `k`, count(*) AS `n` FROM " +
				"`payment` AS `sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON " +
				"`sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id` GROUP BY `k`, " +
				"`sq_tbl_customer`.`store_id` HAVING `sq_tbl_payment`.`amount` > 3",
			asks: []string{
				"SELECT `k` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `k` FROM `customer` AS `sq_tbl_customer` WHERE FALSE",
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `amount` FROM `customer` AS `sq_tbl_customer` WHERE FALSE",
			},
		},
		{
			name: "exact_name",
			in:   ".payment | .staff_id:amount, count:n | group_by(.amount, .staff_id)",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id`",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "exact_name_having",
			in:   ".payment | .staff_id:amount, count:n | group_by(.amount, .staff_id) | having(.amount > 3)",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP " +
				"BY `sq_tbl_payment`.`amount`, `staff_id` HAVING `sq_tbl_payment`.`amount` > 3",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "exact_name_join",
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, count:n | " +
				"group_by(.amount, .customer.store_id)",
			want: "SELECT `sq_tbl_customer`.`store_id` AS `amount`, count(*) AS `n` FROM `payment` AS " +
				"`sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = " +
				"`sq_tbl_customer`.`customer_id` GROUP BY `sq_tbl_payment`.`amount`, `sq_tbl_customer`.`store_id`",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
				"SELECT `amount` FROM `customer` AS `sq_tbl_customer` WHERE FALSE",
			},
		},
		{
			name: "exact_name_not_a_col",
			in:   ".payment | .staff_id:k, count:n | group_by(.k) | having(.K > 1)",
			want: "SELECT `staff_id` AS `k`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP BY `k` " +
				"HAVING `K` > 1",
			asks: []string{
				"SELECT `k` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			// After a subquery, the name is the result column's on every database.
			name: "exact_name_unique",
			in:   ".payment | unique | .staff_id:amount, count:n | group_by(.amount)",
			want: "SELECT `staff_id` AS `amount`, count(*) AS `n` FROM (SELECT DISTINCT * FROM `payment` AS " +
				"`sq_tbl_payment`) `sq_tbl_payment` GROUP BY `sq_tbl_payment`.`staff_id`",
		},
		{
			name: "exact_name_const",
			in:   ".payment | 5:amount, count:n | group_by(.amount) | having(.amount > 3)",
			want: "SELECT 5 AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` GROUP BY " +
				"`sq_tbl_payment`.`amount` HAVING `sq_tbl_payment`.`amount` > 3",
			asks: []string{
				"SELECT `amount` FROM `payment` AS `sq_tbl_payment` WHERE FALSE",
			},
		},
		{
			name: "aggregate_having_key",
			in:   ".payment | max(.staff_id):amount, count:n | group_by(.amount) | having(.amount > 3)",
			want: "SELECT max(`staff_id`) AS `amount`, count(*) AS `n` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `sq_tbl_payment`.`amount` HAVING `sq_tbl_payment`.`amount` > 3",
		},
		{
			// The subquery has the column in another case, so nothing is asked.
			name: "aggregate_other_case_known_cols",
			in: ".payment | .payment_id, .amount, .staff_id | unique | max(.staff_id):AMOUNT, count:n | " +
				"group_by(.AMOUNT)",
			want: "SELECT max(`staff_id`) AS `AMOUNT`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, " +
				"`amount`, `staff_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY " +
				"`sq_tbl_payment`.`amount`",
		},
		{
			// The subquery has no such column, so the name is the aggregate's. A
			// query can't group by one, which is for BigQuery to report.
			name: "aggregate_known_cols",
			in: ".payment | .payment_id, .staff_id | unique | max(.staff_id):total, count:n | " +
				"group_by(.total)",
			want: "SELECT max(`staff_id`) AS `total`, count(*) AS `n` FROM (SELECT DISTINCT `payment_id`, " +
				"`staff_id` FROM `payment` AS `sq_tbl_payment`) `sq_tbl_payment` GROUP BY `total`",
		},
		{
			name: "two_names_unique_of_join",
			in: ".payment | join(.customer, .customer_id) | unique | " +
				"group_by(.amount, .store_id, .staff_id) | .staff_id:amount, .staff_id:store_id, count:n",
			want: "SELECT `staff_id` AS `amount`, `staff_id` AS `store_id`, count(*) AS `n` FROM (SELECT DISTINCT * FROM " +
				"`payment` AS `sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON " +
				"`sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id`) `sq_tbl_payment` GROUP BY " +
				"`sq_tbl_payment`.`amount`, `sq_tbl_payment`.`store_id`, `sq_tbl_payment`.`staff_id`",
			asks: []string{
				"SELECT `amount` FROM (SELECT * FROM `payment` AS `sq_tbl_payment` INNER JOIN `customer` " +
					"AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id`) " +
					"`sq_tbl_sq_subquery` WHERE FALSE",
				"SELECT `store_id` FROM (SELECT * FROM `payment` AS `sq_tbl_payment` INNER JOIN `customer` " +
					"AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = `sq_tbl_customer`.`customer_id`) " +
					"`sq_tbl_sq_subquery` WHERE FALSE",
			},
		},
		{
			// No result column takes the name amount, so it's not k's alias, which K takes.
			name: "result_col_of_unknown_table_not_taken",
			in: ".payment | join(.customer, .customer_id) | .amount:k, count:K | group_by(.k) | .[0:99] | " +
				"where(.K > 1)",
			want: "SELECT * FROM (SELECT `amount` AS `k`, count(*) AS `K_1` FROM `payment` AS " +
				"`sq_tbl_payment` INNER JOIN `customer` AS `sq_tbl_customer` ON `sq_tbl_payment`.`customer_id` = " +
				"`sq_tbl_customer`.`customer_id` GROUP BY `amount` LIMIT 99 OFFSET 0) `sq_tbl_payment` WHERE " +
				"`sq_tbl_payment`.`K_1` > 1",
		},
		{
			// The HAVING names an aggregate, and the group key isn't the column of that name.
			name: "aggregate_not_a_key",
			in: ".payment | .customer_id, max(.staff_id):amount | group_by(.customer_id) | having(.amount > " +
				"1)",
			want: "SELECT `customer_id`, max(`staff_id`) AS `amount` FROM `payment` AS `sq_tbl_payment` " +
				"GROUP BY `customer_id` HAVING `amount` > 1",
		},
	})
}

// TestQuery_GroupKeyTaken_Ambiguous checks a name that a result column has, and
// that more than one of the joined tables has.
func TestQuery_GroupKeyTaken_Ambiguous(t *testing.T) {
	const join = ".payment | join(.staff, .staff_id) "
	for _, tc := range []struct {
		in   string
		asks int
	}{
		{in: join + "| group_by(.staff_id, .staff.last_name) | .staff.last_name:staff_id, count:n", asks: 2},
		{
			in:   join + "| .staff.last_name:staff_id, count:n | group_by(.staff.last_name) | having(max(.staff_id) > 1)",
			asks: 2,
		},
		{
			// The keys show the tables.
			in: join + "| .staff.last_name:staff_id, count:n | " +
				"group_by(.payment.staff_id, .staff.staff_id, .staff.last_name) | having(.staff_id > 1)",
		},
	} {
		t.Run(tc.in, func(t *testing.T) {
			got, asked, err := renderSLQ(t, fakeColCheck, tc.in)
			require.Error(t, err, got)
			require.ErrorContains(t, err, "column {.staff_id} is ambiguous")
			require.Len(t, asked, tc.asks)
		})
	}
}

// TestQuery_GroupKeyTaken_KnownCols checks that sq asks nothing if the query
// shows the columns of its input, and the name isn't one of them.
func TestQuery_GroupKeyTaken_KnownCols(t *testing.T) {
	const unique = ".payment | .payment_id, .staff_id | unique | "
	for _, in := range []string{
		unique + ".staff_id:amount, count:n | group_by(.staff_id) | having(max(.amount) > 1)",
		unique + ".staff_id:AMOUNT, count:n | group_by(.amount)",
	} {
		t.Run(in, func(t *testing.T) {
			got, _, err := renderSLQ(t, nil, in)
			require.ErrorContains(t, err, "column {.amount} isn't selected by the subquery", got)
		})
	}
}

// TestQuery_GroupKeyTaken_AskFails checks that a query fails if sq can't find
// out what a name in it means.
func TestQuery_GroupKeyTaken_AskFails(t *testing.T) {
	const in = ".payment | group_by(.amount, .staff_id) | .staff_id:amount, count:n"
	for _, tc := range []struct {
		reason string
		msg    string
		code   int
	}{
		{code: http.StatusForbidden, reason: reasonAccessDenied, msg: "Access Denied: Table proj:ds.payment"},
		{code: http.StatusBadRequest, reason: reasonInvalidQuery, msg: "Column name amount is ambiguous at [1:8]"},
		// This isn't about the name that sq asked for.
		{code: http.StatusBadRequest, reason: reasonInvalidQuery, msg: "Unrecognized name: x at [1:44]"},
	} {
		t.Run(tc.msg, func(t *testing.T) {
			got, _, err := renderSLQ(t, func(*fakeReq) fakeResp { return respErr(tc.code, tc.reason, tc.msg) }, in)
			require.ErrorContains(t, err, tc.msg, got)
		})
	}
}
