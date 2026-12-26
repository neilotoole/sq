package libsq_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestSourceAliasShadowing1635(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		handle string
		query  string
		want   string
	}{
		{
			name:   "clickhouse-projection",
			handle: sakila.CH,
			query:  ".actor | order_by(.actor_id) | .actor_id:first_name, .first_name:fn",
			want:   "SELECT `actor_id` AS `first_name`, `actor`.`first_name` AS `fn` FROM `actor` ORDER BY `actor_id`",
		},
		{
			name:   "duckdb-having",
			handle: sakila.Duck,
			query:  ".payment | max(.staff_id):amount, count:n | group_by(_abs(.amount)) | having(_abs(.amount) > 9)",
			want: `SELECT max("staff_id") AS "amount", count(*) AS "n" FROM "payment" ` +
				`GROUP BY abs("amount") HAVING abs("payment"."amount") > 9`,
		},
		{
			name:   "duckdb-result-alias",
			handle: sakila.Duck,
			query:  ".payment | max(.staff_id):m, count:n | group_by(_abs(.amount)) | having(_abs(.m) > 1)",
			want: `SELECT max("staff_id") AS "m", count(*) AS "n" FROM "payment" ` +
				`GROUP BY abs("amount") HAVING abs("m") > 1`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			coll := th.NewCollection(tc.handle)
			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			res, err := libsq.SLQ2SQL(th.Context, qc, tc.handle+tc.query)
			require.NoError(t, err)
			t.Logf("SQL %s", res.SQL)
			require.Equal(t, tc.want, res.SQL)
		})
	}
}

func TestDuckDBHavingSourceColumnShadowing1635(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	query := sakila.Duck + ".payment | max(.staff_id):amount, count:n | " +
		"group_by(_abs(.amount)) | having(_abs(.amount) > 9)"
	sink, err := th.QuerySLQ(query, nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 4)
}
