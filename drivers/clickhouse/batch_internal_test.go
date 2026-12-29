package clickhouse

import (
	"context"
	"io"
	"testing"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	chdriver "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/driver"
)

// fakeBatch is a chdriver.Batch whose Send returns sendErr on the Send
// numbered failAt (1-based, counted across fakeBatch instances via sends).
type fakeBatch struct {
	chdriver.Batch
	sends     *atomic.Int64
	aborts    *atomic.Int64
	appendErr error
	sendErr   error
	failAt    int64
	rows      int
}

func (b *fakeBatch) Append(...any) error {
	b.rows++
	return b.appendErr
}

func (b *fakeBatch) Abort() error {
	b.aborts.Inc()
	return nil
}

func (b *fakeBatch) Send() error {
	if b.sends.Inc() == b.failAt {
		return b.sendErr
	}
	return nil
}

// TestRunBatches_SendFailure verifies that a native batch whose Send fails
// counts its rows as unconfirmed, unless the server rejected the batch with
// a clickhouse.Exception, and that the BatchInsert reports the count.
func TestRunBatches_SendFailure(t *testing.T) {
	const batchSize = 2
	serverErr := &clickhouse.Exception{Code: 469, Name: "VIOLATED_CONSTRAINT", Message: "check failed"}

	testCases := []struct {
		name            string
		sendErr         error
		numRecs         int
		failAt          int64
		wantWritten     int64
		wantUnconfirmed int64
	}{
		{
			name: "lost_second_batch", sendErr: io.ErrUnexpectedEOF, numRecs: 5, failAt: 2,
			wantWritten: 2, wantUnconfirmed: 2,
		},
		{
			name: "lost_final_short_batch", sendErr: io.ErrUnexpectedEOF, numRecs: 5, failAt: 3,
			wantWritten: 4, wantUnconfirmed: 1,
		},
		{
			name: "server_rejected", sendErr: serverErr, numRecs: 5, failAt: 2,
			wantWritten: 2, wantUnconfirmed: 0,
		},
		{
			name: "server_rejected_wrapped", sendErr: errw(serverErr), numRecs: 5, failAt: 3,
			wantWritten: 4, wantUnconfirmed: 0,
		},
		{
			name: "ctx_canceled_mid_send", sendErr: context.Canceled, numRecs: 5, failAt: 1,
			wantWritten: 0, wantUnconfirmed: 2,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sends := atomic.NewInt64(0)
			newBatch := func() (chdriver.Batch, error) {
				return &fakeBatch{sends: sends, sendErr: tc.sendErr, failAt: tc.failAt}, nil
			}

			recCh := make(chan []any, tc.numRecs)
			for i := range tc.numRecs {
				recCh <- []any{int64(i)}
			}
			close(recCh)
			errCh := make(chan error, 1)
			written, unconfirmed := atomic.NewInt64(0), atomic.NewInt64(0)
			bi := driver.NewBatchInsert(recCh, errCh, written, nil).WithUnconfirmed(unconfirmed)

			err := runBatches(context.Background(), &batchRun{
				newBatch:    newBatch,
				recCh:       recCh,
				written:     written,
				unconfirmed: unconfirmed,
				target:      "notx",
				numCols:     1,
				batchSize:   batchSize,
			})
			require.Error(t, err)
			require.ErrorIs(t, err, tc.sendErr)
			require.Equal(t, tc.wantWritten, bi.Written())
			require.Equal(t, tc.wantWritten, bi.Acknowledged())
			require.Equal(t, tc.wantUnconfirmed, bi.Unconfirmed())
		})
	}
}

// panicBatch is a chdriver.Batch that panics in the method named by in, but only
// for the second batch.
type panicBatch struct {
	fakeBatch
	in string
}

func (b *panicBatch) Append(v ...any) error {
	if b.in == "append" && b.sends.Load() == 1 {
		panic("bug")
	}
	return b.fakeBatch.Append(v...)
}

func (b *panicBatch) Send() error {
	if b.in == "send" && b.sends.Load() == 1 {
		panic("bug")
	}
	return b.fakeBatch.Send()
}

// TestRunBatches_Panic verifies that a panic in clickhouse-go is reported as an
// error, and that a batch's rows are counted as unconfirmed only if Send panicked.
func TestRunBatches_Panic(t *testing.T) {
	const batchSize, numRecs = 2, 5
	for _, tc := range []struct {
		in              string
		wantUnconfirmed int64
		wantAborts      int64 // Send itself releases the batch's connection.
	}{
		{in: "prepare"},
		{in: "append", wantAborts: 1},
		{in: "send", wantUnconfirmed: batchSize},
	} {
		t.Run(tc.in, func(t *testing.T) {
			recCh := make(chan []any, numRecs)
			for i := range numRecs {
				recCh <- []any{int64(i)}
			}
			close(recCh)
			errCh := make(chan error, 1)
			sends, aborts := atomic.NewInt64(0), atomic.NewInt64(0)
			written, unconfirmed := atomic.NewInt64(0), atomic.NewInt64(0)
			r := &batchRun{
				newBatch: func() (chdriver.Batch, error) {
					if tc.in == "prepare" && sends.Load() == 1 {
						panic("bug")
					}
					return &panicBatch{fakeBatch: fakeBatch{sends: sends, aborts: aborts}, in: tc.in}, nil
				},
				recCh:       recCh,
				written:     written,
				unconfirmed: unconfirmed,
				numCols:     1,
				batchSize:   batchSize,
			}
			driver.RunBatchInsert(lg.Discard(), errCh, func() error { return runBatches(t.Context(), r) }, r.abort)

			err := <-errCh
			require.ErrorContains(t, err, "panic: bug")
			require.True(t, errz.Has[*errz.PanicError](err))
			_, open := <-errCh
			require.False(t, open)
			require.EqualValues(t, batchSize, written.Load())
			require.Equal(t, tc.wantUnconfirmed, unconfirmed.Load())
			require.Equal(t, tc.wantAborts, aborts.Load())
		})
	}
}

// TestRunBatches_Abort verifies that a batch that isn't sent is aborted, which
// releases its connection, and that one that's sent isn't.
func TestRunBatches_Abort(t *testing.T) {
	appendErr := errz.New("append failed")
	for _, tc := range []struct {
		name       string
		recs       [][]any
		appendErr  error
		cancel     bool
		wantErr    string
		wantSends  int64
		wantAborts int64
	}{
		{name: "sent", recs: [][]any{{1}}, wantSends: 1},
		{name: "no_rows", wantAborts: 1},
		{name: "empty_last_batch", recs: [][]any{{1}, {2}}, wantSends: 1, wantAborts: 1},
		{name: "canceled", cancel: true, wantErr: "context canceled", wantAborts: 1},
		{name: "bad_record", recs: [][]any{{1, 2}}, wantErr: "should have 1 values", wantAborts: 1},
		{name: "append_fails", recs: [][]any{{1}}, appendErr: appendErr, wantErr: "append failed", wantAborts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			recCh, errCh := make(chan []any, len(tc.recs)), make(chan error, 1)
			for _, rec := range tc.recs {
				recCh <- rec
			}
			if tc.cancel {
				cancel()
			} else {
				close(recCh)
			}
			sends, aborts := atomic.NewInt64(0), atomic.NewInt64(0)
			r := &batchRun{
				newBatch: func() (chdriver.Batch, error) {
					return &fakeBatch{sends: sends, aborts: aborts, appendErr: tc.appendErr}, nil
				},
				recCh: recCh, written: atomic.NewInt64(0), unconfirmed: atomic.NewInt64(0),
				numCols: 1, batchSize: 2,
			}
			driver.RunBatchInsert(lg.Discard(), errCh, func() error { return runBatches(ctx, r) }, r.abort)

			err := <-errCh
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
			require.Equal(t, tc.wantSends, sends.Load())
			require.Equal(t, tc.wantAborts, aborts.Load())
		})
	}
}
