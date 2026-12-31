package clickhouse_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestOuterJoin_Nulls verifies that the columns of an outer join's unmatched
// rows are null, as on other databases, unless the source's location sets
// join_use_nulls. ClickHouse's own default is the zero value of the column's
// type. See #2384.
func TestOuterJoin_Nulls(t *testing.T) {
	// Sakila has 42 films that aren't in the inventory, and 4,581 inventory rows.
	const (
		unmatched = 42
		allRows   = 4623

		isNull = " | where(.inventory.inventory_id == null)"
	)
	testCases := []struct {
		name  string
		param string // The location's join_use_nulls, if any.
		query string
		want  int
	}{
		{name: "left", query: `.film | ljoin(.inventory, .film_id)` + isNull, want: unmatched},
		{name: "right", query: `.inventory | rjoin(.film, .film_id)` + isNull, want: unmatched},
		{name: "full", query: `.film | fojoin(.inventory, .film_id)` + isNull, want: unmatched},
		{
			// The join is in a subquery, and the comparison is outside it.
			name:  "subquery",
			query: `.film | ljoin(.inventory, .film_id) | .inventory.inventory_id:inv | .[0:5000] | where(.inv == null)`,
			want:  unmatched,
		},
		{
			name:  "datetime",
			query: `.film | ljoin(.inventory, .film_id) | where(.inventory.last_update == null)`,
			want:  unmatched,
		},
		{name: "all_rows", query: `.film | ljoin(.inventory, .film_id)`, want: allRows},
		{
			name: "location_off", param: "0",
			query: `.film | ljoin(.inventory, .film_id)` + isNull, want: 0,
		},
		{
			name: "location_on", param: "1",
			query: `.film | ljoin(.inventory, .film_id)` + isNull, want: unmatched,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.CH)
			if tc.param != "" {
				src = src.Clone()
				src.Handle += "_" + tc.name
				u, err := url.Parse(src.Location.Reveal())
				require.NoError(t, err)
				q := u.Query()
				q.Set("join_use_nulls", tc.param)
				u.RawQuery = q.Encode()
				src.Location = src.Location.WithText(u.String())
				th.Add(src)
			}
			sink, err := th.QuerySLQ(src.Handle+" | "+tc.query, nil)
			require.NoError(t, err)
			require.Len(t, sink.Recs, tc.want)
		})
	}
}
