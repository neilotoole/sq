package clickhouse

import (
	"context"
	"io"
	"testing"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	chdriver "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/driver"
)

// fakeBatch is a chdriver.Batch whose Send returns sendErr on the Send
// numbered failAt (1-based, counted across fakeBatch instances via sends).
type fakeBatch struct {
	chdriver.Batch
	sends   *atomic.Int64
	sendErr error
	failAt  int64
	rows    int
}

func (b *fakeBatch) Append(...any) error {
	b.rows++
	return nil
}

func (b *fakeBatch) Abort() error { return nil }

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

			err := runBatches(context.Background(), batchRun{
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
