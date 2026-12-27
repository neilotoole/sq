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

// TestJoin_activeHandle verifies that a join is planned the same way however its
// tables name the active source: by its own handle, as @active, or not at all. A
// join that mixed the first two was planned as a cross-source join.
func TestJoin_activeHandle(t *testing.T) {
	// LEFT, MID and RIGHT are replaced with a handle.
	queries := []string{
		"LEFT.actor | join(RIGHT.film_actor, .actor_id) | count",
		// The join DB is SQLite, which has no list function.
		"LEFT.actor | join(RIGHT.film_actor, .actor_id) | _list(.film_id):films",
		"LEFT.actor | .[0:5] | join(RIGHT.film_actor, .actor_id) | count",
		"LEFT.actor | join(MID.film_actor, .actor_id) | join(RIGHT.film, .film_id) | count",
	}
	handles := []string{sakila.Duck, source.ActiveHandle, ""}

	th := testh.New(t, testh.OptReadOnly())
	coll := th.NewCollection(sakila.Duck)
	_, err := coll.SetActive(sakila.Duck, false)
	require.NoError(t, err)
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips(), AccessMode: driver.ModeReadOnly}

	for _, query := range queries {
		var want *libsq.RenderResult
		for _, left := range handles {
			for _, mid := range handles {
				if mid != sakila.Duck && !strings.Contains(query, "MID") {
					continue
				}
				for _, right := range handles {
					q := strings.NewReplacer("LEFT", left, "MID", mid, "RIGHT", right).Replace(query)
					got, err := libsq.SLQ2SQL(th.Context, qc, q)
					require.NoError(t, err, q)
					require.Equal(t, sakila.Duck, got.Target, q)
					if want == nil {
						want = got
						_, err = th.QuerySLQWithContext(q, qc)
						require.NoError(t, err, q)
					}
					require.Equal(t, want, got, q)
				}
			}
		}
	}
}

// TestJoin_activeHandle_crossSource verifies that a join of the active source,
// named as @active, with another source is still a cross-source join.
func TestJoin_activeHandle_crossSource(t *testing.T) {
	th := testh.New(t, testh.OptReadOnly())
	coll := th.NewCollection(sakila.Duck, sakila.SL3)
	_, err := coll.SetActive(sakila.Duck, false)
	require.NoError(t, err)
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips(), AccessMode: driver.ModeReadOnly}

	const query = "@active.actor | join(" + sakila.SL3 + ".film_actor, .actor_id) | .first_name | .[0:2]"
	res, err := libsq.SLQ2SQL(th.Context, qc, query)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(res.Target, "@join_"), res.Target)
	require.ElementsMatch(t, []string{sakila.Duck, sakila.SL3}, res.Inputs)

	sink, err := th.QuerySLQWithContext(query, qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 2)
}
