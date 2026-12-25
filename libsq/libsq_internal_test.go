package libsq

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

func TestStartQuery_Canceled(t *testing.T) {
	const (
		query        = "SELECT 'test-query-value'"
		driverMarker = "test-driver-error-marker"
	)
	for _, tc := range []struct {
		name    string
		hideSQL bool
	}{
		{name: "slq_with_args", hideSQL: true},
		{name: "raw_sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			db := cancelingQueryDB{cancel: cancel, err: errors.New(driverMarker)}
			errw := func(err error) error { return errz.Err(err) }
			var logs bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

			rows, err := startQuery(ctx, log, startQueryGrip{}, db, errw, sqlQuery{text: query, hideSQL: tc.hideSQL})
			require.Nil(t, rows)
			require.ErrorIs(t, err, context.Canceled)

			got := logs.String()
			require.Contains(t, got, `"level":"DEBUG","msg":"Error received, but context was done","handle":"@test"`)
			if tc.hideSQL {
				require.Contains(t, got, context.Canceled.Error())
				require.NotContains(t, got, driverMarker)
				require.NotContains(t, got, query)
			} else {
				require.Contains(t, got, driverMarker)
				require.Contains(t, got, query)
			}
		})
	}
}

type cancelingQueryDB struct {
	sqlz.DB
	cancel context.CancelFunc
	err    error
}

func (db cancelingQueryDB) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	db.cancel()
	return nil, db.err
}

type startQueryGrip struct {
	driver.Grip
}

func (startQueryGrip) Source() *source.Source {
	return &source.Source{Handle: "@test"}
}

type backingGripStub struct {
	driver.Grip
	src  *source.Source
	back driver.Grip
}

func (g *backingGripStub) Source() *source.Source   { return g.src }
func (g *backingGripStub) BackingGrip() driver.Grip { return g.back }

func TestQueryDBSource(t *testing.T) {
	scratchSrc := &source.Source{Handle: "@scratch", Location: "sqlite3:///tmp/scr.db"}
	csvSrc := &source.Source{Handle: "@big", Location: "/tmp/big.csv"}
	nestedSrc := &source.Source{Handle: "@nested", Location: "/tmp/nested.csv"}

	plain := &backingGripStub{src: scratchSrc}
	csvGrip := &backingGripStub{src: csvSrc, back: plain}
	nested := &backingGripStub{src: nestedSrc, back: csvGrip}

	require.Same(t, scratchSrc, queryDBSource(plain))
	require.Same(t, scratchSrc, queryDBSource(csvGrip))
	require.Same(t, scratchSrc, queryDBSource(nested))

	// A backing grip with nil inner stops safely.
	require.Same(t, csvSrc, queryDBSource(&backingGripStub{src: csvSrc}))

	// Cycles terminate cleanly instead of looping forever.
	cycle := &backingGripStub{src: csvSrc}
	cycle.back = cycle
	require.Same(t, csvSrc, queryDBSource(cycle))

	cycleA := &backingGripStub{src: csvSrc}
	cycleB := &backingGripStub{src: nestedSrc, back: cycleA}
	cycleA.back = cycleB
	require.Same(t, csvSrc, queryDBSource(cycleA))

	// setQuery preserves src.Handle in errors while storing dbSrc for PrepareInsertConn.
	w := &DBWriter{}
	err := w.setQuery(csvSrc, scratchSrc, nil)
	require.EqualError(t, err, "query against @big returned no columns")
	meta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "id"}, "")}
	require.NoError(t, w.setQuery(csvSrc, scratchSrc, meta))
	require.Same(t, scratchSrc, w.querySrc)
}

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
