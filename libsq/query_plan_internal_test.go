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
			// The subquery's columns are x and y, by their exact names. The
			// alias X has the name of neither, so the order_by names that
			// result column, and shares the projection's SELECT.
			name: "unique-order-by-later-alias-other-case",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.X-, .x) | .x:id, .y:X | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y | unique`,
				`.x,.y | order_by(.X-,.x) | .x:id,.y:X | .[0:3]`,
			},
		},
		{
			// The where reads the grouped query as a subquery, whose columns
			// are known. The projection's alias has the exact name of the
			// column that the order_by sorts on, so the projection reads the
			// order_by's SELECT as a subquery.
			name: "where-order-by-shadowing-alias-known-cols",
			in:   `@sakila | .payment | .customer_id, .amount | unique | .customer_id, count:n | group_by(.customer_id) | where(.n > 10) | order_by(.customer_id) | .n:customer_id | unique | .[0:3]`,
			want: []string{
				`@sakila | .payment | .customer_id,.amount | unique`,
				`.customer_id,count:n | group_by(.customer_id)`,
				`where(.n>10) | order_by(.customer_id)`,
				`.n:customer_id | unique | .[0:3]`,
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
		{
			// The order_by names its columns with their tables, so the
			// projection's customer_id alias doesn't shadow them: the
			// projection joins the order_by's SELECT.
			name: "unique-join-order-by-qualified-cols-shadowing-alias",
			in:   `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | order_by(.customer.customer_id-, .payment.payment_id) | .customer.customer_id:original, .payment.payment_id:customer_id | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.customer_id | unique`,
				`join(.customer,.customer_id) | order_by(.customer.customer_id-,.payment.payment_id) | .customer.customer_id:original,.payment.payment_id:customer_id | .[0:3]`,
			},
		},
		{
			// The unique renames the actor's actor_id to id, and the table
			// that it reads still has actor_id: the order_by follows the
			// unique in the first SELECT.
			name: "unique-qualified-alias-order-by-renamed-col",
			in:   `@sakila | .actor | .actor.actor_id:id, .actor.first_name:fn | unique | order_by(.actor_id-, .id) | .id, .fn:actor_id | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor.actor_id:id,.actor.first_name:fn | unique | order_by(.actor_id-,.id)`,
				`.id,.fn:actor_id | .[0:3]`,
			},
		},
		{
			// A projection of the unique's rows reads its columns, id and
			// fn. actor_id isn't one of them, though the unique selects the
			// actor's actor_id, as id: the order_by names the alias of the
			// projection that follows it, which shares its SELECT.
			name: "unique-qualified-alias-projection-order-by-later-alias",
			in:   `@sakila | .actor | .actor.actor_id:id, .actor.first_name:fn | unique | .id, .fn | order_by(.actor_id-, .id) | .id, .fn:actor_id | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor.actor_id:id,.actor.first_name:fn | unique`,
				`.id,.fn | order_by(.actor_id-,.id) | .id,.fn:actor_id | .[0:3]`,
			},
		},
		{
			// The order_by names its column with its table, which the
			// projection's alias can't shadow: the projection shares the row
			// range's SELECT.
			name: "order-by-qualified-col-range-shadowing-alias",
			in:   `@sakila | .actor | order_by(.actor.actor_id-) | .[0:3] | .first_name:actor_id`,
			want: []string{
				`@sakila | .actor | order_by(.actor.actor_id-) | .[0:3] | .first_name:actor_id`,
			},
		},
		{
			// The unique selects no z: the order_by names the alias of the
			// projection that follows it.
			name: "unique-qualified-alias-order-by-later-alias",
			in:   `@sakila | .actor | .actor.actor_id:id, .actor.first_name:fn | unique | order_by(.z-, .id) | .id, .fn:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor.actor_id:id,.actor.first_name:fn | unique`,
				`order_by(.z-,.id) | .id,.fn:z | .[0:3]`,
			},
		},
		{
			// The unique selects every column of the row range's SELECT,
			// whose columns are known: x isn't one of them, so the order_by
			// doesn't join the unique's SELECT.
			name: "range-unique-all-order-by-later-alias",
			in:   `@sakila | .actor | .first_name, .last_name | .[0:100000] | unique | order_by(.x-) | .first_name:x`,
			want: []string{
				`@sakila | .actor | .first_name,.last_name | .[0:100000]`,
				`unique`,
				`order_by(.x-) | .first_name:x`,
			},
		},
		{
			// As above, for the columns of an earlier unique: the second
			// unique keeps fn, and not actor_id.
			name: "unique-where-unique-all-order-by-kept-col",
			in:   `@sakila | .actor | .first_name:fn, .last_name | unique | where(.fn > "A") | unique | order_by(.fn)`,
			want: []string{
				`@sakila | .actor | .first_name:fn,.last_name | unique`,
				`where(.fn>"A") | unique | order_by(.fn)`,
			},
		},
		{
			name: "unique-where-unique-all-order-by-dropped-col",
			in:   `@sakila | .actor | .first_name:fn, .last_name | unique | where(.fn > "A") | unique | order_by(.actor_id)`,
			want: []string{
				`@sakila | .actor | .first_name:fn,.last_name | unique`,
				`where(.fn>"A") | unique`,
				`order_by(.actor_id)`,
			},
		},
		{
			// The projection's payment_id alias has the name of the column
			// that the order_by sorts on, and the projection names that
			// column's table: the order_by is known to sort on payment's
			// column, so the projection shares its SELECT.
			name: "join-order-by-range-swapped-col-names",
			in:   `@sakila | .payment | join(.customer, .customer_id) | order_by(.payment_id-) | .[0:3] | .payment.payment_id:staff_id, .payment.staff_id:payment_id, .customer.store_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.customer_id) | order_by(.payment_id-) | .[0:3] | .payment.payment_id:staff_id,.payment.staff_id:payment_id,.customer.store_id`,
			},
		},
		{
			// As above, without the sort column's table: the projection
			// reads the order_by's SELECT as a subquery.
			name: "join-order-by-range-shadowing-alias",
			in:   `@sakila | .payment | join(.customer, .customer_id) | order_by(.payment_id-) | .[0:3] | .payment.staff_id:payment_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.customer_id) | order_by(.payment_id-) | .[0:3]`,
				`.payment.staff_id:payment_id`,
			},
		},
		{
			// The table's columns aren't known, so n could be one of them:
			// the order_by follows the unique in the first SELECT.
			name: "unique-all-order-by-unknown-col-aggregate",
			in:   `@sakila | .payment | unique | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | unique | rownum():rn, .customer_id`,
			want: []string{
				`@sakila | .payment | unique | order_by(.n-,.customer_id)`,
				`.customer_id,count:n | group_by(.customer_id) | unique`,
				`rownum():rn,.customer_id`,
			},
		},
		{
			// As above, where the unique's columns are known: n can only be
			// the alias of the projection that follows the order_by.
			name: "unique-order-by-later-aggregate-alias-unique-rownum",
			in:   `@sakila | .payment | .payment_id, .customer_id | unique | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | unique | rownum():rn, .customer_id`,
			want: []string{
				`@sakila | .payment | .payment_id,.customer_id | unique`,
				`order_by(.n-,.customer_id) | .customer_id,count:n | group_by(.customer_id) | unique`,
				`rownum():rn,.customer_id`,
			},
		},
		{
			// The order_by sorts on customer's customer_id, the first result
			// column of that name. The projection after the row range names
			// payment's: in the order_by's SELECT, it would have the ORDER BY
			// name that column.
			name: "join-order-by-range-projection-other-table",
			in:   `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .payment.customer_id, .payment.payment_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.customer_id,.payment.payment_id | order_by(.customer_id-,.payment_id) | .[0:2]`,
				`.payment.customer_id,.payment.payment_id`,
			},
		},
		{
			// As above, where the projection names the table that the order_by
			// sorts on: it shares the order_by's SELECT.
			name: "join-order-by-range-projection-same-table",
			in:   `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .customer.customer_id, .payment.payment_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.payment_id | order_by(.customer_id-,.payment_id) | .[0:2] | .customer.customer_id,.payment.payment_id`,
			},
		},
		{
			// As above, where the projection names the sort column with no
			// table: the ORDER BY couldn't tell whose column it is.
			name: "join-order-by-range-projection-no-table",
			in:   `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id-) | .[0:2] | .payment_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.payment_id | order_by(.customer_id-) | .[0:2]`,
				`.payment_id`,
			},
		},
		{
			// The projection before the order_by names the sort column with no
			// table, so the projection after the row range doesn't change whose
			// column it is.
			name: "join-order-by-range-projection-key-without-table",
			in:   `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment_id, .amount | order_by(.payment_id) | .[0:2] | .payment.payment_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.payment.staff_id==.customer.customer_id) | .payment_id,.amount | order_by(.payment_id) | .[0:2] | .payment.payment_id`,
			},
		},
		{
			// The projection before the order_by names the sort column with
			// both tables, so the order_by sorts on the first of the two
			// result columns. Any projection after the row range would replace
			// them, and so reads a subquery, though it names each sort column
			// with the same tables.
			name: "join-order-by-range-projection-both-tables",
			in:   `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .customer.customer_id:a, .payment.customer_id:b, .payment.payment_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.customer_id,.payment.payment_id | order_by(.customer_id-,.payment_id) | .[0:2]`,
				`.customer.customer_id:a,.payment.customer_id:b,.payment.payment_id`,
			},
		},
		{
			// Without a join, a name can only be the one table's column,
			// whether or not a projection names it with its table.
			name: "order-by-range-projection-without-table",
			in:   `@sakila | .actor | .actor.actor_id, .first_name | order_by(.actor_id) | .[0:3] | .first_name`,
			want: []string{
				`@sakila | .actor | .actor.actor_id,.first_name | order_by(.actor_id) | .[0:3] | .first_name`,
			},
		},
		{
			// The order_by sorts on x, a column that the projection after it
			// selects under its own name, and on z, an alias that only that
			// projection defines: the two share a SELECT.
			name: "unique-order-by-column-and-later-alias",
			in:   `@sakila | .actor | .first_name:x, .actor_id:y | unique | .x, .y | order_by(.x, .z-) | .x:x, .y:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .first_name:x,.actor_id:y | unique`,
				`.x,.y | order_by(.x,.z-) | .x:x,.y:z | .[0:3]`,
			},
		},
		{
			// As above, where the projection gives the name x to an
			// expression, which shadows the order_by's sort column. The
			// order_by can't do without the projection, which defines z, so
			// the two share a SELECT all the same.
			name: "unique-order-by-later-alias-and-shadowed-column",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.z-, .x) | 1000-.x:x, .y:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y | unique`,
				`.x,.y | order_by(.z-,.x) | 1000-.x:x,.y:z | .[0:3]`,
			},
		},
		{
			// As above, where the order_by writes the alias in another case: Z
			// isn't the projection's z, so the order_by doesn't need the
			// projection, whose alias x shadows its sort column.
			name: "unique-order-by-column-and-later-alias-other-case",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.Z-, .x) | 1000-.x:x, .y:z`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y | unique`,
				`.x,.y | order_by(.Z-,.x)`,
				`1000-.x:x,.y:z`,
			},
		},
		{
			// As above, where the order_by sorts only on the subquery's
			// columns: the projection reads its SELECT as a subquery.
			name: "unique-order-by-columns-shadowing-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x, .y | order_by(.y-, .x) | 1000-.x:x, .y:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y | unique`,
				`.x,.y | order_by(.y-,.x)`,
				`1000-.x:x,.y:z | .[0:3]`,
			},
		},
		{
			// As above, where the projection swaps the names of the two sort
			// columns: neither alias is one that only the projection defines.
			name: "unique-order-by-columns-swapped-names",
			in:   `@sakila | .actor | .first_name:x, .actor_id:y | unique | .x, .y | order_by(.x, .y-) | .y:x, .x:y | .[0:3]`,
			want: []string{
				`@sakila | .actor | .first_name:x,.actor_id:y | unique`,
				`.x,.y | order_by(.x,.y-)`,
				`.y:x,.x:y | .[0:3]`,
			},
		},
		{
			// The order_by follows a projection, and sorts on its alias z,
			// which is the subquery's column y. The projection after the
			// order_by gives that name to another column: it would replace
			// the first projection, and the ORDER BY would sort on its z. So
			// it reads the order_by's SELECT as a subquery.
			name: "unique-alias-order-by-alias-projection-reuses-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .x, .l:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-,.x)`,
				`.x,.l:z | .[0:3]`,
			},
		},
		{
			// As above, where the later projection also gives the other sort
			// column its own name.
			name: "unique-alias-order-by-alias-projection-reuses-alias-self-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .x:x, .l:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-,.x)`,
				`.x:x,.l:z | .[0:3]`,
			},
		},
		{
			// As above, where the later projection doesn't select the alias
			// at all: only the first projection defines it.
			name: "unique-alias-order-by-alias-projection-drops-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .x, .l | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-,.x)`,
				`.x,.l | .[0:3]`,
			},
		},
		{
			// As above, where the later projection gives the alias to the
			// same column, and defines w, which the order_by sorts on too.
			// It doesn't take the first projection's place either: no later
			// projection does, however it's written. The order_by's SELECT
			// has no column w.
			name: "unique-alias-order-by-alias-and-later-alias-projection-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .w, .x) | .x, .l:w, .y:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-,.w,.x)`,
				`.x,.l:w,.y:z | .[0:3]`,
			},
		},
		{
			// As above, where the alias is that of an expression, which the
			// later projection writes the same way.
			name: "unique-alias-order-by-expr-alias-projection-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x+1:z, .l | order_by(.z-, .w) | .l:w, .x+1:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x+1:z,.l | order_by(.z-,.w)`,
				`.l:w,.x+1:z | .[0:3]`,
			},
		},
		{
			// The later projection gives the alias to the same column, and
			// to another one too.
			name: "unique-alias-order-by-alias-projection-keeps-alias-and-reuses-it",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .x, .y:z, .l:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-,.x)`,
				`.x,.y:z,.l:z | .[0:3]`,
			},
		},
		{
			// The later projection gives the alias to the same column, and
			// reads l, which only the first projection defines: replacing
			// that projection would have it read the subquery's l instead. So
			// it reads the order_by's SELECT as a subquery.
			name: "unique-alias-order-by-alias-projection-keeps-alias-reads-another",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .actor.first_name:z, 1000-.x:l | order_by(.z-, .x) | .x, .actor.first_name:z, .l | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.actor.first_name:z,1000-.x:l | order_by(.z-,.x)`,
				`.x,.actor.first_name:z,.l | .[0:3]`,
			},
		},
		{
			// The later projection gives the alias x to the same column, but
			// the subquery has a column x too. An order_by that's written
			// before a projection sorts on a column that the projection
			// reads first, so replacing the first projection would have it
			// sort on the subquery's x. The later projection reads the
			// order_by's SELECT as a subquery, which has no column w.
			name: "unique-alias-of-input-name-order-by-alias-projection-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .y:x, .l | order_by(.x-, .w) | .y:x, .l:w | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.y:x,.l | order_by(.x-,.w)`,
				`.y:x,.l:w | .[0:3]`,
			},
		},
		{
			// As above, for a column that the projections select with its
			// table: the subquery holds the table's first_name as x, and
			// the IDs as first_name.
			name: "unique-renamed-table-col-order-by-col-projection-keeps-table-col",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-, .actor_id) | .actor.first_name, .actor.actor_id | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:x | unique`,
				`.actor.first_name,.actor.actor_id | order_by(.first_name-,.actor_id)`,
				`.actor.first_name,.actor.actor_id | .[0:3]`,
			},
		},
		{
			// As above, for an aggregate projection whose group_by is written
			// before it.
			name: "unique-renamed-table-col-order-by-col-group-by-aggregate-keeps-table-col",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-, .actor_id) | group_by(.actor.first_name, .actor.actor_id) | .actor.first_name, .actor.actor_id, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:x | unique`,
				`.actor.first_name,.actor.actor_id | order_by(.first_name-,.actor_id)`,
				`group_by(.actor.first_name,.actor.actor_id) | .actor.first_name,.actor.actor_id,count:n | .[0:3]`,
			},
		},
		{
			// In a join, an alias that the later projection gives to the same
			// column is still the payment table's amount to an order_by
			// that's written before that projection, which names that
			// table's column: see resolver.inputColOf.
			name: "unique-join-alias-of-table-col-name-order-by-alias-projection-keeps-alias",
			in:   `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer, .customer_id) | .payment.amount:x, .customer.first_name:amount | order_by(.amount-) | .payment.amount:x, .customer.first_name:amount | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.customer_id,.amount | unique`,
				`join(.customer,.customer_id) | .payment.amount:x,.customer.first_name:amount | order_by(.amount-)`,
				`.payment.amount:x,.customer.first_name:amount | .[0:3]`,
			},
		},
		{
			// As above, where the group_by before an aggregate projection
			// names that table's column.
			name: "unique-join-alias-of-table-col-name-order-by-alias-group-by-table-col-aggregate-keeps-alias",
			in:   `@sakila | .payment | .payment_id, .customer_id, .amount | unique | join(.customer, .customer_id) | .payment.amount:x, .customer.first_name:amount | order_by(.amount-) | group_by(.payment.amount, .customer.first_name) | .customer.first_name:amount, count:n | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.customer_id,.amount | unique`,
				`join(.customer,.customer_id) | .payment.amount:x,.customer.first_name:amount | order_by(.amount-)`,
				`group_by(.payment.amount,.customer.first_name) | .customer.first_name:amount,count:n | .[0:3]`,
			},
		},
		{
			// As above, where the alias has the name of a column of the
			// joined table, which the subquery doesn't have: the later
			// projection selects that column with its table.
			name: "unique-join-alias-of-joined-col-name-order-by-alias-projection-keeps-alias",
			in:   `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | .customer.first_name:x, .payment.payment_id:first_name | order_by(.first_name-) | .customer.first_name:x, .payment.payment_id:first_name | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.customer_id | unique`,
				`join(.customer,.customer_id) | .customer.first_name:x,.payment.payment_id:first_name | order_by(.first_name-)`,
				`.customer.first_name:x,.payment.payment_id:first_name | .[0:3]`,
			},
		},
		{
			// As above, where only the group_by before an aggregate
			// projection selects that column with its table.
			name: "unique-join-alias-of-joined-col-name-order-by-alias-group-by-table-col-aggregate-keeps-alias",
			in:   `@sakila | .payment | .payment_id, .customer_id | unique | join(.customer, .customer_id) | .customer.first_name:x, .payment.payment_id:first_name | order_by(.first_name-) | group_by(.customer.first_name, .payment.payment_id) | .payment.payment_id:first_name, count:n | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.customer_id | unique`,
				`join(.customer,.customer_id) | .customer.first_name:x,.payment.payment_id:first_name | order_by(.first_name-)`,
				`group_by(.customer.first_name,.payment.payment_id) | .payment.payment_id:first_name,count:n | .[0:3]`,
			},
		},
		{
			// A projection after a row range can't replace a projection of
			// plain columns that holds a table's column under another
			// column's name, if it reads that name: the subquery holds the
			// IDs as first_name, and the first projection's first_name is
			// the table's.
			name: "unique-renamed-table-col-order-by-range-projection-of-col",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.actor.first_name-, .actor.actor_id) | .[0:3] | .first_name, .actor_id`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:x | unique`,
				`.actor.first_name,.actor.actor_id | order_by(.actor.first_name-,.actor.actor_id) | .[0:3]`,
				`.first_name,.actor_id`,
			},
		},
		{
			// As above, where the later projection names the column with its
			// table, as the first one does: it selects the same column.
			name: "unique-renamed-table-col-order-by-range-projection-of-table-col",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.actor.first_name-, .actor.actor_id) | .[0:3] | .actor.first_name`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:x | unique`,
				`.actor.first_name,.actor.actor_id | order_by(.actor.first_name-,.actor.actor_id) | .[0:3] | .actor.first_name`,
			},
		},
		{
			// As above, where the later projection is written as the first
			// one is, and reads a name that the first one gives to another
			// column: it selects y's values as x, where replacing the first
			// projection would have it select x's.
			name: "unique-swapped-aliases-order-by-alias-same-projection",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x:y, .y:x | order_by(.x) | .x:y, .y:x | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x:y,.y:x | order_by(.x)`,
				`.x:y,.y:x | .[0:3]`,
			},
		},
		{
			// As above, for an aggregate projection whose group_by is written
			// before it: the two read q, which only the first projection
			// defines.
			name: "unique-alias-order-by-alias-group-by-aggregate-keeps-alias-reads-another",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-, .actor.last_name) | group_by(.z, .q) | .y:z, .q, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l:q | order_by(.z-,.actor.last_name)`,
				`group_by(.z,.q) | .y:z,.q,count:n | .[0:3]`,
			},
		},
		{
			// As above, where only the group_by reads q.
			name: "unique-alias-order-by-alias-group-by-reads-another-aggregate-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-) | group_by(.z, .q) | .y:z, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l:q | order_by(.z-)`,
				`group_by(.z,.q) | .y:z,count:n | .[0:3]`,
			},
		},
		{
			// As above, where only the having reads q, in a function's
			// arguments.
			name: "unique-alias-order-by-alias-group-by-having-reads-another-aggregate-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-) | group_by(.z) | having(max(.q) > "B") | .y:z, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l:q | order_by(.z-)`,
				`group_by(.z) | having(max(.q)>"B") | .y:z,count:n | .[0:3]`,
			},
		},
		{
			// As above, where the having reads z in a function's arguments:
			// the rows' column, which only the first projection defines,
			// though the aggregate projection selects it the same way.
			name: "unique-alias-order-by-alias-group-by-having-reads-alias-aggregate-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l:q | order_by(.z-) | group_by(.z) | having(max(.z) > "W") | .y:z, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l:q | order_by(.z-)`,
				`group_by(.z) | having(max(.z)>"W") | .y:z,count:n | .[0:3]`,
			},
		},
		{
			// The group_by names z, which the aggregate projection gives to
			// the same column as the first projection does, and the order_by
			// sorts on n too, which only the aggregate projection defines.
			// The two read the order_by's SELECT as a subquery all the same,
			// which has no column n.
			name: "unique-alias-order-by-alias-and-count-group-by-alias-aggregate-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.n-, .z) | group_by(.z) | .y:z, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.n-,.z)`,
				`group_by(.z) | .y:z,count:n | .[0:3]`,
			},
		},
		{
			// The order_by sorts on y, a column of the subquery that the
			// first projection selects. The aggregate projection gives that
			// name to another column, so it reads the order_by's SELECT as a
			// subquery, with its group_by.
			name: "unique-order-by-col-aggregate-reuses-name-group-by",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y, .l | order_by(.y-) | .l:y, count:n | group_by(.l) | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y,.l | order_by(.y-)`,
				`.l:y,count:n | group_by(.l) | .[0:3]`,
			},
		},
		{
			// As above, with the group_by written before its projection.
			name: "unique-order-by-col-group-by-aggregate-reuses-name",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y, .l | order_by(.y-) | group_by(.l) | .l:y, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y,.l | order_by(.y-)`,
				`group_by(.l) | .l:y,count:n | .[0:3]`,
			},
		},
		{
			// As above, where the columns that the chunk reads aren't known:
			// the group_by and its projection share the order_by's SELECT,
			// as they always have.
			name: "unique-all-order-by-col-group-by-aggregate-reuses-name",
			in:   `@sakila | .payment | unique | .payment.customer_id | order_by(.customer_id) | group_by(.payment.staff_id) | .staff_id:customer_id, count:n`,
			want: []string{
				`@sakila | .payment | unique`,
				`.payment.customer_id | order_by(.customer_id) | group_by(.payment.staff_id) | .staff_id:customer_id,count:n`,
			},
		},
		{
			// As above, where the later projection reads the alias.
			name: "unique-alias-order-by-alias-projection-reads-alias",
			in:   `@sakila | .actor | .first_name, .last_name | unique | .first_name:x | order_by(.x-) | .x:y | .[0:3]`,
			want: []string{
				`@sakila | .actor | .first_name,.last_name | unique`,
				`.first_name:x | order_by(.x-)`,
				`.x:y | .[0:3]`,
			},
		},
		{
			// As above, where the later projection aggregates, and its
			// group_by is written before it: the two read the order_by's
			// SELECT as a subquery.
			name: "unique-alias-order-by-alias-group-by-aggregate-reuses-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | group_by(.l) | .l, count:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-,.x)`,
				`group_by(.l) | .l,count:z | .[0:3]`,
			},
		},
		{
			// As above, with the group_by written after its projection.
			name: "unique-alias-order-by-alias-aggregate-reuses-alias-group-by",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-, .x) | .l, count:z | group_by(.l) | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-,.x)`,
				`.l,count:z | group_by(.l) | .[0:3]`,
			},
		},
		{
			// The order_by sorts on a column of the subquery, which has the
			// same meaning with or without the projection before it: the
			// group_by and its projection apply with the order_by, as they
			// always did.
			name: "unique-projection-order-by-col-group-by-aggregate",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.l-) | group_by(.l) | .l, count:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.l-) | group_by(.l) | .l,count:z | .[0:3]`,
			},
		},
		{
			// No aggregate projection follows the group_by, so no projection
			// replaces the one that gives the order_by its column: the
			// group_by applies at its position.
			name: "unique-alias-order-by-alias-group-by",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .x, .y:z, .l | order_by(.z-) | group_by(.z) | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.x,.y:z,.l | order_by(.z-) | group_by(.z) | .[0:3]`,
			},
		},
		{
			// The segments before a unique or row range combine into one
			// SELECT, as they always have: the aggregate projection replaces
			// the one before it.
			name: "alias-order-by-alias-group-by-aggregate-reuses-alias",
			in:   `@sakila | .actor | .first_name:z, .last_name:l | order_by(.z-) | group_by(.l) | .l, count:z | .[0:3]`,
			want: []string{
				`@sakila | .actor | .first_name:z,.last_name:l | order_by(.z-) | group_by(.l) | .l,count:z | .[0:3]`,
			},
		},
		{
			// A column that the projection selects under its own name has
			// the same meaning with or without the projection, so the later
			// projection replaces it, as it always did.
			name: "unique-self-alias-order-by-projection",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y | unique | .x:x, .y | order_by(.x-) | .y | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y | unique`,
				`.x:x,.y | order_by(.x-) | .y | .[0:3]`,
			},
		},
		{
			// The subquery holds the two tables' customer_id columns as
			// customer_id and customer_id_1. The projection before the
			// order_by selects customer's first, so the order_by sorts on
			// that. The projection after the row range selects payment's
			// under that name: it reads the row range's SELECT as a subquery.
			name: "join-unique-qualified-cols-order-by-range-projection-other-table",
			in:   `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | unique | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .[0:2] | .payment.customer_id, .payment.payment_id`,
			want: []string{
				`@sakila | .payment | join(.customer,.payment.staff_id==.customer.customer_id) | .payment.customer_id,.customer.customer_id,.payment.payment_id | unique`,
				`.customer.customer_id,.payment.customer_id,.payment.payment_id | order_by(.customer_id-,.payment_id) | .[0:2]`,
				`.payment.customer_id,.payment.payment_id`,
			},
		},
		{
			// As above, where the row range follows the later projection.
			name: "join-unique-qualified-cols-order-by-projection-other-table-range",
			in:   `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | unique | .customer.customer_id, .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment_id) | .payment.customer_id, .payment.payment_id | .[0:2]`,
			want: []string{
				`@sakila | .payment | join(.customer,.payment.staff_id==.customer.customer_id) | .payment.customer_id,.customer.customer_id,.payment.payment_id | unique`,
				`.customer.customer_id,.payment.customer_id,.payment.payment_id | order_by(.customer_id-,.payment_id)`,
				`.payment.customer_id,.payment.payment_id | .[0:2]`,
			},
		},
		{
			// The subquery holds actor_id as first_name, and first_name as x.
			// The projection before the order_by selects the table's
			// first_name, the subquery's x, under its own name, and the
			// order_by sorts on that. A later projection would have the name
			// mean the subquery's first_name again.
			name: "unique-renamed-qualified-col-order-by-range-projection",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-, .actor_id) | .[0:3] | .actor.actor_id`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:x | unique`,
				`.actor.first_name,.actor.actor_id | order_by(.first_name-,.actor_id) | .[0:3]`,
				`.actor.actor_id`,
			},
		},
		{
			// As above, through a second subquery, which selects the two
			// columns by the names that the first gave them: its first_name
			// still isn't the table's.
			name: "unique-unique-renamed-qualified-col-order-by-range-projection",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .first_name, .x | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-) | .[0:1] | .actor.actor_id`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:x | unique`,
				`.first_name,.x | unique`,
				`.actor.first_name,.actor.actor_id | order_by(.first_name-) | .[0:1]`,
				`.actor.actor_id`,
			},
		},
		{
			// As above, for a where after the projection: it reads the
			// projection's column.
			name: "unique-unique-qualified-col-where-result-col",
			in:   `@sakila | .payment | .customer_id:amount, .amount:x | unique | .amount, .x | unique | .payment.amount | where(.amount > 300)`,
			want: []string{
				`@sakila | .payment | .customer_id:amount,.amount:x | unique`,
				`.amount,.x | unique`,
				`.payment.amount`,
				`where(.amount>300)`,
			},
		},
		{
			// As above, where the subquery holds each column under its own
			// name: the name means the same column whatever the projection.
			name: "unique-qualified-col-order-by-range-projection",
			in:   `@sakila | .actor | .actor_id, .first_name | unique | .actor.first_name, .actor.actor_id | order_by(.first_name-, .actor_id) | .[0:3] | .actor.actor_id`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name | unique`,
				`.actor.first_name,.actor.actor_id | order_by(.first_name-,.actor_id) | .[0:3] | .actor.actor_id`,
			},
		},
		{
			// A group_by that's written after its aggregate projection reads
			// the rows' columns too. The earlier projection's c is a
			// constant, and the subquery's c another column, so the
			// aggregate projection can't replace the earlier one.
			name: "unique-alias-order-by-aggregate-keeps-alias-group-by-other-alias",
			in:   `@sakila | .payment | .payment_id:id, .staff_id:s, .customer_id:c | unique | .s:z, 1:c | order_by(.z-) | .s:z, count:n | group_by(.z, .c)`,
			want: []string{
				`@sakila | .payment | .payment_id:id,.staff_id:s,.customer_id:c | unique`,
				`.s:z,1:c | order_by(.z-)`,
				`.s:z,count:n | group_by(.z,.c)`,
			},
		},
		{
			// As above, for a having after the aggregate projection.
			name: "unique-alias-order-by-aggregate-keeps-alias-having-other-alias",
			in:   `@sakila | .payment | .payment_id:id, .staff_id:s, .customer_id:c | unique | .s:z, 1:c | order_by(.z-) | .s:z, count:n | group_by(.z) | having(max(.c) == 1)`,
			want: []string{
				`@sakila | .payment | .payment_id:id,.staff_id:s,.customer_id:c | unique`,
				`.s:z,1:c | order_by(.z-)`,
				`.s:z,count:n | group_by(.z) | having(max(.c)==1)`,
			},
		},
		{
			// As above, where the group_by names only what the aggregate
			// projection selects as the earlier one does. That projection
			// doesn't take the earlier one's place either.
			name: "unique-alias-order-by-aggregate-keeps-alias-group-by-alias",
			in:   `@sakila | .payment | .payment_id:id, .staff_id:s, .customer_id:c | unique | .s:z, 1:c | order_by(.z-) | .s:z, count:n | group_by(.z)`,
			want: []string{
				`@sakila | .payment | .payment_id:id,.staff_id:s,.customer_id:c | unique`,
				`.s:z,1:c | order_by(.z-)`,
				`.s:z,count:n | group_by(.z)`,
			},
		},
		{
			// As above, where the group_by follows a later projection, which
			// gives its alias the name c. That group_by doesn't group the
			// aggregate projection.
			name: "unique-alias-order-by-aggregate-keeps-alias-later-projection-group-by-alias",
			in:   `@sakila | .payment | .payment_id:id, .staff_id:s, .customer_id:c | unique | .s:z, 1:c | order_by(.z-) | .s:z, count:n | unique | .z:c | group_by(.c)`,
			want: []string{
				`@sakila | .payment | .payment_id:id,.staff_id:s,.customer_id:c | unique`,
				`.s:z,1:c | order_by(.z-)`,
				`.s:z,count:n | unique`,
				`.z:c | group_by(.c)`,
			},
		},
		{
			// The subquery's columns k and K differ only in case, so it
			// renders K as K_1, which is a column that the next SELECT reads.
			// A later projection that kept the alias K_1 would have the
			// order_by, which is then written before the projection, sort on
			// that column.
			name: "unique-alias-of-renamed-input-name-order-by-alias-projection-keeps-alias",
			in:   `@sakila | .actor | .actor_id:x, .actor_id:k, .first_name:K, .last_name:l | unique | .x:K_1, .l | order_by(.K_1-, .l) | .x:K_1, .l | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.actor_id:k,.first_name:K,.last_name:l | unique`,
				`.x:K_1,.l | order_by(.K_1-,.l)`,
				`.x:K_1,.l | .[0:3]`,
			},
		},
		{
			// A plain projection after a row range reads the range's result.
			// The range's projection selects two columns named customer_id,
			// the second of which a subquery holds as customer_id_1: that's
			// not a column that the range's SELECT reads from its own input,
			// which has a customer_id_1 too.
			name: "unique-join-cols-of-one-name-order-by-range-projection-of-renamed-col",
			in:   `@sakila | .payment | .payment_id, .staff_id, .customer_id, .payment_id:customer_id_1 | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .customer.customer_id, .payment.payment_id | order_by(.payment.payment_id-) | .[0:3] | .customer_id_1`,
			want: []string{
				`@sakila | .payment | .payment_id,.staff_id,.customer_id,.payment_id:customer_id_1 | unique`,
				`join(.customer,.payment.staff_id==.customer.customer_id) | .payment.customer_id,.customer.customer_id,.payment.payment_id | order_by(.payment.payment_id-) | .[0:3]`,
				`.customer_id_1`,
			},
		},
		{
			// The order_by sorts on k, which only the projection before it
			// defines, so the projection after the join doesn't take that
			// one's place. The join shares the later projection's SELECT,
			// which can then select the joined table's column.
			name: "unique-alias-order-by-alias-join-projection",
			in:   `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | join(.customer, .actor.actor_id == .customer.customer_id) | .actor.actor_id:k, .customer.first_name | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name | unique`,
				`.actor.actor_id:k | order_by(.k-)`,
				`join(.customer,.actor.actor_id==.customer.customer_id) | .actor.actor_id:k,.customer.first_name | .[0:3]`,
			},
		},
		{
			// As above, with no projection after the join: the join shares
			// the order_by's SELECT, as it always has.
			name: "unique-alias-order-by-alias-join",
			in:   `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | join(.customer, .actor.actor_id == .customer.customer_id) | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name | unique`,
				`.actor.actor_id:k | order_by(.k-) | join(.customer,.actor.actor_id==.customer.customer_id) | .[0:3]`,
			},
		},
		{
			// As above, for an order_by on a column of the subquery, which
			// the later projection can still take the place of.
			name: "unique-projection-order-by-col-join-projection",
			in:   `@sakila | .actor | .actor_id, .first_name | unique | .actor_id | order_by(.actor_id-) | join(.customer, .actor.actor_id == .customer.customer_id) | .actor.actor_id, .customer.first_name | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name | unique`,
				`.actor_id | order_by(.actor_id-) | join(.customer,.actor.actor_id==.customer.customer_id) | .actor.actor_id,.customer.first_name | .[0:3]`,
			},
		},
		{
			// A unique between the join and the later projection applies to
			// the columns of the projection before the order_by: the join
			// stays in that projection's SELECT.
			name: "unique-alias-order-by-alias-join-unique-projection",
			in:   `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:k | order_by(.k-) | join(.film_actor, .actor.actor_id == .film_actor.actor_id) | unique | .[0:3] | .actor.actor_id:k`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name | unique`,
				`.actor.actor_id:k | order_by(.k-) | join(.film_actor,.actor.actor_id==.film_actor.actor_id) | unique | .[0:3]`,
				`.actor.actor_id:k`,
			},
		},
		{
			// Two projections after a row range that no projection
			// precedes: the second replaces the first.
			name: "order-by-range-projection-projection",
			in:   `@sakila | .actor | order_by(.actor_id) | .[0:3] | .actor_id:id | .last_name`,
			want: []string{
				`@sakila | .actor | order_by(.actor_id) | .[0:3] | .actor_id:id | .last_name`,
			},
		},
		{
			// As above, where the second reads the first one's alias.
			name: "order-by-range-projection-projection-of-alias",
			in:   `@sakila | .actor | order_by(.actor_id) | .[0:3] | .actor_id:id | .id`,
			want: []string{
				`@sakila | .actor | order_by(.actor_id) | .[0:3] | .actor_id:id`,
				`.id`,
			},
		},
		{
			// Each projection after the row range reads the columns of the
			// projection before it.
			name: "projection-order-by-range-projection-projection",
			in:   `@sakila | .actor | .actor_id, .first_name | order_by(.actor_id) | .[0:3] | .actor_id | .first_name`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name | order_by(.actor_id) | .[0:3] | .actor_id | .first_name`,
			},
		},
		{
			// As above, for a column that the projection before the range
			// doesn't select: the last projection reads the range's rows as
			// a subquery, and replaces the projection before it.
			name: "projection-order-by-range-projection-projection-of-dropped-col",
			in:   `@sakila | .actor | .actor_id | order_by(.actor_id) | .[0:3] | .actor_id | .last_name`,
			want: []string{
				`@sakila | .actor | .actor_id | order_by(.actor_id) | .[0:3]`,
				`.last_name`,
			},
		},
		{
			// The projection before the range selects the customer table's
			// customer_id. Without a table, the name is also the subquery's
			// column q, which the last projection would read if it shared
			// the range's SELECT: it reads the range's rows as a subquery,
			// and replaces the projection before it.
			name: "unique-join-projection-order-by-range-projection-projection-of-bare-col",
			in:   `@sakila | .payment | .payment_id, .staff_id, .customer_id:q | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.payment.payment_id-) | .[0:3] | .payment.payment_id | .payment.payment_id, .customer_id`,
			want: []string{
				`@sakila | .payment | .payment_id,.staff_id,.customer_id:q | unique`,
				`join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.payment_id | order_by(.payment.payment_id-) | .[0:3]`,
				`.payment.payment_id,.customer_id`,
			},
		},
		{
			// The order_by sorts on the customer table's customer_id, which
			// the projection before it names. The subquery has a customer_id
			// too, which the name would be if a later projection replaced
			// that one: it reads the order_by's SELECT as a subquery, though
			// it names the column as the earlier one does.
			name: "unique-join-projection-order-by-projection-of-joined-table-col",
			in:   `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id-, .payment.payment_id) | .customer.customer_id, .payment.payment_id | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.staff_id,.customer_id | unique`,
				`join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.payment_id | order_by(.customer_id-,.payment.payment_id)`,
				`.customer.customer_id,.payment.payment_id | .[0:3]`,
			},
		},
		{
			// As above, where the subquery has no column of that name: the
			// later projection replaces the earlier one.
			name: "unique-join-projection-order-by-projection-of-joined-table-only-col",
			in:   `@sakila | .payment | .payment_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id-, .payment.payment_id) | .customer.customer_id, .payment.payment_id | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.staff_id | unique`,
				`join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.payment_id | order_by(.customer_id-,.payment.payment_id) | .customer.customer_id,.payment.payment_id | .[0:3]`,
			},
		},
		{
			// As above, where the projection names the subquery's own table:
			// the name is the subquery's column either way.
			name: "unique-join-projection-order-by-projection-of-subquery-table-col",
			in:   `@sakila | .payment | .payment_id, .staff_id, .customer_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .payment.customer_id, .payment.payment_id | order_by(.customer_id-, .payment.payment_id) | .payment.customer_id, .customer.first_name | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.staff_id,.customer_id | unique`,
				`join(.customer,.payment.staff_id==.customer.customer_id) | .payment.customer_id,.payment.payment_id | order_by(.customer_id-,.payment.payment_id) | .payment.customer_id,.customer.first_name | .[0:3]`,
			},
		},
		{
			// The projection names the customer table's customer_id, which
			// the order_by then sorts on. A group_by and its aggregate
			// projection, which doesn't name that column with that table,
			// read the order_by's SELECT as a subquery.
			name: "unique-join-projection-order-by-group-by-aggregate",
			in:   `@sakila | .payment | .payment_id, .customer_id, .staff_id | unique | join(.customer, .payment.staff_id == .customer.customer_id) | .customer.customer_id, .payment.payment_id | order_by(.customer_id) | group_by(.customer_id) | count:n | .[0:3]`,
			want: []string{
				`@sakila | .payment | .payment_id,.customer_id,.staff_id | unique`,
				`join(.customer,.payment.staff_id==.customer.customer_id) | .customer.customer_id,.payment.payment_id | order_by(.customer_id)`,
				`group_by(.customer_id) | count:n | .[0:3]`,
			},
		},
		{
			// A plain projection after a row range that reads a column which
			// the range's projection doesn't select reads the range's SELECT
			// as a subquery, which doesn't have the column.
			name: "project-order-by-range-projection-of-dropped-col",
			in:   `@sakila | .actor | .actor_id | order_by(.actor_id) | .[0:3] | .last_name`,
			want: []string{
				`@sakila | .actor | .actor_id | order_by(.actor_id) | .[0:3]`,
				`.last_name`,
			},
		},
		{
			// As above, where the range's projection selects the column: one
			// SELECT.
			name: "project-order-by-range-projection-of-kept-col",
			in:   `@sakila | .actor | .actor_id, .last_name | order_by(.actor_id) | .[0:3] | .last_name`,
			want: []string{
				`@sakila | .actor | .actor_id,.last_name | order_by(.actor_id) | .[0:3] | .last_name`,
			},
		},
		{
			// An alias that's the name of the table's column that it selects,
			// where the subquery holds that column under its own name, gives
			// the name no other meaning. So the later projection replaces
			// the earlier one, and shares its SELECT with the order_by, which
			// sorts on fn too.
			name: "unique-table-col-self-alias-order-by-alias-and-later-alias-projection",
			in:   `@sakila | .actor | .actor_id, .first_name | unique | .actor.actor_id:actor_id, .first_name | order_by(.actor_id-, .fn) | .actor.actor_id:actor_id, .first_name:fn | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name | unique`,
				`.actor.actor_id:actor_id,.first_name | order_by(.actor_id-,.fn) | .actor.actor_id:actor_id,.first_name:fn | .[0:3]`,
			},
		},
		{
			// As above, where the subquery holds the table's column under
			// another name, and another column under that name: the alias
			// first_name is the table's first names, and the subquery's
			// first_name the IDs. The later projection doesn't replace the
			// earlier one, which gives the order_by's first_name its
			// meaning.
			name: "unique-renamed-table-col-self-alias-order-by-alias-and-later-alias-projection",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:x | unique | .actor.first_name:first_name, .actor.actor_id | order_by(.first_name-, .w) | .actor.first_name:first_name, .actor.actor_id:w | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:x | unique`,
				`.actor.first_name:first_name,.actor.actor_id | order_by(.first_name-,.w)`,
				`.actor.first_name:first_name,.actor.actor_id:w | .[0:3]`,
			},
		},
		{
			// The later projection gives the sort column x its own name,
			// which shadows nothing: the ORDER BY's x is that column either
			// way. So the projection takes the first one's place, as it does
			// without the alias, and reads y, which the first one drops.
			name: "unique-projection-order-by-col-projection-self-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .l, .x | order_by(.x-) | .x:x, .y | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.l,.x | order_by(.x-) | .x:x,.y | .[0:3]`,
			},
		},
		{
			// As above, for an aggregate projection whose group_by is written
			// before it.
			name: "unique-projection-order-by-col-group-by-aggregate-self-alias",
			in:   `@sakila | .actor | .actor_id:x, .first_name:y, .last_name:l | unique | .l, .x | order_by(.x-, .y) | group_by(.x, .y) | .x:x, .y, count:n | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:x,.first_name:y,.last_name:l | unique`,
				`.l,.x | order_by(.x-,.y) | group_by(.x,.y) | .x:x,.y,count:n | .[0:3]`,
			},
		},
		{
			// As above, for a column that the later projection selects with
			// its table: the subquery holds the table's actor_id under that
			// name.
			name: "unique-projection-order-by-col-projection-table-col-self-alias",
			in:   `@sakila | .actor | .actor_id, .first_name, .last_name | unique | .last_name, .actor_id | order_by(.actor_id-) | .actor.actor_id:actor_id, .first_name | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id,.first_name,.last_name | unique`,
				`.last_name,.actor_id | order_by(.actor_id-) | .actor.actor_id:actor_id,.first_name | .[0:3]`,
			},
		},
		{
			// As above, where the subquery holds the table's actor_id as
			// first_name, and the first names as actor_id, which the
			// order_by sorts on. The alias gives that name to the IDs, so the
			// projection reads the order_by's SELECT as a subquery.
			name: "unique-projection-order-by-col-projection-renamed-table-col-self-alias",
			in:   `@sakila | .actor | .actor_id:first_name, .first_name:actor_id | unique | .first_name, .actor_id | order_by(.actor_id-) | .actor.actor_id:actor_id | .[0:3]`,
			want: []string{
				`@sakila | .actor | .actor_id:first_name,.first_name:actor_id | unique`,
				`.first_name,.actor_id | order_by(.actor_id-)`,
				`.actor.actor_id:actor_id | .[0:3]`,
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
