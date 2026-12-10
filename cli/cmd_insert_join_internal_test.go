package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// TestJoinWriterErr verifies that joinWriterErr puts the source error first,
// adds the writer's errors, and omits a writer error that the source error
// already holds.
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
}
