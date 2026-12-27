package libsq_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/record"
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
// not at all. A join that mixed the first two was planned as a cross-source join.
func TestJoin_activeHandle(t *testing.T) {
	// LEFT, MID and RIGHT are replaced with a handle.
	joins := []string{
		"LEFT.actor | join(RIGHT.film_actor, .actor_id) | count",
		"LEFT.actor | .[0:5] | join(RIGHT.film_actor, .actor_id) | count",
		"LEFT.actor | join(MID.film_actor, .actor_id) | join(RIGHT.film, .film_id) | count",
	}

	testCases := []struct {
		name       string
		newContext func(t *testing.T) (*testh.Helper, *libsq.QueryContext)
		queries    []string
		// staged is true if the queries execute on a scratch database, whose
		// handle is random.
		staged bool
	}{
		{
			name: "source",
			newContext: func(t *testing.T) (*testh.Helper, *libsq.QueryContext) {
				return newActiveContext(t, sakila.Duck)
			},
			queries: append([]string{
				// The join DB is SQLite, which has no bit_xor function.
				"LEFT.actor | join(RIGHT.film_actor, .actor_id) | _bit_xor(.film_id):x",
				// An aggregate after a row range needs a subquery. That's decided by the
				// functions of the database that executes the query, which are looked up
				// before the query is modeled.
				"LEFT.actor | join(RIGHT.film_actor, .actor_id) | order_by(.film_id) | .[0:5] | _bit_xor(.film_id):x",
			}, joins...),
		},
		{
			// The driver plans the reads of its tables, as Cassandra's does.
			name: "table_read_planner",
			newContext: func(t *testing.T) (*testh.Helper, *libsq.QueryContext) {
				return newPlannerContext(t, &plannerDriver{})
			},
			queries: joins,
			staged:  true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th, qc := tc.newContext(t)
			active := qc.Collection.ActiveHandle()
			handles := []string{active, source.ActiveHandle, ""}

			for _, query := range tc.queries {
				var want *libsq.RenderResult
				var wantRecs []record.Record
				for _, left := range handles {
					for _, mid := range handles {
						if mid != active && !strings.Contains(query, "MID") {
							continue
						}
						for _, right := range handles {
							q := strings.NewReplacer("LEFT", left, "MID", mid, "RIGHT", right).Replace(query)
							got, err := libsq.SLQ2SQL(th.Context, qc, q)
							require.NoError(t, err, q)
							if tc.staged {
								require.True(t, strings.HasPrefix(got.Target, "@join_"), q)
								got.Target = ""
							} else {
								require.Equal(t, active, got.Target, q)
							}
							sink, err := th.QuerySLQWithContext(q, qc)
							require.NoError(t, err, q)

							if want == nil {
								// The first query uses only the source's own handle.
								want, wantRecs = got, sink.Recs
								require.Equal(t, []string{active}, want.Inputs, q)
								require.Len(t, wantRecs, 1, q)
							}
							require.Equal(t, want, got, q)
							require.Equal(t, wantRecs, sink.Recs, q)
						}
					}
				}
			}
		})
	}
}

// TestJoin_activeHandle_crossSource verifies that a join of the active source,
// named as @active, with another source is still a cross-source join, whichever
// is first.
func TestJoin_activeHandle_crossSource(t *testing.T) {
	th, qc := newActiveContext(t, sakila.Duck, sakila.SL3)

	for _, query := range []string{
		"@active.actor | join(" + sakila.SL3 + ".film_actor, .actor_id) | count",
		sakila.SL3 + ".actor | join(@active.film_actor, .actor_id) | count",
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
