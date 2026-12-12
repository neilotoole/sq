package csv_test

import (
	"context"
	stdcsv "encoding/csv"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/testsrc"
)

// waitSpy is a libsq.RecordWriter that records whether its Wait method was
// invoked.
type waitSpy struct {
	libsq.RecordWriter
	waited atomic.Bool
}

// Wait implements libsq.RecordWriter.
func (w *waitSpy) Wait() (int64, error) {
	w.waited.Store(true)
	return w.RecordWriter.Wait()
}

// TestExecInsert_MungeError verifies that when a CSV value fails to munge,
// execInsert rolls back the records it has already sent to the writer, rather
// than committing them, and that the writer has finished, with its connection
// back in the pool, before execInsert returns. The caller (ingest) closes the
// DB and deletes its file next, which must not happen while the writer's tx is
// still open (gh1463).
func TestExecInsert_MungeError(t *testing.T) {
	t.Parallel()

	th, _, drvr, grip, db := testh.NewWith(t, testsrc.EmptyDB)
	ctx := th.Context

	tblDef := schema.NewTable("munge_err", []string{"val"}, []kind.Kind{kind.Text})
	require.NoError(t, drvr.CreateTable(ctx, db, tblDef))
	colTypes, err := drvr.TableColumnTypes(ctx, db, tblDef.Name, tblDef.ColNames())
	require.NoError(t, err)
	recMeta, _, err := drvr.RecordMeta(ctx, colTypes, nil)
	require.NoError(t, err)

	errBad := errors.New("bad value")
	munge := func(v any) (any, error) {
		if v == "bad" {
			return nil, errBad
		}
		return v, nil
	}

	// Two records are read ahead (as the ingest sample is), then the reader
	// supplies one good record before the bad one.
	readAhead := [][]string{{"a"}, {"b"}}
	r := stdcsv.NewReader(strings.NewReader("c\nbad\nd\n"))

	w := &waitSpy{RecordWriter: libsq.NewDBWriter(libsq.MsgIngestRecords, grip, tblDef.Name, 10)}
	_, err = csv.ExecInsert(ctx, w, recMeta, []kind.MungeFunc{munge}, nil, readAhead, r)
	require.ErrorIs(t, err, errBad)
	require.Contains(t, err.Error(), `column "val", row 4`)

	require.True(t, w.waited.Load(), "execInsert must wait for the writer before returning")
	require.Zero(t, db.Stats().InUse, "the writer's connection must be back in the pool")

	// Waiting again is a no-op here. It makes the row count below
	// deterministic even if execInsert didn't wait.
	_, _ = w.Wait()

	var count int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM munge_err").Scan(&count))
	require.Zero(t, count, "the records sent before the error must be rolled back")
}

// cancelingWriter is a libsq.RecordWriter that, like a DBWriter whose insert
// fails, cancels its ctx after it receives the first record, and returns err
// from Wait. Unlike a DBWriter, it doesn't send err on errCh first, and it
// doesn't read any further records, so the sender can only stop on ctx: that's
// the case where the sender must take the error from Wait.
type cancelingWriter struct {
	err  error
	done chan struct{}
}

// Open implements libsq.RecordWriter.
func (w *cancelingWriter) Open(_ context.Context, cancelFn context.CancelFunc, _ record.Meta) (
	chan<- record.Record, <-chan error, error,
) {
	recCh := make(chan record.Record)
	errCh := make(chan error)
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		<-recCh
		cancelFn()
	}()
	return recCh, errCh, nil
}

// Wait implements libsq.RecordWriter.
func (w *cancelingWriter) Wait() (int64, error) {
	<-w.done
	return 0, w.err
}

// TestExecInsert_InsertError verifies that when the writer fails and cancels
// its ctx, as a DBWriter does when an insert fails, execInsert reports the
// writer's error, not the cancellation that stopped sending (gh1841).
func TestExecInsert_InsertError(t *testing.T) {
	t.Parallel()

	insertErr := errors.New("insert failed")
	w := &cancelingWriter{err: insertErr}
	r := stdcsv.NewReader(strings.NewReader("a\nb\nc\n"))
	_, err := csv.ExecInsert(t.Context(), w, nil, []kind.MungeFunc{nil}, nil, nil, r)
	require.ErrorIs(t, err, insertErr)
}
