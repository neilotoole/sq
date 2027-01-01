package diff_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/diff"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/csvw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

// faultyBuffer is an [ioz.Buffer] that fails the write with index failWrite,
// and every write after it, with err. If failRead is true, it fails each read.
type faultyBuffer struct {
	ioz.Buffer
	err       error
	failWrite int
	writes    int
	failRead  bool
}

func (b *faultyBuffer) Write(p []byte) (int, error) {
	b.writes++
	if b.writes > b.failWrite {
		return 0, b.err
	}
	return b.Buffer.Write(p)
}

func (b *faultyBuffer) Read(p []byte) (int, error) {
	if b.failRead {
		return 0, b.err
	}
	return b.Buffer.Read(p)
}

// lateCancelCtx is a context that is canceled just after the first call to Err,
// which returns nil. It stands in for a cancellation that arrives while a
// record is being written.
type lateCancelCtx struct {
	context.Context
	cancel func()
}

func (c lateCancelCtx) Err() error {
	err := c.Context.Err()
	c.cancel()
	return err
}

// nativeHunkWriters has the constructor of each diff writer that doesn't use
// [diff.NewRecordHunkWriterAdapter].
var nativeHunkWriters = []struct {
	newFn func(pr *output.Printing) diff.RecordHunkWriter
	name  string
}{
	{name: "text", newFn: tablew.NewDiffWriter},
	{name: "csv", newFn: csvw.NewCommaDiffWriter},
	{name: "tsv", newFn: csvw.NewTabDiffWriter},
}

// writeErrorPairs returns the metadata and the record pairs of a hunk that has
// an unchanged row and then a changed row. The native diff writers print it
// with three writes to the hunk: context, deletion and insertion.
func writeErrorPairs() (record.Meta, []record.Pair) {
	recMeta := testh.NewRecordMeta([]string{"id", "name"}, []kind.Kind{kind.Int, kind.Text})
	return recMeta, []record.Pair{
		record.NewPair(0, record.Record{int64(1), "a"}, record.Record{int64(1), "a"}),
		record.NewPair(1, record.Record{int64(2), "b"}, record.Record{int64(2), "c"}),
	}
}

// TestRecordHunkWriter_hunkWriteError verifies that a failed write to the
// hunk, such as when the disk is full, fails the hunk. Otherwise, the diff would
// be missing rows without an error.
func TestRecordHunkWriter_hunkWriteError(t *testing.T) {
	const numWrites = 3
	errFull := errors.New("disk full")
	recMeta, pairs := writeErrorPairs()

	for _, w := range nativeHunkWriters {
		for failWrite, name := range []string{"context", "deletion", "insertion", "no_error"} {
			t.Run(w.name+"/"+name, func(t *testing.T) {
				buf := &faultyBuffer{Buffer: ioz.NewDefaultBuffer(), err: errFull, failWrite: failWrite}
				doc := diffdoc.NewHunkDoc(nil, nil, diffdoc.OptBufferFactory(func() ioz.Buffer { return buf }))
				hunk, err := doc.NewHunk(0, 0, 0)
				require.NoError(t, err)

				w.newFn(output.NewPrinting()).WriteHunk(t.Context(), hunk, recMeta, recMeta, pairs)

				if failWrite == numWrites {
					require.NoError(t, hunk.Err())
					require.Equal(t, numWrites, buf.writes)
					return
				}

				require.ErrorIs(t, hunk.Err(), errFull)
				require.Equal(t, failWrite+1, buf.writes, "should stop at the failed write")
				got, err := io.ReadAll(hunk)
				require.ErrorIs(t, err, errFull)
				require.Empty(t, got, "should not print part of a hunk")
			})
		}
	}
}

// TestRecordHunkWriter_csvBufferError verifies that the CSV and TSV diff writers
// report an error from the buffers that they render each side's records to.
func TestRecordHunkWriter_csvBufferError(t *testing.T) {
	errFull := errors.New("disk full")
	recMeta, pairs := writeErrorPairs()

	testCases := []struct {
		name string
		// left and right are the buffers for each side's records.
		left, right faultyBuffer
	}{
		{name: "context_write", left: faultyBuffer{failWrite: 0}, right: faultyBuffer{failWrite: 9}},
		{name: "deletion_write", left: faultyBuffer{failWrite: 1}, right: faultyBuffer{failWrite: 9}},
		{name: "insertion_write", left: faultyBuffer{failWrite: 9}, right: faultyBuffer{failWrite: 0}},
		{name: "left_read", left: faultyBuffer{failWrite: 9, failRead: true}, right: faultyBuffer{failWrite: 9}},
		{name: "right_read", left: faultyBuffer{failWrite: 9}, right: faultyBuffer{failWrite: 9, failRead: true}},
	}

	for _, w := range nativeHunkWriters {
		if w.name == "text" {
			continue // It renders to memory.
		}
		for _, tc := range testCases {
			t.Run(w.name+"/"+tc.name, func(t *testing.T) {
				bufs := []*faultyBuffer{&tc.left, &tc.right}
				for _, buf := range bufs {
					buf.Buffer, buf.err = ioz.NewDefaultBuffer(), errFull
				}
				pr := output.NewPrinting()
				pr.NewBufferFn = func() ioz.Buffer {
					buf := bufs[0]
					bufs = bufs[1:]
					return buf
				}

				hunk, err := diffdoc.NewHunkDoc(nil, nil).NewHunk(0, 0, 0)
				require.NoError(t, err)
				w.newFn(pr).WriteHunk(t.Context(), hunk, recMeta, recMeta, pairs)
				require.ErrorIs(t, hunk.Err(), errFull)
			})
		}
	}
}

// TestRecordHunkWriter_csvCanceled verifies that the CSV and TSV diff writers
// report the cause of a cancellation, and not only that there was one, if it
// arrives while a record is being written.
func TestRecordHunkWriter_csvCanceled(t *testing.T) {
	errCause := errors.New("the other query failed")
	recMeta, pairs := writeErrorPairs()

	for _, w := range nativeHunkWriters {
		if w.name == "text" {
			continue
		}
		t.Run(w.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)

			hunk, err := diffdoc.NewHunkDoc(nil, nil).NewHunk(0, 0, 0)
			require.NoError(t, err)
			w.newFn(output.NewPrinting()).WriteHunk(
				lateCancelCtx{Context: ctx, cancel: func() { cancel(errCause) }}, hunk, recMeta, recMeta, pairs,
			)
			require.ErrorIs(t, hunk.Err(), errCause)
		})
	}
}
