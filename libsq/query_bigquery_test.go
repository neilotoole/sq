package libsq_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestQuery_BigQuery_Names checks that a name means the same in BigQuery as in
// DuckDB, by comparing the rows that each returns. BigQuery reads the name of a
// table in the FROM clause as the whole row, even if the table has a column of
// that name, and a name in a HAVING or GROUP BY as the result column of that
// name. Neither is an error, so the test checks values, not only the SQL. For
// that, see TestQuery_TableAlias in drivers/bigquery.
func TestQuery_BigQuery_Names(t *testing.T) {
	testCases := []struct {
		name string
		in   string
		// duck is the query for DuckDB, if it's not the same.
		duck string
		// wantCount is the number of rows, so that a query that returns none
		// can't pass.
		wantCount int
		// ordered is true if the query sorts all its rows.
		ordered bool
	}{
		{
			name: "hidden_sort_key", ordered: true, wantCount: 5,
			in: ".city | .city, .country_id | order_by(.city_id) | .[0:5] | where(.country_id > 3)",
		},
		{
			name: "join_on_null", wantCount: 600,
			in: ".city | left_join(.country, .city.country_id == .country.country_id && .city == null) | .country.country",
		},
		{
			name: "join_on_not_null", wantCount: 600,
			in: ".city | left_join(.country, .city.country_id == .country.country_id && .city != null) | .country.country",
		},
		{
			name: "join_on_contains", wantCount: 600,
			in: ".city | left_join(.country, .city.country_id == .country.country_id && " +
				`contains(.city, "a")) | .country.country`,
		},
		{
			name: "group_by_func", wantCount: 603,
			in:   ".address | max(.address):address, count:n | group_by(_to_json_string(.address))",
			duck: ".address | max(.address):address, count:n | group_by(_to_json(.address))",
		},
		{
			// Two cities have the same name.
			name: "group_by_func_same_name", wantCount: 599,
			in:   ".city | max(.city):city, count:n | group_by(_to_json_string(.city))",
			duck: ".city | max(.city):city, count:n | group_by(_to_json(.city))",
		},
		{
			name: "subquery_where", ordered: true, wantCount: 2,
			in: ".city | order_by(.city_id) | .[0:5] | where(.city_id > 3)",
		},
		{
			name: "join_order_by", ordered: true, wantCount: 600,
			in: ".city | join(.country, .country_id) | .city.city, .country.country | order_by(.city, .country)",
		},
		{
			name: "subquery_group_by", wantCount: 599,
			in: ".city | unique | .city, count:n | group_by(.city)",
		},
		{
			name: "order_by_other_col", wantCount: 600,
			in: ".city | .city, .country_id | order_by(.city.country_id)",
		},
		{
			name: "order_by_table_cols", ordered: true, wantCount: 600,
			in: ".city | .city, .country_id | order_by(.city.country_id, .city.city)",
		},
		{
			name: "table_alias", ordered: true, wantCount: 600,
			in: ".city:country_id | .country_id, .city_id | order_by(.country_id, .city_id)",
		},
		{
			name: "table_alias_same_as_col", ordered: true, wantCount: 603,
			in: ".address:city | .city.address, .address_id | order_by(.address_id)",
		},
		{
			name: "other_case", ordered: true, wantCount: 600,
			in: ".city:CITY | .city, .city_id | order_by(.city, .city_id)",
		},
		{
			name: "rownum", ordered: true, wantCount: 600,
			in: ".city | .city_id, rownum():n | order_by(.city, .city_id)",
		},
		{
			name: "star_order_by", ordered: true, wantCount: 600,
			in: ".city | order_by(.city, .city_id)",
		},
		{
			name: "self_join", ordered: true, wantCount: 600,
			in: ".city:a | join(.city:city, .a.city_id == .city.city_id) | " +
				".a.city:x, .city.city:y, .city.city_id | order_by(.city_id)",
		},
		{
			name: "having_renamed", wantCount: 2,
			in: ".payment | .staff_id:amount, count:n | group_by(.staff_id) | having(max(.amount) > 5)",
		},
		{
			name: "having_aggregate", wantCount: 395,
			in: ".payment | .customer_id, sum(.amount):amount | group_by(.customer_id) | having(sum(.amount) > 100)",
		},
		{
			// Every address starts with a digit, and most districts are after "M".
			name: "having_named_as_table", wantCount: 0,
			in: `.address | .district:address, count:n | group_by(.district) | having(max(.address) > "M")`,
		},
		{
			name: "having_named_as_table_digit", wantCount: 155,
			in: `.address | .district:address, count:n | group_by(.district) | having(max(.address) > "5")`,
		},
		{
			name: "group_by_before_projection", wantCount: 35,
			in: ".payment | group_by(.amount, .staff_id) | .staff_id:amount, count:n",
		},
		{
			// Here, a name in a function's arguments is the table's column.
			name: "group_by_func_renamed", wantCount: 19,
			in: ".payment | max(.staff_id):amount, count:n | group_by(_abs(.amount))",
		},
		{
			name: "order_by_renamed", ordered: true, wantCount: 16049,
			in: ".payment | .staff_id:amount, .payment_id | order_by(.payment.amount, .payment_id)",
		},
		{
			name: "group_key_unique", wantCount: 35,
			in: ".payment | unique | group_by(.amount, .staff_id) | .staff_id:amount, count:n",
		},
		{
			name: "group_key_unique_having", wantCount: 26,
			in: ".payment | unique | group_by(.amount, .staff_id) | having(.amount > 3) | .staff_id:amount, count:n",
		},
		{
			name: "group_key_range", wantCount: 19,
			in: ".payment | order_by(.payment_id) | .[0:100] | group_by(.amount, .staff_id) | " +
				".staff_id:amount, count:n",
		},
		{
			name: "group_key_named_as_table", wantCount: 600,
			in: ".city | unique | group_by(.city, .country_id) | .country_id:city, count:n",
		},
		{
			name: "group_key_other_case", wantCount: 35,
			in: ".payment | .staff_id:AMOUNT, count:n | group_by(.amount, .staff_id)",
		},
		{
			name: "group_key_other_case_having", wantCount: 26,
			in: ".payment | .staff_id:AMOUNT, count:n | group_by(.amount, .staff_id) | having(.amount > 3)",
		},
		{
			name: "group_key_other_case_unique", wantCount: 35,
			in: ".payment | unique | .staff_id:AMOUNT, count:n | group_by(.amount, .staff_id)",
		},
		{
			name: "group_key_other_case_join", wantCount: 35,
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:AMOUNT, count:n | " +
				"group_by(.amount, .customer.store_id)",
		},
		{
			name: "group_key_join", wantCount: 35,
			in: ".payment | join(.customer, .customer_id) | group_by(.amount, .customer.store_id) | " +
				".customer.store_id:amount, count:n",
		},
		{
			name: "group_key_unique_of_join", wantCount: 35,
			in: ".payment | join(.customer, .customer_id) | unique | group_by(.amount, .staff_id) | " +
				".staff_id:amount, count:n",
		},
		{
			name: "group_key_sorted", wantCount: 35,
			in: ".payment | group_by(.amount, .staff_id) | order_by(.amount) | .staff_id:amount, count:n",
		},
		{
			name: "group_key_aggregate_join", wantCount: 2,
			in: ".payment | join(.customer, .customer_id) | max(.amount):store_id, count:n | group_by(.store_id)",
		},
		{
			name: "group_key_is_alias", wantCount: 599,
			in: ".payment | group_by(.k) | .customer_id:k, count:n",
		},
		{
			name: "group_key_is_alias_unique", wantCount: 599,
			in: ".payment | unique | group_by(.k) | .customer_id:k, count:n",
		},
		{
			name: "group_key_is_alias_join", wantCount: 2,
			in: ".payment | join(.customer, .customer_id) | group_by(.k) | .customer.store_id:k, count:n",
		},
		{
			name: "group_key_is_alias_other_case", wantCount: 599,
			in: ".payment | .customer_id:K, count:n | group_by(.k)",
		},
		{
			name: "group_key_same_col", wantCount: 11,
			in: ".payment | join(.customer, .customer_id) | .amount:amount, count:n | group_by(.amount) | " +
				"having(max(.amount) > 5)",
		},
		{
			name: "group_key_same_col_before", wantCount: 11,
			in: ".payment | join(.customer, .customer_id) | group_by(.amount) | having(max(.amount) > 5) | " +
				".amount:amount, count:n",
		},
		{
			name: "group_key_col_of_unknown_table", wantCount: 22,
			in: ".payment | join(.customer, .customer_id) | .amount:k, .customer.store_id:amount, count:K | " +
				"group_by(.k, .customer.store_id) | having(.k > 3) | .[0:99] | where(.K > 1)",
		},
		{
			name: "having_arg_join", wantCount: 2,
			in: ".payment | join(.staff, .staff_id) | .staff.last_name:amount, count:n | " +
				"group_by(.staff.last_name) | having(max(.amount) > 5)",
		},
		{
			name: "having_expr_join", wantCount: 2,
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, max(.amount):k, count:K | " +
				"group_by(.customer.store_id) | having(.k > 11.5) | .[0:5] | where(.K > 0)",
		},
		{
			name: "having_expr", wantCount: 1,
			in: ".payment | 100-.staff_id:staff_id, (.staff_id+max(.amount)):k, count:K | " +
				"group_by(.staff_id) | having(.k > 13.5) | .[0:5] | where(.K > 0)",
		},
		{
			// DuckDB doesn't let a function's argument in a HAVING name an alias.
			name: "having_arg_is_alias", wantCount: 1,
			in:   ".payment | .staff_id:k, count:n | group_by(.k) | having(max(.k) > 1)",
			duck: ".payment | .staff_id:k, count:n | group_by(.staff_id) | having(max(.staff_id) > 1)",
		},
		{
			name: "having_other_case", wantCount: 26,
			in: ".payment | group_by(.amount, .staff_id) | having(.AMOUNT > 3) | .staff_id:amount, count:n",
		},
		{
			name: "having_other_case_expr", wantCount: 26,
			in: ".payment | group_by(.AMOUNT, .staff_id) | having((.amount+1) > 4) | .staff_id:amount, count:n",
		},
		{
			name: "having_key_with_table", wantCount: 31,
			in: ".payment | .staff_id:amount, count:n | group_by(.payment.amount, .staff_id) | having(.amount > 1)",
		},
		{
			name: "having_key_with_table_join", wantCount: 26,
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, count:n | " +
				"group_by(.payment.amount, .customer.store_id) | having(.Amount > 3)",
		},
		{
			name: "having_input_of_key", wantCount: 26,
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, (.amount):k, count:n " +
				"| group_by(.k, .customer.store_id) | having(.amount > 3)",
		},
		{
			name: "group_key_exact_name", wantCount: 35,
			in: ".payment | .staff_id:amount, count:n | group_by(.amount, .staff_id)",
		},
		{
			name: "group_key_exact_name_having", wantCount: 26,
			in: ".payment | .staff_id:amount, count:n | group_by(.amount, .staff_id) | having(.amount > 3)",
		},
		{
			name: "group_key_exact_name_join", wantCount: 35,
			in: ".payment | join(.customer, .customer_id) | .customer.store_id:amount, count:n | " +
				"group_by(.amount, .customer.store_id)",
		},
		{
			name: "group_key_const", wantCount: 14,
			in: ".payment | 5:amount, count:n | group_by(.amount) | having(.amount > 3)",
		},
		{
			name: "group_key_aggregate_having", wantCount: 14,
			in: ".payment | max(.staff_id):amount, count:n | group_by(.amount) | having(.amount > 3)",
		},
		{
			name: "group_key_aggregate_known_cols", wantCount: 19,
			in: ".payment | .payment_id, .amount, .staff_id | unique | max(.staff_id):AMOUNT, count:n | " +
				"group_by(.AMOUNT)",
		},
		{
			name: "group_key_two_names", wantCount: 64,
			in: ".payment | join(.customer, .customer_id) | unique | group_by(.amount, .store_id, .staff_id) " +
				"| .staff_id:amount, .staff_id:store_id, count:n",
		},
		{
			name: "group_key_alias_other_case", wantCount: 16,
			in: ".payment | join(.customer, .customer_id) | .amount:k, count:K | group_by(.k) | .[0:99] | " +
				"where(.K > 1)",
		},
		{
			name: "group_key_exact_name_unique", wantCount: 2,
			in: ".payment | unique | .staff_id:amount, count:n | group_by(.amount)",
		},
		{
			name: "group_key_is_alias_having", wantCount: 1,
			in: ".payment | .staff_id:k, count:n | group_by(.k) | having(.K > 1)",
		},
	}

	th := testh.New(t)
	th.Source(sakila.BQ) // Skips the test if there's no BigQuery source.

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rows := func(handle, slq string) []string {
				sink, err := th.QuerySLQ(handle+" | "+slq, nil)
				require.NoError(t, err)
				got := make([]string, len(sink.Recs))
				for i, rec := range sink.Recs {
					vals := make([]string, len(rec))
					for j, val := range rec {
						vals[j] = comparableValue(val)
					}
					got[i] = strings.Join(vals, " | ")
				}
				if !tc.ordered {
					slices.Sort(got)
				}
				return got
			}

			duck := tc.duck
			if duck == "" {
				duck = tc.in
			}
			want := rows(sakila.Duck, duck)
			require.Len(t, want, tc.wantCount)
			require.Equal(t, want, rows(sakila.BQ, tc.in))
		})
	}
}

// comparableValue returns val, a value of a record, as text that's the same for
// each database: a number has no trailing zeros, and a time is in UTC.
func comparableValue(val any) string {
	switch val := val.(type) {
	case decimal.Decimal:
		return val.String()
	case time.Time:
		return val.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(val)
	}
}
