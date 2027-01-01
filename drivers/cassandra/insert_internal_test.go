package cassandra

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/driver"
)

// panicBar is a progress.Bar whose Incr panics.
type panicBar struct {
	progress.Bar
}

func (panicBar) Incr(int) { panic("bug") }

// TestRowInserter_Panic verifies that a panic while inserting a row is reported as
// an error, that it stops the insert, and that the counts are right once ErrCh is
// closed.
func TestRowInserter_Panic(t *testing.T) {
	nopBar := progress.FromContext(t.Context()).NewUnitCounter("test", "rec")
	for _, tc := range []struct {
		name                 string
		bar                  progress.Bar
		execPanics           bool
		written, unconfirmed int64
	}{
		// The other row is still executing when the panic happens. It's then
		// interrupted, so its outcome is unknown too.
		{name: "exec", bar: nopBar, execPanics: true, unconfirmed: 2},
		{name: "after_exec", bar: panicBar{nopBar}, written: 1, unconfirmed: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recCh, errCh := make(chan []any, 2), make(chan error, 1)
			started := make(chan struct{})
			ri := &rowInserter{
				exec: func(ctx context.Context, rec []any, _ int64) error {
					if rec[0] == "slow" {
						close(started)
						<-ctx.Done()
						return ctx.Err()
					}
					<-started
					if tc.execPanics {
						panic("bug")
					}
					return nil
				},
				recCh:       recCh,
				written:     atomic.NewInt64(0),
				unconfirmed: atomic.NewInt64(0),
				pbar:        tc.bar,
				now:         time.Now,
			}
			recCh <- []any{"slow"}
			recCh <- []any{"other"}
			// The channel stays open: the panic must stop the insert.
			go driver.RunBatchInsert(lg.Discard(), errCh, func() error { return ri.run(t.Context()) }, nil)

			select {
			case err := <-errCh:
				require.ErrorContains(t, err, "insert row: panic: bug")
				require.True(t, errz.Has[*errz.PanicError](err))
			case <-time.After(10 * time.Second):
				t.Fatal("the insert didn't end")
			}
			require.Equal(t, tc.written, ri.written.Load())
			require.Equal(t, tc.unconfirmed, ri.unconfirmed.Load())
		})
	}
}

// TestRowInserter_PanicOutsideRow verifies that a panic other than in the insert of
// a row is reported, stops the rows that are being inserted, and waits for them, so
// that the counts are right once ErrCh is closed.
func TestRowInserter_PanicOutsideRow(t *testing.T) {
	recCh, errCh := make(chan []any, 2), make(chan error, 1)
	started := make(chan struct{})
	var calls int
	ri := &rowInserter{
		exec: func(ctx context.Context, _ []any, _ int64) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
		recCh:       recCh,
		written:     atomic.NewInt64(0),
		unconfirmed: atomic.NewInt64(0),
		pbar:        progress.FromContext(t.Context()).NewUnitCounter("test", "rec"),
		now: func() time.Time {
			if calls++; calls == 2 {
				<-started
				panic("bug")
			}
			return time.Now()
		},
	}
	recCh <- []any{1}
	recCh <- []any{2}
	go driver.RunBatchInsert(lg.Discard(), errCh, func() error { return ri.run(t.Context()) }, nil)

	select {
	case err := <-errCh:
		require.ErrorContains(t, err, "insert rows: panic: bug")
		require.True(t, errz.Has[*errz.PanicError](err))
	case <-time.After(10 * time.Second):
		t.Fatal("the insert didn't end")
	}
	require.Zero(t, ri.written.Load())
	require.EqualValues(t, 1, ri.unconfirmed.Load())
}
