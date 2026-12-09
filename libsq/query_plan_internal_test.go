package libsq

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/lg"
)

// TestPlanQuery tests how planQuery splits a query's segments into chunks,
// each of which renders as one SELECT, and how it places a group_by with the
// aggregate projection that it groups. See #1583.
//
//nolint:lll
func TestPlanQuery(t *testing.T) {
	testCases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "unique-count",
			in:   `@sakila | .actor | .first_name | unique | count`,
			want: []string{
				`@sakila | .actor | .first_name | unique`,
				`count`,
			},
		},
		{
			// The where filters the rows before they're grouped, and the
			// order_by and the row range apply to the groups: one SELECT.
			name: "group-by-range-where-aggregate",
			in:   `@sakila | .payment | group_by(.customer_id) | order_by(.customer_id) | .[0:3] | where(.amount > 5) | .customer_id, count`,
			want: []string{
				`@sakila | .payment | where(.amount>5) | group_by(.customer_id) | .customer_id,count | order_by(.customer_id) | .[0:3]`,
			},
		},
		{
			// The join applies before the grouping, and the unique after
			// the row range.
			name: "group-by-range-unique-join-aggregate",
			in:   `@sakila | .customer | group_by(.customer.customer_id) | order_by(.customer.customer_id) | .[0:3] | unique | join(.payment, .customer_id) | .customer.customer_id, count:n`,
			want: []string{
				`@sakila | .customer | join(.payment,.customer_id) | group_by(.customer.customer_id) | .customer.customer_id,count:n | order_by(.customer.customer_id) | .[0:3]`,
				`unique`,
			},
		},
		{
			// The where reads the amt alias of the projection before it, as
			// a subquery, and the grouping follows the where.
			name: "unique-group-by-where-alias-range-aggregate",
			in:   `@sakila | .payment | .customer_id, .amount, .payment_id | unique | .customer_id, .amount:amt | group_by(.customer_id) | where(.amt > 3) | order_by(.customer_id) | .[0:3] | .customer_id, count:n`,
			want: []string{
				`@sakila | .payment | .customer_id,.amount,.payment_id | unique`,
				`.customer_id,.amount:amt`,
				`where(.amt>3) | group_by(.customer_id) | .customer_id,count:n | order_by(.customer_id) | .[0:3]`,
			},
		},
		{
			// The order_by follows the row range: it sorts the range's groups.
			name: "group-by-range-order-by-aggregate",
			in:   `@sakila | .payment | group_by(.customer_id) | .[0:20] | order_by(.n-) | .customer_id:c, count:n`,
			want: []string{
				`@sakila | .payment | group_by(.customer_id) | .customer_id:c,count:n | .[0:20]`,
				`order_by(.n-)`,
			},
		},
		{
			// The group_by and the having group the aggregate projection
			// before them, across the row range: nothing moves.
			name: "aggregate-range-group-by-having",
			in:   `@sakila | .payment | .customer_id, count:n | order_by(.customer_id) | .[0:3] | group_by(.customer_id) | having(.n > 1)`,
			want: []string{
				`@sakila | .payment | .customer_id,count:n | order_by(.customer_id) | .[0:3] | group_by(.customer_id) | having(.n>1)`,
			},
		},
		{
			// The having stays with the group_by.
			name: "range-group-by-having-where-aggregate",
			in:   `@sakila | .payment | order_by(.payment_id) | .[0:40] | group_by(.customer_id) | having(sum(.amount) > 50) | where(.amount > 3) | .customer_id, sum(.amount):amount`,
			want: []string{
				`@sakila | .payment | order_by(.payment_id) | .[0:40]`,
				`where(.amount>3) | group_by(.customer_id) | having(sum(.amount)>50) | .customer_id,sum(.amount):amount`,
			},
		},
		{
			// Without an aggregate projection, the group_by applies at its
			// position.
			name: "range-group-by-no-aggregate",
			in:   `@sakila | .actor | order_by(.actor_id) | .[0:5] | group_by(.first_name) | .first_name`,
			want: []string{
				`@sakila | .actor | order_by(.actor_id) | .[0:5]`,
				`group_by(.first_name) | .first_name`,
			},
		},
		{
			// The where reads amount, which the unique didn't keep: it reads
			// the unique's rows as a subquery, which doesn't select amount.
			name: "unique-where-dropped-col",
			in:   `@sakila | .payment | .customer_id | unique | where(.amount > 10) | count`,
			want: []string{
				`@sakila | .payment | .customer_id | unique`,
				`where(.amount>10) | count`,
			},
		},
		{
			// The where reads columns that the unique kept, one by the name
			// that its alias replaced, and one in another case: it filters
			// in the same SELECT.
			name: "unique-where-kept-cols",
			in:   `@sakila | .actor | .first_name:fn, .last_name | unique | where(.first_name == "NICK" && .LAST_NAME != "WAHLBERG") | count`,
			want: []string{
				`@sakila | .actor | .first_name:fn,.last_name | unique | where(.first_name=="NICK"&&.LAST_NAME!="WAHLBERG")`,
				`count`,
			},
		},
		{
			// Without a projection, the unique keeps every column.
			name: "unique-where-no-projection",
			in:   `@sakila | .film | unique | where(.length > 180) | count`,
			want: []string{
				`@sakila | .film | unique | where(.length>180)`,
				`count`,
			},
		},
		{
			// The unique kept the actor's actor_id, not the film_actor's.
			name: "join-unique-where-other-table-col",
			in:   `@sakila | .actor | join(.film_actor, .actor_id) | .actor.actor_id | unique | where(.film_actor.actor_id > 190)`,
			want: []string{
				`@sakila | .actor | join(.film_actor,.actor_id) | .actor.actor_id | unique`,
				`where(.film_actor.actor_id>190)`,
			},
		},
		{
			// The order_by sorts on actor_id, which the unique didn't keep.
			name: "unique-order-by-dropped-col",
			in:   `@sakila | .actor | .first_name | unique | order_by(.actor_id) | .[0:3]`,
			want: []string{
				`@sakila | .actor | .first_name | unique`,
				`order_by(.actor_id) | .[0:3]`,
			},
		},
		{
			// The order_by sorts on a column that the unique kept, by the
			// name that its alias replaced, and on a result column's alias.
			name: "unique-order-by-kept-cols",
			in:   `@sakila | .actor | .first_name:fn, .actor_id+1:n | unique | order_by(.first_name, .n-) | .[0:3]`,
			want: []string{
				`@sakila | .actor | .first_name:fn,.actor_id+1:n | unique | order_by(.first_name,.n-) | .[0:3]`,
			},
		},
		{
			// In a SELECT that reads from a table, a column that the unique
			// kept with its table is the column of that name.
			name: "unique-where-kept-col-qualified",
			in:   `@sakila | .actor | .actor.first_name:fn | unique | where(.first_name == "NICK")`,
			want: []string{
				`@sakila | .actor | .actor.first_name:fn | unique | where(.first_name=="NICK")`,
			},
		},
		{
			// After a subquery, the second unique kept the payment's amount,
			// which the subquery selects as x. The where reads the
			// subquery's amount column, which is another column: it doesn't
			// filter in the same SELECT.
			name: "unique-qualified-col-unique-where",
			in:   `@sakila | .payment | .customer_id:amount, .amount:x | unique | .payment.amount | unique | where(.amount > 300) | count`,
			want: []string{
				`@sakila | .payment | .customer_id:amount,.amount:x | unique`,
				`.payment.amount | unique`,
				`where(.amount>300) | count`,
			},
		},
		{
			// As above, the other way round: the second unique kept the
			// subquery's amount column, and the where reads the payment's.
			name: "unique-col-unique-where-qualified",
			in:   `@sakila | .payment | .customer_id:amount, .amount:x | unique | .amount | unique | where(.payment.amount > 11) | count`,
			want: []string{
				`@sakila | .payment | .customer_id:amount,.amount:x | unique`,
				`.amount | unique`,
				`where(.payment.amount>11) | count`,
			},
		},
		{
			// After a subquery, a column that the unique kept is read the
			// way it's written, in the same SELECT.
			name: "unique-col-unique-where",
			in:   `@sakila | .actor | .first_name, .last_name | unique | .first_name:fn | unique | where(.first_name == "NICK")`,
			want: []string{
				`@sakila | .actor | .first_name,.last_name | unique`,
				`.first_name:fn | unique | where(.first_name=="NICK")`,
			},
		},
		{
			// After a subquery, names are matched in their exact case: the
			// second unique didn't keep X.
			name: "unique-col-unique-where-other-case",
			in:   `@sakila | .actor | .actor_id:x, 1000-.actor_id:X | unique | .x | unique | where(.X > 900)`,
			want: []string{
				`@sakila | .actor | .actor_id:x,1000-.actor_id:X | unique`,
				`.x | unique`,
				`where(.X>900)`,
			},
		},
		{
			// Likewise for an alias, in an order_by: the second unique kept
			// a, not A.
			name: "unique-alias-unique-order-by-other-case",
			in:   `@sakila | .actor | .actor_id:A, .first_name | unique | .first_name:a | unique | order_by(.A)`,
			want: []string{
				`@sakila | .actor | .actor_id:A,.first_name | unique`,
				`.first_name:a | unique`,
				`order_by(.A)`,
			},
		},
		{
			name: "unique-alias-unique-order-by-same-case",
			in:   `@sakila | .actor | .actor_id:A, .first_name | unique | .first_name:a | unique | order_by(.a)`,
			want: []string{
				`@sakila | .actor | .actor_id:A,.first_name | unique`,
				`.first_name:a | unique | order_by(.a)`,
			},
		},
		{
			// The projection selects the payment's amount, which the
			// subquery holds as x, under the name of another of the
			// subquery's columns: the where reads the projection's column.
			name: "unique-qualified-col-where-result-col",
			in:   `@sakila | .payment | .customer_id:amount, .amount:x | unique | .payment.amount | where(.amount > 300)`,
			want: []string{
				`@sakila | .payment | .customer_id:amount,.amount:x | unique`,
				`.payment.amount`,
				`where(.amount>300)`,
			},
		},
		{
			// The subquery holds amount under its own name: the projection's
			// amount is the same column, and the where joins its SELECT.
			name: "unique-qualified-col-where-same-col",
			in:   `@sakila | .payment | .customer_id, .amount | unique | .payment.amount | where(.amount > 11 && .customer_id < 100)`,
			want: []string{
				`@sakila | .payment | .customer_id,.amount | unique`,
				`.payment.amount | where(.amount>11&&.customer_id<100)`,
			},
		},
		{
			// The subquery's columns aren't known: the projection's
			// first_name is the subquery's column of that name.
			name: "unique-all-qualified-col-where",
			in:   `@sakila | .actor | unique | .actor.first_name | where(.first_name == "NICK" && .last_name == "WAHLBERG")`,
			want: []string{
				`@sakila | .actor | unique`,
				`.actor.first_name | where(.first_name=="NICK"&&.last_name=="WAHLBERG")`,
			},
		},
		{
			// The order_by names x, which isn't a column of the subquery:
			// it can only be the projection's alias, so the projection joins
			// the order_by's SELECT.
			name: "unique-order-by-later-alias",
			in:   `@sakila | .actor | .first_name, .last_name | unique | order_by(.x-) | .first_name:x`,
			want: []string{
				`@sakila | .actor | .first_name,.last_name | unique`,
				`order_by(.x-) | .first_name:x`,
			},
		},
		{
			// The projection's alias would shadow the subquery's last_name,
			// which the order_by sorts on: the projection reads the order_by's
			// SELECT as a subquery.
			name: "unique-order-by-shadowing-alias",
			in:   `@sakila | .actor | .first_name, .last_name | unique | order_by(.last_name-) | .first_name:last_name`,
			want: []string{
				`@sakila | .actor | .first_name,.last_name | unique | order_by(.last_name-)`,
				`.first_name:last_name`,
			},
		},
		{
			// The row range ends the SELECT of the projection that the
			// group_by groups, so the order_by, written before that
			// projection, follows in the next SELECT.
			name: "group-by-range-order-by-aggregate",
			in:   `@sakila | .payment | group_by(.customer_id) | .[0:5] | order_by(.customer_id-) | .customer_id:n, count:customer_id`,
			want: []string{
				`@sakila | .payment | group_by(.customer_id) | .customer_id:n,count:customer_id | .[0:5]`,
				`order_by(.customer_id-)`,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := ast.Parse(lg.Discard(), tc.in)
			require.NoError(t, err)

			chunks, err := planQuery(a)
			require.NoError(t, err)

			got := make([]string, len(chunks))
			for i, chunk := range chunks {
				got[i] = chunk.Text()
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestPlanQuery_noUniqueOrRange verifies that a query that has neither a
// unique nor a row range isn't planned: it's one chunk, the query itself,
// which renders as one SELECT. See #1583.
//
//nolint:lll
func TestPlanQuery_noUniqueOrRange(t *testing.T) {
	testCases := []string{
		`@sakila | .actor`,
		`@sakila | .actor | where(.actor_id > 3) | .first_name | order_by(.first_name)`,
		`@sakila | .payment | .customer_id, count:n | group_by(.customer_id) | having(.n > 30)`,
		// A where that names an alias of the projection before it.
		`@sakila | .payment | .amount:amount | group_by(.customer_id) | where(.amount > 5) | .customer_id, count:n | order_by(.customer_id)`,
		// A where and a join between a group_by and its aggregate projection.
		`@sakila | .payment | group_by(.payment.customer_id) | where(.amount > 5) | join(.customer, .customer_id) | .payment.customer_id, count`,
	}

	for _, in := range testCases {
		t.Run(in, func(t *testing.T) {
			a, err := ast.Parse(lg.Discard(), in)
			require.NoError(t, err)

			chunks, err := planQuery(a)
			require.NoError(t, err)
			require.Len(t, chunks, 1)
			require.Same(t, a, chunks[0])
		})
	}
}
