package libsq

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func TestStopQuery(t *testing.T) {
	queryErr := errors.New("query failed")
	writerErr := errors.New("write failed")
	leakedErr := errz.Err(&RowsLeakedError{err: queryErr})
	partialErr := errz.Err(&PartialWriteError{Cause: context.Canceled, Table: "t", Written: 5})
	// errw marks the errors it wraps, so the test sees that the writer's
	// error is wrapped.
	errw := func(err error) error { return errz.Wrap(err, "errw") }

	canceledCtx, cancelFn := context.WithCancel(context.Background())
	cancelFn()

	testCases := []struct {
		name string
		ctx  context.Context
		// sent, if non-nil, is the error the writer sent on errCh.
		sent error
		err  error
		want error
		// wantLeaked is true if the result must contain a *RowsLeakedError.
		wantLeaked bool
		// wantWriter is true if the writer's error, wrapped by errw, must be
		// returned.
		wantWriter bool
	}{
		{
			name: "ctx_not_canceled_keeps_query_err",
			ctx:  context.Background(), sent: writerErr, err: queryErr, want: queryErr,
		},
		{
			name: "ctx_canceled_by_writer_uses_writer_err",
			ctx:  canceledCtx, sent: writerErr, err: context.Canceled, want: writerErr, wantWriter: true,
		},
		{
			name: "ctx_canceled_no_writer_err",
			ctx:  canceledCtx, sent: nil, err: context.Canceled, want: context.Canceled,
		},
		{
			// When ctx is canceled from elsewhere, the writer reports the
			// cancellation too; that's not the cause.
			name: "writer_reports_cancellation",
			ctx:  canceledCtx, sent: context.Canceled, err: context.Canceled, want: context.Canceled,
		},
		{
			name: "writer_reports_deadline",
			ctx:  canceledCtx, sent: context.DeadlineExceeded, err: context.Canceled, want: context.Canceled,
		},
		{
			// A writer error that wraps a context error with more, such as
			// a destination's statement timeout, is a real error.
			name: "writer_err_wraps_deadline",
			ctx:  canceledCtx, sent: errz.Wrap(context.DeadlineExceeded, "statement timeout"),
			err: context.Canceled, want: context.DeadlineExceeded, wantWriter: true,
		},
		{
			// On a destination without transactions, the writer reports a
			// cancellation with the rows written, which says more than the
			// query's own cancellation.
			name: "partial_write_on_cancel_used",
			ctx:  canceledCtx, sent: partialErr, err: context.Canceled, want: partialErr, wantWriter: true,
		},
		{
			// A real query error stands, even if ctx was canceled from
			// elsewhere and the writer reports that with more text.
			name: "real_query_err_kept",
			ctx:  canceledCtx, sent: errz.Wrap(context.Canceled, "0 rows written"),
			err: queryErr, want: queryErr,
		},
		{
			name: "rows_leaked_kept",
			ctx:  canceledCtx, sent: writerErr, err: leakedErr, want: queryErr, wantLeaked: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			errCh := make(chan error, 1)
			if tc.sent != nil {
				errCh <- tc.sent
			}
			var canceled bool
			got := stopQuery(tc.ctx, func() { canceled = true }, errCh, errw, tc.err)
			require.ErrorIs(t, got, tc.want)
			// Only the writer's error is wrapped by errw.
			require.Equal(t, tc.wantWriter, strings.HasPrefix(got.Error(), "errw: "), "got: %v", got)
			_, leaked := errors.AsType[*RowsLeakedError](got)
			require.Equal(t, tc.wantLeaked, leaked)
			require.True(t, canceled)
		})
	}
}

func TestPreferWriterErr(t *testing.T) {
	queryErr := errz.New("query failed")
	writerErr := errz.New("insert failed")
	wrappedCanceled := errz.Wrap(context.Canceled, "send")
	bareCanceled := errz.Err(context.Canceled)
	writerTimeout := errz.Wrap(context.DeadlineExceeded, "statement timeout")
	writerRollback := errz.Wrap(context.Canceled, "rollback failed")

	testCases := []struct {
		name    string
		err     error
		waitErr error
		want    error
	}{
		{name: "canceled_uses_writer_err", err: context.Canceled, waitErr: writerErr, want: writerErr},
		{name: "wrapped_canceled_uses_writer_err", err: wrappedCanceled, waitErr: writerErr, want: writerErr},
		{name: "canceled_no_writer_err", err: context.Canceled, waitErr: nil, want: context.Canceled},
		{name: "real_err_kept", err: queryErr, waitErr: writerErr, want: queryErr},
		// A bare context error from the writer only reports the cancellation.
		{name: "writer_bare_canceled", err: wrappedCanceled, waitErr: context.Canceled, want: wrappedCanceled},
		{name: "writer_bare_canceled_errz", err: wrappedCanceled, waitErr: bareCanceled, want: wrappedCanceled},
		{
			name: "writer_bare_deadline",
			err:  wrappedCanceled, waitErr: context.DeadlineExceeded, want: wrappedCanceled,
		},
		// A writer error that wraps a context error with more is a real error.
		{name: "writer_timeout", err: wrappedCanceled, waitErr: writerTimeout, want: writerTimeout},
		{name: "writer_rollback", err: wrappedCanceled, waitErr: writerRollback, want: writerRollback},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Same(t, tc.want, PreferWriterErr(tc.err, tc.waitErr))
		})
	}
}
