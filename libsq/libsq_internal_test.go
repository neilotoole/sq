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
	}{
		{
			name: "ctx_not_canceled_keeps_query_err",
			ctx:  context.Background(), sent: writerErr, err: queryErr, want: queryErr,
		},
		{
			name: "ctx_canceled_by_writer_uses_writer_err",
			ctx:  canceledCtx, sent: writerErr, err: context.Canceled, want: writerErr,
		},
		{
			name: "ctx_canceled_no_writer_err",
			ctx:  canceledCtx, sent: nil, err: context.Canceled, want: context.Canceled,
		},
		{
			// When ctx is canceled from elsewhere, the writer reports the
			// cancellation too; that's not the cause.
			name: "writer_reports_cancellation",
			ctx:  canceledCtx, sent: context.Canceled, err: queryErr, want: queryErr,
		},
		{
			name: "writer_reports_deadline",
			ctx:  canceledCtx, sent: context.DeadlineExceeded, err: queryErr, want: queryErr,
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
			require.Equal(t, errors.Is(tc.want, writerErr), strings.HasPrefix(got.Error(), "errw: "),
				"got: %v", got)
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
	writerCanceled := errz.Wrap(context.Canceled, "writer")
	writerDeadline := errz.Wrap(context.DeadlineExceeded, "writer")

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
		{name: "writer_canceled_too", err: wrappedCanceled, waitErr: writerCanceled, want: wrappedCanceled},
		{name: "writer_deadline", err: wrappedCanceled, waitErr: writerDeadline, want: wrappedCanceled},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Same(t, tc.want, PreferWriterErr(tc.err, tc.waitErr))
		})
	}
}
