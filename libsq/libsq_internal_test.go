package libsq

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func TestStopQuery(t *testing.T) {
	queryErr := errors.New("query failed")
	writerErr := errors.New("write failed")
	leakedErr := errz.Err(&RowsLeakedError{err: queryErr})
	errw := func(err error) error { return err }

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
			_, leaked := errors.AsType[*RowsLeakedError](got)
			require.Equal(t, tc.wantLeaked, leaked)
			require.True(t, canceled)
		})
	}
}
