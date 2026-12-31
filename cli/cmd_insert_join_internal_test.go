package cli

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestJoinWriterErr verifies that joinWriterErr puts the source error first,
// adds the writer's errors, and omits a writer error that the source error
// already holds, or that is only a cancellation.
func TestJoinWriterErr(t *testing.T) {
	srcErr := errz.New("source failed")
	writerErr := errz.New("write failed")
	otherErr := errz.New("close failed")

	require.NoError(t, joinWriterErr(nil, nil))
	require.Equal(t, srcErr, joinWriterErr(srcErr, nil))
	require.Equal(t, writerErr, joinWriterErr(nil, writerErr))

	got := joinWriterErr(srcErr, writerErr)
	require.Equal(t, "source failed; write failed", got.Error())

	// QuerySQL returned the writer's error, wrapped.
	got = joinWriterErr(errz.Wrap(writerErr, "query"), writerErr)
	require.Equal(t, "query: write failed", got.Error())

	// The writer reported two errors, and QuerySQL returned the first.
	got = joinWriterErr(errz.Wrap(writerErr, "query"), errz.Combine(writerErr, otherErr))
	require.Equal(t, "query: write failed; close failed", got.Error())

	// The writer stopped only because the failed read canceled its ctx.
	got = joinWriterErr(srcErr, errz.Err(context.Canceled))
	require.Equal(t, "source failed", got.Error())
	got = joinWriterErr(srcErr, errz.Combine(context.Canceled, otherErr))
	require.Equal(t, "source failed; close failed", got.Error())

	// A writer error that wraps the cancellation with more is kept.
	rollbackErr := errz.Wrap(context.Canceled, "rollback failed")
	got = joinWriterErr(srcErr, rollbackErr)
	require.Equal(t, "source failed; rollback failed: context canceled", got.Error())

	// So is the no-transaction writer's report of the rows written before
	// the cancellation (see libsq.DBWriter).
	partialErr := errz.Wrap(context.Canceled, "insert into t: 1400 rows written")
	got = joinWriterErr(srcErr, partialErr)
	require.Equal(t, "source failed; insert into t: 1400 rows written: context canceled", got.Error())

	// If the command was canceled, the writer's error can say that the write may
	// have been saved. It doesn't hide why the read failed.
	for _, unknownErr := range []error{
		driver.NewCanceledWriteError(context.Canceled),
		driver.NewCanceledWriteError(errz.Wrap(context.Canceled, "connection closed")),
	} {
		waitErr := errz.Combine(context.Canceled, unknownErr)
		got = joinWriterErr(errz.Err(context.Canceled), waitErr)
		require.True(t, errz.Has[*driver.CanceledWriteError](got))
		got = joinWriterErr(srcErr, waitErr)
		require.Equal(t, "source failed", got.Error())
	}

	// The report of the rows written is kept, whatever its cause.
	reportErr := errz.Err(&libsq.PartialWriteError{
		Cause: driver.NewCanceledWriteError(context.Canceled), Table: "t", Written: 1400, Unconfirmed: 7,
	})
	got = humanizeError(joinWriterErr(srcErr, reportErr))
	require.Equal(t, "source failed; insert into t: 1400 rows written; 7 rows in an unconfirmed batch: context canceled",
		got.Error())

	// With no source error, a cancellation is the outcome, and is kept.
	require.ErrorIs(t, joinWriterErr(nil, context.Canceled), context.Canceled)
}
