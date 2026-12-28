package libsq_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestPipeline_PrePostExecStmts_PoolStaysOpen verifies that a query with
// PreExecStmts or PostExecStmts releases its connection, but doesn't close the
// grip's connection pool, so that the grip can be queried again (gh1641).
func TestPipeline_PrePostExecStmts_PoolStaysOpen(t *testing.T) {
	testCases := []struct {
		name string
		qc   libsq.QueryContext
	}{
		{"pre", libsq.QueryContext{PreExecStmts: []string{"SELECT 1"}}},
		{"post", libsq.QueryContext{PostExecStmts: []string{"SELECT 1"}}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			grip := th.Open(th.Source(sakila.SL3))

			for range 2 {
				sink := &testh.RecordSink{}
				recw := output.NewRecordWriterAdapter(th.Context, sink)
				err := libsq.ExecutePipeline(th.Context, grip, &tc.qc, "SELECT * FROM actor", recw)
				require.NoError(t, err)
				_, err = recw.Wait()
				require.NoError(t, err)
				require.Len(t, sink.Recs, sakila.TblActorCount)
			}

			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			require.Zero(t, db.Stats().InUse)
		})
	}
}
