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
// which renders as it always has. See #1583.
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
