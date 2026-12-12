package csv_test

import (
	stdcsv "encoding/csv"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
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

// TestExecInsert_InsertError verifies that when the insert fails, execInsert
// reports the insert error. The writer cancels its ctx when it fails, so the
// send loop can stop with a cancellation error instead (gh1841). The writer's
// cancel races the send loop, so the test runs several times.
func TestExecInsert_InsertError(t *testing.T) {
	t.Parallel()

	th, _, drvr, grip, db := testh.NewWith(t, testsrc.EmptyDB)
	ctx := th.Context

	_, err := db.ExecContext(ctx, `CREATE TABLE insert_err (val INTEGER CHECK (val < 0))`)
	require.NoError(t, err)
	colTypes, err := drvr.TableColumnTypes(ctx, db, "insert_err", []string{"val"})
	require.NoError(t, err)
	recMeta, _, err := drvr.RecordMeta(ctx, colTypes, nil)
	require.NoError(t, err)

	// Many SQLite batches of values that the CHECK constraint rejects.
	var sb strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&sb, "%d\n", i+1)
	}
	data := sb.String()

	for range 30 {
		w := libsq.NewDBWriter(libsq.MsgIngestRecords, grip, "insert_err", 10)
		r := stdcsv.NewReader(strings.NewReader(data))
		_, err = csv.ExecInsert(ctx, w, recMeta, []kind.MungeFunc{nil}, nil, nil, r)
		require.ErrorContains(t, err, "CHECK constraint failed")
	}
}
