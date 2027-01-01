package output_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
)

var _ libsq.RecordWriter = (*output.RecordWriterAdapter)(nil)

func TestRecordWriterAdapter(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		handle       string
		sqlQuery     string
		wantRowCount int
		wantColCount int
	}{
		{
			handle:       sakila.SL3,
			sqlQuery:     "SELECT * FROM actor",
			wantRowCount: sakila.TblActorCount,
			wantColCount: len(sakila.TblActorCols()),
		},
		{
			handle:       testsrc.CSVPersonBig,
			sqlQuery:     "SELECT * FROM data",
			wantRowCount: 10000,
			wantColCount: len(sakila.TblActorCols()),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(tc.handle)
			grip := th.Open(src)

			sink := &testh.RecordSink{}
			recw := output.NewRecordWriterAdapter(th.Context, sink)
			err := libsq.QuerySQL(th.Context, grip, nil, recw, nil, tc.sqlQuery)
			require.NoError(t, err)
			written, err := recw.Wait()
			require.NoError(t, err)
			require.Equal(t, int64(tc.wantRowCount), written)

			require.True(t, len(sink.Closed) == 1)
			require.Equal(t, tc.wantRowCount, len(sink.Recs))
			require.Equal(t, tc.wantColCount, len(sink.Recs[0]))
		})
	}
}

func TestRecordWriterAdapter_FlushAfterN(t *testing.T) {
	t.Parallel()

	const writeRecCount = 200

	testCases := map[int]int{
		-1:                0,
		0:                 writeRecCount,
		1:                 writeRecCount,
		2:                 writeRecCount / 2,
		10:                writeRecCount / 10,
		100:               writeRecCount / 100,
		writeRecCount + 1: 0,
	}
	// Get some recMeta to feed to RecordWriter.Open.
	// In this case, the field is "actor_id", which is an int.
	recMeta := testh.NewRecordMeta([]string{"col_int"}, []kind.Kind{kind.Int})

	for flushAfterN, wantFlushed := range testCases {
		t.Run(fmt.Sprintf("flustAfter_%d__wantFlushed_%d", flushAfterN, wantFlushed), func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			sink := &testh.RecordSink{}
			recw := output.NewRecordWriterAdapter(ctx, sink)

			recw.FlushAfterN = int64(flushAfterN)
			recw.FlushAfterDuration = -1 // not testing duration
			recCh, _, err := recw.Open(ctx, nil, recMeta)
			require.NoError(t, err)

			// Write some records
			for range writeRecCount {
				recCh <- []any{1}
			}
			close(recCh)

			written, err := recw.Wait()
			require.NoError(t, err)
			require.Equal(t, int64(writeRecCount), written)
			require.Equal(t, writeRecCount, len(sink.Recs))

			require.Equal(t, wantFlushed, len(sink.Flushed))
		})
	}
}

func TestRecordWriterAdapter_FlushAfterDuration(t *testing.T) {
	t.Parallel()

	// With synctest the writer gets to handle every timer expiration.
	// Close after 110ms, between ticks, so a flush never races the close.
	const writeRecCount = 10
	recMeta := testh.NewRecordMeta([]string{"col_int"}, []kind.Kind{kind.Int})
	testCases := []struct {
		flushAfter  time.Duration
		wantFlushed int
	}{
		{flushAfter: -1, wantFlushed: 0},
		{flushAfter: 0, wantFlushed: 0},
		{flushAfter: 6 * time.Millisecond, wantFlushed: 18},
		{flushAfter: 20 * time.Millisecond, wantFlushed: 5},
		{flushAfter: time.Second, wantFlushed: 0},
	}

	for _, tc := range testCases {
		t.Run(tc.flushAfter.String(), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				sink := &testh.RecordSink{}
				recw := output.NewRecordWriterAdapter(ctx, sink)
				recw.FlushAfterN = -1
				recw.FlushAfterDuration = tc.flushAfter

				recCh, _, err := recw.Open(ctx, nil, recMeta)
				require.NoError(t, err)
				for range writeRecCount {
					recCh <- []any{1}
					time.Sleep(11 * time.Millisecond)
				}
				close(recCh)

				written, err := recw.Wait()
				require.NoError(t, err)
				require.Equal(t, int64(writeRecCount), written)
				require.Len(t, sink.Recs, writeRecCount)
				require.Len(t, sink.Flushed, tc.wantFlushed)
			})
		})
	}
}

// closeErrRecordWriter is an output.RecordWriter whose Close fails with err.
type closeErrRecordWriter struct {
	err error
}

func (w closeErrRecordWriter) Open(context.Context, record.Meta) error { return nil }

func (w closeErrRecordWriter) WriteRecords(context.Context, []record.Record) error { return nil }

func (w closeErrRecordWriter) Flush(context.Context) error { return nil }

func (w closeErrRecordWriter) Close(context.Context) error { return w.err }

// TestRecordWriterAdapter_CloseError verifies that the error from the record
// writer's Close is returned. The text and XLSX writers write their output in
// Close, so this is where a failed write of their output shows up.
func TestRecordWriterAdapter_CloseError(t *testing.T) {
	t.Parallel()

	ctx, cancelFn := context.WithCancel(context.Background())
	defer cancelFn()

	wantErr := errors.New("close failed")
	recw := output.NewRecordWriterAdapter(ctx, closeErrRecordWriter{err: wantErr})
	recCh, _, err := recw.Open(ctx, cancelFn, nil)
	require.NoError(t, err)
	close(recCh)

	_, err = recw.Wait()
	require.ErrorIs(t, err, wantErr)
}

// TestRecordWriterAdapter_Canceled verifies the error if ctx is canceled, and the record
// writer's Close then fails too.
func TestRecordWriterAdapter_Canceled(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		closeErr error
		want     string

		// wantQueryErr is true if the query's error is the one to report.
		wantQueryErr bool
	}{
		{name: "no_error", want: "context canceled", wantQueryErr: true},
		{name: "same", closeErr: context.Canceled, want: "context canceled", wantQueryErr: true},
		{
			name: "same_with_stack", closeErr: errz.Err(context.Canceled), want: "context canceled",
			wantQueryErr: true,
		},
		{
			name: "same_with_type", closeErr: driver.NewCanceledWriteError(context.Canceled),
			want: "context canceled", wantQueryErr: true,
		},
		{
			name: "wrapped", closeErr: errz.Wrap(context.Canceled, "close failed"),
			want: "context canceled; close failed: context canceled",
		},
		{name: "other", closeErr: errors.New("close failed"), want: "context canceled; close failed"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancelFn := context.WithCancel(t.Context())
			defer cancelFn()
			recw := output.NewRecordWriterAdapter(ctx, closeErrRecordWriter{err: tc.closeErr})
			recCh, _, err := recw.Open(ctx, cancelFn, nil)
			require.NoError(t, err)
			recCh <- record.Record{1}
			cancelFn() // recCh is still open.

			_, err = recw.Wait()
			require.EqualError(t, err, tc.want)
			if tc.closeErr != nil {
				require.ErrorIs(t, err, tc.closeErr)
			}
			queryErr := driver.NewCanceledWriteError(context.Canceled)
			got := libsq.PreferWriterErr(queryErr, err)
			require.Equal(t, tc.wantQueryErr, errz.Has[*driver.CanceledWriteError](got), "%+v", got)
		})
	}
}

// writeErrRecordWriter is an output.RecordWriter whose WriteRecords fails
// with err.
type writeErrRecordWriter struct {
	closeErrRecordWriter
}

func (w writeErrRecordWriter) WriteRecords(context.Context, []record.Record) error { return w.err }

// TestRecordWriterAdapter_WriteErrorCancelsQuery verifies that when the
// record writer fails, the query feeding it is canceled, even while it's
// blocked waiting for its next row, and that the writer's error is returned.
// This is what happens when the reader of sq's stdout goes away.
func TestRecordWriterAdapter_WriteErrorCancelsQuery(t *testing.T) {
	t.Parallel()

	// The second row never arrives: SQLite counts an endless series. SQLite
	// is used because it reliably runs this until interrupted.
	const query = `SELECT 1 AS x UNION ALL SELECT count(*) FROM
(WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT n FROM c)`

	th := testh.New(t)
	grip := th.Open(th.Source(sakila.SL3))

	wantErr := errors.New("write failed")
	w := writeErrRecordWriter{closeErrRecordWriter{err: wantErr}}
	recw := output.NewRecordWriterAdapter(th.Context, w)

	errCh := make(chan error, 1)
	go func() { errCh <- libsq.QuerySQL(th.Context, grip, nil, recw, nil, query) }()

	select {
	case err := <-errCh:
		require.ErrorIs(t, err, wantErr)
	case <-time.After(time.Minute):
		require.FailNow(t, "query was not canceled after the record writer failed")
	}

	_, err := recw.Wait()
	require.ErrorIs(t, err, wantErr)
}

// TestRecordWriterAdapter_QueryErrorKept verifies that when the query fails
// while the record writer is healthy, the query's error is returned, not the
// cancellation that follows it. That cancellation wakes the writer, which
// reports it, so the error must be chosen before the query is canceled.
func TestRecordWriterAdapter_QueryErrorKept(t *testing.T) {
	t.Parallel()

	// The second row overflows in SQLite, after the first row was written.
	// The overflow is inside CASE, so SQLite can't evaluate it up front.
	const query = `SELECT CASE WHEN n = 2 THEN abs(-9223372036854775808) ELSE n END AS x
FROM (SELECT 1 AS n UNION ALL SELECT 2)`

	th := testh.New(t)
	grip := th.Open(th.Source(sakila.SL3))

	// A cancellation that wins the race against the query's error shows up
	// only in some runs, so run it many times.
	for range 3000 {
		recw := output.NewRecordWriterAdapter(th.Context, &testh.RecordSink{})
		err := libsq.QuerySQL(th.Context, grip, nil, recw, nil, query)
		require.Error(t, err)
		require.NotErrorIs(t, err, context.Canceled)
		require.ErrorContains(t, err, "integer overflow")
		_, _ = recw.Wait()
	}
}
