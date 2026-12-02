package libsq_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDBWriter_cancelReleasesConnBeforeWait verifies that when a DBWriter's
// ctx is canceled, Wait does not return until the tx is rolled back and its
// connection is released back to the pool (gh1463).
//
// The DBWriter's tx was begun with the cancelable ctx, so database/sql's own
// Tx.awaitDone goroutine also rolled back the tx on cancel, racing the
// DBWriter's explicit rollback. When awaitDone won, the DBWriter's Rollback
// returned ErrTxDone immediately, Wait returned, and the connection was still
// in use (and then closed) by the awaitDone goroutine. On Windows, a cleanup
// that deleted the DB file in that window failed with a sharing violation.
// The race is timing dependent, so the test runs many iterations.
func TestDBWriter_cancelReleasesConnBeforeWait(t *testing.T) {
	tu.SkipShort(t, true)
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)

	qsink, err := th.QuerySQL(src, nil, "SELECT * FROM actor LIMIT 5")
	require.NoError(t, err)
	require.NotEmpty(t, qsink.Recs)

	destGrip, err := th.Grips().OpenJoin(ctx, src)
	require.NoError(t, err)
	destDB, err := destGrip.DB(ctx)
	require.NoError(t, err)

	const iterations = 200
	for i := range iterations {
		w := libsq.NewDBWriter("test", destGrip, "actor_copy", 16,
			libsq.DBWriterCreateTableIfNotExistsHook("actor_copy"))
		wCtx, wCancel := context.WithCancel(ctx)
		recCh, _, err := w.Open(wCtx, wCancel, qsink.RecMeta)
		require.NoError(t, err)
		for _, rec := range qsink.Recs {
			recCh <- rec
		}

		wCancel()
		_, err = w.Wait()
		require.Error(t, err)
		require.ErrorIs(t, err, context.Canceled)
		require.NotContains(t, err.Error(), "already been committed or rolled back",
			"iteration %d: tx was rolled back by another goroutine", i)
		require.Zero(t, destDB.Stats().InUse,
			"iteration %d: tx conn still in use after Wait returned", i)
	}
}
