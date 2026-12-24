package libsq_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestExecSLQ_TxStmts verifies that QueryContext.TxStmts run in the same
// transaction as the query, and that their effect ends with it.
func TestExecSLQ_TxStmts(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		// The temp view exists only on the connection that created it, so the
		// query can read it only if it runs on the same connection, and
		// rolling back the transaction drops it.
		th := testh.New(t)
		src := th.Source(sakila.SL3)

		qc := &libsq.QueryContext{
			Collection: th.NewCollection(sakila.SL3),
			Grips:      th.Grips(),
			TxStmts:    []string{`CREATE TEMP VIEW tx_probe AS SELECT 42 AS x`},
		}
		sink, err := execSLQ(th, qc, src.Handle+".tx_probe")
		require.NoError(t, err)
		require.Len(t, sink.Recs, 1)
		require.EqualValues(t, 42, sink.Recs[0][0])

		qc = &libsq.QueryContext{Collection: th.NewCollection(sakila.SL3), Grips: th.Grips()}
		_, err = execSLQ(th, qc, src.Handle+".tx_probe")
		require.Error(t, err, "the temp view must not outlive the transaction")
	})

	t.Run("stmt_fails", func(t *testing.T) {
		// The caller chose the statement, so the error says which one failed,
		// and the query's result never reaches the caller: the sink of its
		// records is never opened.
		th := testh.New(t)
		src := th.Source(sakila.SL3)

		qc := &libsq.QueryContext{
			Collection: th.NewCollection(sakila.SL3),
			Grips:      th.Grips(),
			TxStmts:    []string{`SELECT 1`, `SELECT x FROM sq_no_such_table`},
		}
		sink := &testh.RecordSink{}
		recw := output.NewRecordWriterAdapter(th.Context, sink)
		err := libsq.ExecSLQ(th.Context, qc, src.Handle+"."+sakila.TblActor, recw)
		require.Error(t, err)
		require.ErrorContains(t, err, "SQL stmt against "+src.Handle+" failed: SELECT x FROM sq_no_such_table: ")
		require.ErrorContains(t, err, "no such table")
		require.Nil(t, sink.RecMeta, "the sink must not be opened after a statement fails")
	})

	t.Run("postgres", func(t *testing.T) {
		// SET LOCAL lasts until the end of the transaction. If the query ran
		// outside it, the search_path change wouldn't hide the actor table.
		th := testh.New(t)
		src := th.Source(sakila.Pg)

		qc := &libsq.QueryContext{
			Collection: th.NewCollection(sakila.Pg),
			Grips:      th.Grips(),
			TxStmts:    []string{`SET LOCAL search_path = sq_no_such_schema`},
		}
		_, err := execSLQ(th, qc, src.Handle+"."+sakila.TblActor)
		require.Error(t, err, "the query must run in the transaction that set search_path")

		qc = &libsq.QueryContext{Collection: th.NewCollection(sakila.Pg), Grips: th.Grips()}
		sink, err := execSLQ(th, qc, src.Handle+"."+sakila.TblActor)
		require.NoError(t, err)
		require.Len(t, sink.Recs, sakila.TblActorCount, "SET LOCAL must not outlive the transaction")
	})
}

// execSLQ executes query with qc, returning the records in a sink.
func execSLQ(th *testh.Helper, qc *libsq.QueryContext, query string) (*testh.RecordSink, error) {
	sink := &testh.RecordSink{}
	recw := output.NewRecordWriterAdapter(th.Context, sink)
	if err := libsq.ExecSLQ(th.Context, qc, query, recw); err != nil {
		return nil, err
	}
	if _, err := recw.Wait(); err != nil {
		return nil, err
	}
	return sink, nil
}
