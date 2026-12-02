package testh

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestSendRecords covers the select in sendRecords, the loop that feeds
// records to a batch inserter in Helper.Insert. Neither real batch inserter
// can finish or fail on cue, so each case builds a BatchInsert by hand.
//
// See: https://github.com/neilotoole/sq/issues/1212
func TestSendRecords(t *testing.T) {
	records := [][]any{{1}, {2}, {3}}

	t.Run("all_sent", func(t *testing.T) {
		recCh := make(chan []any)
		bi := newTestBatchInsert(recCh, make(chan error))

		got := make(chan int)
		go func() {
			var n int
			for range recCh {
				n++
			}
			got <- n
		}()

		rt := runWithRecordingTB(func(rt *recordingTB) {
			sendRecords(context.Background(), rt, bi, records)
		})
		require.False(t, rt.failed, rt.errs)
		close(recCh)
		require.Equal(t, len(records), <-got)
	})

	t.Run("inserter_finished_early", func(t *testing.T) {
		// A closed ErrCh yields nil: the inserter has stopped, so no reader
		// remains on RecordCh. This is the case from #1212, which used to
		// skip every remaining record and return a short count.
		recCh := make(chan []any)
		errCh := make(chan error)
		close(errCh)
		bi := newTestBatchInsert(recCh, errCh)

		rt := runWithRecordingTB(func(rt *recordingTB) {
			sendRecords(context.Background(), rt, bi, records)
		})
		require.True(t, rt.failed, "sendRecords should fail the test")
		require.Contains(t, rt.errs, "batch insert finished before all records were sent")
		requireClosed(t, recCh)
	})

	t.Run("inserter_error", func(t *testing.T) {
		recCh := make(chan []any)
		errCh := make(chan error, 1)
		errCh <- errz.New("insert exploded")
		bi := newTestBatchInsert(recCh, errCh)

		rt := runWithRecordingTB(func(rt *recordingTB) {
			sendRecords(context.Background(), rt, bi, records)
		})
		require.True(t, rt.failed, "sendRecords should fail the test")
		require.Contains(t, rt.errs, "insert exploded")
		requireClosed(t, recCh)
	})

	t.Run("ctx_done", func(t *testing.T) {
		recCh := make(chan []any)
		bi := newTestBatchInsert(recCh, make(chan error))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		rt := runWithRecordingTB(func(rt *recordingTB) {
			sendRecords(ctx, rt, bi, records)
		})
		require.True(t, rt.failed, "sendRecords should fail the test")
		require.Contains(t, rt.errs, context.Canceled.Error())
		requireClosed(t, recCh)
	})
}

func newTestBatchInsert(recCh chan []any, errCh chan error) *driver.BatchInsert {
	return driver.NewBatchInsert(recCh, errCh, atomic.NewInt64(0),
		func(record.Record) error { return nil })
}

// requireClosed fails t unless ch is closed. Every channel passed here has
// no sender, so a receive that doesn't report closed means it's still open.
func requireClosed(t *testing.T, ch chan []any) {
	t.Helper()
	select {
	case _, ok := <-ch:
		require.False(t, ok, "channel should be closed")
	default:
		require.Fail(t, "channel should be closed")
	}
}

// recordingTB is a testing.TB that records failures instead of failing the
// real test, so a test can assert that a helper failed. Its FailNow calls
// runtime.Goexit like testing.T does, so code under test must run on its own
// goroutine: see runWithRecordingTB.
type recordingTB struct {
	testing.TB // nil: any method not overridden below panics.

	mu     sync.Mutex
	errs   string
	failed bool
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Name() string { return "recordingTB" }

func (r *recordingTB) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed = true
	r.errs += fmt.Sprintf(format, args...) + "\n"
}

func (r *recordingTB) FailNow() {
	r.mu.Lock()
	r.failed = true
	r.mu.Unlock()
	runtime.Goexit()
}

// runWithRecordingTB runs fn on a new goroutine with a recordingTB, waits for
// fn to return or call FailNow, and returns the recordingTB.
func runWithRecordingTB(fn func(rt *recordingTB)) *recordingTB {
	rt := &recordingTB{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(rt)
	}()
	<-done

	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.errs = strings.TrimSpace(rt.errs)
	return rt
}
