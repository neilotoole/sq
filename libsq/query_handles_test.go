package libsq_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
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
