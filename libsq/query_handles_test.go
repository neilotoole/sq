package libsq_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestSLQ2SQL_UnknownHandleAnywhere verifies that an unknown handle is an
// error wherever it appears in the query, including where the query doesn't
// otherwise use it, such as a trailing bare handle.
func TestSLQ2SQL_UnknownHandleAnywhere(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	queries := []string{
		"@nope.actor",
		"@nope | " + src.Handle + ".actor",
		src.Handle + ".actor | @nope",
		src.Handle + ".actor | join(@nope.film, .actor_id)",
	}

	for _, q := range queries {
		t.Run(q, func(t *testing.T) {
			qc := &libsq.QueryContext{Collection: th.NewCollection(sakila.SL3), Grips: th.Grips()}
			_, err := libsq.SLQ2SQL(th.Context, qc, q)
			require.Error(t, err)
			require.Contains(t, err.Error(), "unknown source @nope")
		})
	}
}

// TestCheckSLQ tests libsq.CheckSLQ. Its QueryContext has no Grips, so the
// test also fails if CheckSLQ opens a source.
func TestCheckSLQ(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	qc := &libsq.QueryContext{Collection: th.NewCollection(sakila.SL3)}

	t.Run("reports_first_unknown", func(t *testing.T) {
		err := libsq.CheckSLQ(th.Context, qc, "@missing_first.actor | @missing_later")
		require.Error(t, err)
		require.Contains(t, err.Error(), "unknown source @missing_first")
		require.NotContains(t, err.Error(), "@missing_later")
	})

	t.Run("known_handle", func(t *testing.T) {
		require.NoError(t, libsq.CheckSLQ(th.Context, qc, src.Handle+"|.actor"))
	})

	t.Run("malformed_handle", func(t *testing.T) {
		err := libsq.CheckSLQ(th.Context, qc, "@1abc.actor")
		require.Error(t, err)
		require.Contains(t, err.Error(), "syntax error")
	})
}

// newActiveContext returns a query context that has the sources of handles.
// The first of them is active.
func newActiveContext(t *testing.T, handles ...string) (*testh.Helper, *libsq.QueryContext) {
	t.Helper()
	th := testh.New(t, testh.OptReadOnly())
	coll := th.NewCollection(handles...)
	_, err := coll.SetActive(handles[0], false)
	require.NoError(t, err)
	return th, &libsq.QueryContext{Collection: coll, Grips: th.Grips(), AccessMode: driver.ModeReadOnly}
}

// TestJoin_activeHandle verifies that a join gives the same SQL and results
// however its tables name the active source: by its own handle, as @active, or
// not at all. A join that named it as @active and in one of the other ways was
// planned as a cross-source join.
func TestJoin_activeHandle(t *testing.T) {
	// LEFT, MID and RIGHT are replaced with a handle.
	const (
		count        = "LEFT.actor | join(RIGHT.film_actor, .actor_id) | count"
		countMid     = "LEFT.actor | join(MID.film_actor, .actor_id) | join(RIGHT.film, .film_id) | count"
		countRange   = "LEFT.actor | order_by(.actor_id) | .[0:5] | join(RIGHT.film_actor, .actor_id) | count"
		countSubJoin = "LEFT.actor | join(MID.film_actor, .actor_id) | order_by(.film_id) | .[0:5] " +
			"| join(RIGHT.film, .film_id) | count"

		// The join DB is SQLite, which has no bit_xor function.
		bitXor = "LEFT.actor | join(RIGHT.film_actor, .actor_id) | _bit_xor(.film_id):x"
		// An aggregate after a row range needs a subquery. That's decided by the
		// functions of the database that executes the query, which are looked up
		// before the query is modeled. The first five rows are all of film 1.
		bitXorRange = "LEFT.actor | join(RIGHT.film_actor, .actor_id) | order_by(.film_id) | .[0:5] " +
			"| _bit_xor(.film_id):x"
	)

	testCases := []struct {
		name  string
		query string
		want  int64
		// planner is true if the source's driver plans the reads of its tables, as
		// Cassandra's does. The query then executes on a scratch database, whose
		// handle is random.
		planner bool
	}{
		{name: "count", query: count, want: sakila.TblFilmActorCount},
		{name: "count_mid", query: countMid, want: sakila.TblFilmActorCount},
		{name: "count_range", query: countRange, want: 117},
		{name: "count_subquery_join", query: countSubJoin, want: 5},
		{name: "bit_xor", query: bitXor, want: 878},
		{name: "bit_xor_range", query: bitXorRange, want: 1},
		{name: "planner_count_range", query: countRange, want: 117, planner: true},
		{name: "planner_count_subquery_join", query: countSubJoin, want: 5, planner: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var th *testh.Helper
			var qc *libsq.QueryContext
			if tc.planner {
				th, qc = newPlannerContext(t, &plannerDriver{})
			} else {
				th, qc = newActiveContext(t, sakila.Duck)
			}
			active := qc.Collection.ActiveHandle()
			handles := []string{active, source.ActiveHandle, ""}
			mids := handles
			if !strings.Contains(tc.query, "MID") {
				mids = []string{""}
			}

			// want is the result for the source's own handle.
			var want *libsq.RenderResult
			for _, left := range handles {
				for _, mid := range mids {
					for _, right := range handles {
						q := strings.NewReplacer("LEFT", left, "MID", mid, "RIGHT", right).Replace(tc.query)
						got, err := libsq.SLQ2SQL(th.Context, qc, q)
						require.NoError(t, err, q)
						require.Equal(t, []string{active}, got.Inputs, q)
						if tc.planner {
							require.True(t, strings.HasPrefix(got.Target, "@join_"), q)
							got.Target = ""
						} else {
							require.Equal(t, active, got.Target, q)
						}
						if want == nil {
							want = got
						}
						require.Equal(t, want, got, q)

						sink, err := th.QuerySLQWithContext(q, qc)
						require.NoError(t, err, q)
						require.Len(t, sink.Recs, 1, q)
						require.EqualValues(t, tc.want, sink.Recs[0][0], q)
					}
				}
			}
		})
	}
}

// TestJoin_activeHandle_crossSource verifies that a join of the active source,
// named as @active, with another source is still a cross-source join, wherever
// the other source is in the query.
func TestJoin_activeHandle_crossSource(t *testing.T) {
	th, qc := newActiveContext(t, sakila.Duck, sakila.SL3)

	for _, query := range []string{
		"@active.actor | join(" + sakila.SL3 + ".film_actor, .actor_id) | count",
		sakila.SL3 + ".actor | join(@active.film_actor, .actor_id) | count",
		// Only the last table is from another source.
		"@active.actor | join(" + sakila.Duck + ".film_actor, .actor_id) | join(" + sakila.SL3 + ".film, .film_id) | count",
	} {
		t.Run(query, func(t *testing.T) {
			res, err := libsq.SLQ2SQL(th.Context, qc, query)
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(res.Target, "@join_"), res.Target)
			require.ElementsMatch(t, []string{sakila.Duck, sakila.SL3}, res.Inputs)

			sink, err := th.QuerySLQWithContext(query, qc)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
			require.EqualValues(t, sakila.TblFilmActorCount, sink.Recs[0][0])
		})
	}
}
