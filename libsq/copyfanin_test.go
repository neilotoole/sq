package libsq_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestWriteCopyTable_readFailureRollsBack verifies the commit gate of the join
// copy fan-in (gh975/#995): when a source read fails after already emitting
// some records, the destination write must be rolled back rather than
// committing a partial copy. This matters because QuerySQL closes the record
// channel on failure too, so "channel closed" alone cannot signal success.
func TestWriteCopyTable_readFailureRollsBack(t *testing.T) {
	tu.SkipShort(t, true)
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)
	srcGrip := th.Open(src)

	// Grab real record metadata and a few records to feed the write side.
	qsink, err := th.QuerySQL(src, nil, "SELECT * FROM actor LIMIT 5")
	require.NoError(t, err)
	require.NotEmpty(t, qsink.Recs)

	// A fresh single-writer SQLite join DB as the copy destination.
	destGrip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)

	buf := libsq.NewCopyBuffer(1024)
	task := libsq.NewJoinCopyTask(srcGrip, tablefq.New("actor"), destGrip, sqlite3.ScratchEngine{},
		tablefq.New("actor_copy"))

	// Simulate a source read that emits records and then fails, exactly what
	// readCopyTable does when QuerySQL errors after streaming some rows.
	go func() {
		recCh, _, openErr := buf.Open(ctx, func() {}, qsink.RecMeta)
		if !assert.NoError(t, openErr) {
			// Open never errors today, but guard anyway: on error recCh is nil
			// and the send loop would block forever. Signal the writer so it
			// can't hang, then bail.
			buf.FinishRead(openErr)
			return
		}
		for _, rec := range qsink.Recs {
			recCh <- rec
		}
		close(recCh)
		buf.FinishRead(errz.New("simulated read failure"))
	}()

	err = libsq.WriteCopyTable(ctx, task, buf)
	require.Error(t, err)
	require.ErrorContains(t, err, "simulated read failure")

	// The partial copy must have been rolled back: the destination table must
	// not exist, since its CREATE TABLE ran inside the rolled-back tx.
	db, err := destGrip.DB(ctx)
	require.NoError(t, err)
	exists, err := destGrip.SQLDriver().TableExists(ctx, db, "actor_copy")
	require.NoError(t, err)
	require.False(t, exists, "a partial copy must be rolled back, not committed")
}

// TestExecuteCopyTasksFanIn_sameSourceNoDeadlock is a regression test for the
// gh975/#995 review finding: two tables copied from the same source, whose
// connection pool is smaller than the number of those tables (here
// conn.max-open=1), must not deadlock. The fan-in serializes same-source reads
// so the single in-order writer's current table always holds the source's lone
// connection. With unbounded per-table reads, a later table's reader could grab
// the only connection, fill its buffer, and block, starving the reader the
// writer is waiting on, hanging the query forever.
func TestExecuteCopyTasksFanIn_sameSourceNoDeadlock(t *testing.T) {
	tu.SkipShort(t, true)
	th := testh.New(t)
	ctx := th.Context

	src := th.Source(sakila.SL3)
	srcGrip := th.Open(src)

	// Force the source's connection pool to a single connection, so concurrent
	// same-source reads would contend (and, unserialized, deadlock).
	srcDB, err := srcGrip.DB(ctx)
	require.NoError(t, err)
	srcDB.SetMaxOpenConns(1)

	destGrip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)

	// Two large same-source tables, each with far more rows than the record
	// buffer (default 1024), so a reader that gets ahead blocks on backpressure
	// while holding the connection: the deadlock precondition.
	tasks := []*libsq.JoinCopyTask{
		libsq.NewJoinCopyTask(srcGrip, tablefq.New("rental"), destGrip, sqlite3.ScratchEngine{}, tablefq.New("rental")),
		libsq.NewJoinCopyTask(srcGrip, tablefq.New("payment"), destGrip, sqlite3.ScratchEngine{}, tablefq.New("payment")),
	}

	// Guard against a hang: fail fast rather than blocking the suite.
	done := make(chan error, 1)
	go func() { done <- libsq.ExecuteCopyTasksFanIn(ctx, tasks) }()
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("fan-in copy deadlocked (conn.max-open=1, two same-source tables)")
	}

	// Both tables must have copied fully (not a partial/short copy).
	destDB, err := destGrip.DB(ctx)
	require.NoError(t, err)
	for _, tbl := range []string{"rental", "payment"} {
		var srcN, destN int64
		require.NoError(t, srcDB.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl).Scan(&srcN))
		require.NoError(t, destDB.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl).Scan(&destN))
		require.Equal(t, srcN, destN, "table %s copied incompletely", tbl)
		require.Greater(t, destN, int64(1024),
			"table %s must exceed the record buffer to exercise backpressure", tbl)
	}
}

// TestWriteCopyTable_preservesKindsAtOpen verifies that the join destination
// table is created from the source column kinds as they were when the reader
// opened the writer, before row conversion sets unknown kinds. Otherwise an
// untyped column holding '001' after a first row holding 1 is created as an
// integer column and the text is stored as 1 (sq#1629).
func TestWriteCopyTable_preservesKindsAtOpen(t *testing.T) {
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)
	srcGrip := th.Open(src)
	destGrip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)

	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "id", Kind: kind.Int}, ""),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "x", Kind: kind.Unknown}, ""),
	}
	buf := libsq.NewCopyBuffer(8)
	recCh, _, err := buf.Open(ctx, func() {}, recMeta)
	require.NoError(t, err)

	// QuerySQL converts the first row after Open, setting the unknown kind to
	// the kind of that row's value.
	record.SetKindIfUnknown(recMeta, 1, kind.Int)

	recCh <- record.Record{int64(1), int64(1)}
	recCh <- record.Record{int64(2), "001"}
	close(recCh)
	buf.FinishRead(nil)

	task := libsq.NewJoinCopyTask(srcGrip, tablefq.New("lhs"), destGrip, sqlite3.ScratchEngine{},
		tablefq.New("copy_target"))
	require.NoError(t, libsq.WriteCopyTable(ctx, task, buf))

	db, err := destGrip.DB(ctx)
	require.NoError(t, err)
	rows, err := db.QueryContext(ctx, `SELECT id, x, typeof(x) FROM copy_target ORDER BY id`)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rows.Close() })
	var gotIDs []int64
	var gotVals, gotTypes []string
	for rows.Next() {
		var id int64
		var x, typ string
		require.NoError(t, rows.Scan(&id, &x, &typ))
		gotIDs = append(gotIDs, id)
		gotVals = append(gotVals, x)
		gotTypes = append(gotTypes, typ)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int64{1, 2}, gotIDs)
	require.Equal(t, []string{"1", "001"}, gotVals)
	require.Equal(t, []string{"integer", "text"}, gotTypes)
}

// TestCopyTask_errorName verifies that the error of a failed write to a scratch
// database has the name of the copy, and not that of the table in the source.
// The write fails because the scratch database already has the table.
func TestCopyTask_errorName(t *testing.T) {
	for _, tc := range []struct {
		copyFn func(context.Context, *libsq.JoinCopyTask) error
		name   string
	}{
		{name: "single", copyFn: libsq.ExecuteCopyTask},
		{name: "fan_in", copyFn: func(ctx context.Context, task *libsq.JoinCopyTask) error {
			return libsq.ExecuteCopyTasksFanIn(ctx, []*libsq.JoinCopyTask{task})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			destGrip, err := th.Grips().OpenEphemeral(th.Context)
			require.NoError(t, err)
			destDB, err := destGrip.DB(th.Context)
			require.NoError(t, err)
			_, err = destDB.ExecContext(th.Context, "CREATE TABLE actor_copy (n INTEGER)")
			require.NoError(t, err)

			fromTbl := tablefq.T{Schema: "main", Table: sakila.TblActor}
			err = tc.copyFn(th.Context, libsq.NewJoinCopyTask(
				th.Open(th.Source(sakila.SL3)), fromTbl, destGrip, sqlite3.ScratchEngine{}, tablefq.New("actor_copy"),
			))
			require.ErrorContains(t, err, fmt.Sprintf(`insert %s."actor_copy" failed`, destGrip.Source().Handle))
			require.NotContains(t, err.Error(), `"main"`)
		})
	}
}

// TestWriteCopyTable_writerErrorReported verifies that when the DBWriter fails
// while the copy is still forwarding records, the writer's error is reported.
// The DBWriter cancels its ctx when it fails, so forwarding can stop with a
// cancellation error instead (gh1841). Here the writer fails because each
// record has one value too many for the destination table. The cancel races
// the forwarding, so the test runs many times.
func TestWriteCopyTable_writerErrorReported(t *testing.T) {
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)
	srcGrip := th.Open(src)
	sink, err := th.QuerySQL(src, nil, "SELECT * FROM actor LIMIT 5")
	require.NoError(t, err)
	destGrip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)

	for i := range 50 {
		buf := libsq.NewCopyBuffer(1024)
		task := libsq.NewJoinCopyTask(srcGrip, tablefq.New("actor"), destGrip, sqlite3.ScratchEngine{},
			tablefq.New(fmt.Sprintf("copy_%d", i)))

		// The source keeps sending records until the copy stops.
		stop := make(chan struct{})
		fed := make(chan struct{})
		go func() {
			defer close(fed)
			recCh, _, _ := buf.Open(ctx, func() {}, sink.RecMeta)
			defer func() {
				close(recCh)
				buf.FinishRead(nil)
			}()
			for {
				for _, rec := range sink.Recs {
					bad := append(append(record.Record{}, rec...), "extra")
					select {
					case recCh <- bad:
					case <-stop:
						return
					}
				}
			}
		}()

		err = libsq.WriteCopyTable(ctx, task, buf)
		close(stop)
		<-fed
		require.ErrorContains(t, err, "insert record has")
	}
}
