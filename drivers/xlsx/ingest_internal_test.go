package xlsx

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"
	uberatomic "go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/driver"
)

// fakeRowIter is a rowIter that returns rows. If colsErr is set, it then
// returns one more row, whose Columns call returns colsErr. Its Error method
// returns iterErr, as if an iterator error had ended the iteration.
type fakeRowIter struct {
	colsErr error
	iterErr error
	rows    [][]string
	i       int
}

func (it *fakeRowIter) Next() bool {
	if it.i < len(it.rows) || (it.colsErr != nil && it.i == len(it.rows)) {
		it.i++
		return true
	}
	return false
}

func (it *fakeRowIter) Columns(...excelize.Options) ([]string, error) {
	if it.i > len(it.rows) {
		return nil, it.colsErr
	}
	return it.rows[it.i-1], nil
}

func (it *fakeRowIter) Error() error { return it.iterErr }

// fakeBatchInsert is a driver.BatchInsert whose goroutine records how it
// stopped, and that takes a while to close ErrCh once it has stopped, as a
// real batch inserter does while it closes its statement.
type fakeBatchInsert struct {
	bi *driver.BatchInsert

	// flushed is set if the goroutine saw RecordCh closed with its ctx not
	// canceled: that is, it was told that the input is complete.
	flushed atomic.Bool

	// done is set just before the goroutine closes ErrCh, and after it sends
	// any error on ErrCh.
	done atomic.Bool
}

func newFakeBatchInsert(ctx context.Context, mungeFn driver.InsertMungeFunc) *fakeBatchInsert {
	recCh := make(chan []any)
	errCh := make(chan error, 1)
	f := &fakeBatchInsert{bi: driver.NewBatchInsert(recCh, errCh, uberatomic.NewInt64(0), mungeFn)}

	go func() {
		var err error
	LOOP:
		for {
			select {
			case <-ctx.Done():
				err = ctx.Err()
				break LOOP
			case _, ok := <-recCh:
				if ok {
					continue
				}
				// Check ctx when RecordCh is closed: the caller must cancel
				// before it closes RecordCh, not after.
				if err = ctx.Err(); err == nil {
					f.flushed.Store(true)
				}
				break LOOP
			}
		}

		// Publish the error at once, but close ErrCh only after a while. A
		// caller that receives the error without waiting for ErrCh to close
		// returns before done is set.
		if err != nil {
			errCh <- err
		}
		time.Sleep(50 * time.Millisecond)
		f.done.Store(true)
		close(errCh)
	}()

	return f
}

// TestInsertSheetRows_Error verifies that when sending a sheet's rows fails,
// insertSheetRows cancels the batch inserter before it closes RecordCh, so the
// inserter stops rather than flushes its last batch, and that the inserter has
// finished before insertSheetRows returns. The caller closes the ingest DB
// next, and on Windows deletes its file, which must not happen while the
// inserter is still writing (gh1463, gh1506).
func TestInsertSheetRows_Error(t *testing.T) {
	t.Parallel()

	errBad := errors.New("bad value")
	noopMunge := func(record.Record) error { return nil }

	testCases := []struct {
		name    string
		iter    *fakeRowIter
		mungeFn driver.InsertMungeFunc
		// cancelAfter, if set, cancels the parent ctx once the first row
		// has been sent.
		cancelAfter bool
		wantErr     error
	}{
		{
			name:    "columns_error",
			iter:    &fakeRowIter{rows: [][]string{{"a"}, {"b"}}, colsErr: errBad},
			mungeFn: noopMunge,
			wantErr: errBad,
		},
		{
			name:    "iter_error",
			iter:    &fakeRowIter{rows: [][]string{{"a"}, {"b"}}, iterErr: errBad},
			mungeFn: noopMunge,
			wantErr: errBad,
		},
		{
			name: "munge_error",
			iter: &fakeRowIter{rows: [][]string{{"a"}, {"bad"}, {"c"}}},
			mungeFn: func(rec record.Record) error {
				if rec[0] == "bad" {
					return errBad
				}
				return nil
			},
			wantErr: errBad,
		},
		{
			name:        "ctx_canceled",
			iter:        &fakeRowIter{rows: [][]string{{"a"}, {"b"}, {"c"}}},
			mungeFn:     noopMunge,
			cancelAfter: true,
			wantErr:     context.Canceled,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancelParent := context.WithCancel(context.Background())
			defer cancelParent()

			biCtx, cancelBI := context.WithCancel(ctx)
			defer cancelBI()

			mungeFn := tc.mungeFn
			if tc.cancelAfter {
				var n atomic.Int64
				mungeFn = func(rec record.Record) error {
					if n.Add(1) == 2 {
						cancelParent()
					}
					return tc.mungeFn(rec)
				}
			}

			f := newFakeBatchInsert(biCtx, mungeFn)
			sheetTbl := &sheetTable{
				sheet:             &xSheet{name: "Sheet1"},
				def:               schema.NewTable("Sheet1", []string{"A"}, []kind.Kind{kind.Text}),
				colIngestMungeFns: []kind.MungeFunc{nil},
			}

			err := insertSheetRows(ctx, cancelBI, f.bi, tc.iter, sheetTbl, nil)
			require.ErrorIs(t, err, tc.wantErr)
			require.False(t, f.flushed.Load(), "the inserter must be canceled, not told the input is complete")
			require.True(t, f.done.Load(), "insertSheetRows must wait for the inserter before returning")
		})
	}
}
