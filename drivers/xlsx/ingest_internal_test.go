package xlsx

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"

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

// TestCellIter verifies that no cell has the time marker, even if the file has a
// number that isn't valid in XLSX, such as Inf.
func TestCellIter(t *testing.T) {
	iter := cellIter{&fakeRowIter{rows: [][]string{{"0.5" + timeMarker, "  +Inf" + timeMarker, "NaN" + timeMarker, "a"}}}}
	require.True(t, iter.Next())
	cells, err := iter.Columns()
	require.NoError(t, err)
	require.Equal(t, []string{"12:00:00", "+Inf", "NaN", "a"}, cells)
}

// fakeWriter records whether the sender canceled the write before closing
// the channel, and waited for the writer before returning.
type fakeWriter struct {
	munge  driver.InsertMungeFunc
	done   chan struct{}
	err    error
	commit bool
	waited bool
}

func (w *fakeWriter) Open(ctx context.Context, cancel context.CancelFunc, _ record.Meta) (
	chan<- record.Record, <-chan error, error,
) {
	recCh := make(chan record.Record)
	errCh := make(chan error, 1)
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		defer close(errCh)
		for rec := range recCh {
			if w.err = w.munge(rec); w.err != nil {
				errCh <- w.err
				cancel()
				return
			}
		}
		w.err = ctx.Err()
		w.commit = w.err == nil
	}()
	return recCh, errCh, nil
}

func (w *fakeWriter) Wait() (int64, error) {
	<-w.done
	w.waited = true
	return 0, w.err
}

// TestInsertSheetRows_Error checks that a failed read or write cancels
// the insert and waits for it to finish. The caller can then close the DB
// and delete its file on Windows (gh1463, gh1506).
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

			w := &fakeWriter{munge: mungeFn}
			sheetTbl := &sheetTable{
				sheet:             &xSheet{name: "Sheet1"},
				def:               schema.NewTable("Sheet1", []string{"A"}, []kind.Kind{kind.Text}),
				colIngestMungeFns: []kind.MungeFunc{nil},
			}

			_, err := insertSheetRows(ctx, w, tc.iter, sheetTbl)
			require.ErrorIs(t, err, tc.wantErr)
			require.True(t, w.waited, "insertSheetRows must wait for the writer before returning")
			require.False(t, w.commit, "the writer must be canceled before the channel is closed")
		})
	}
}
