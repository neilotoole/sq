package json_test

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/json"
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

// TestExecInsertJSONA_MungeError verifies that when a JSONA value fails to
// munge, execInsertJSONA rolls back the records it has already sent to the
// writer, rather than committing them, and that the writer has finished, with
// its connection back in the pool, before execInsertJSONA returns. The caller
// (ingest) closes the DB and deletes its file next, which must not happen while
// the writer's tx is still open (gh1463).
func TestExecInsertJSONA_MungeError(t *testing.T) {
	t.Parallel()

	th, _, drvr, grip, db := testh.NewWith(t, testsrc.EmptyDB)
	ctx := th.Context

	tblDef := schema.NewTable("munge_err", []string{"A"}, []kind.Kind{kind.Text})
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

	r := strings.NewReader("[\"a\"]\n[\"b\"]\n[\"bad\"]\n[\"c\"]\n")

	w := &waitSpy{RecordWriter: libsq.NewDBWriter(libsq.MsgIngestRecords, grip, tblDef.Name, 10)}
	_, err = json.ExecInsertJSONA(ctx, w, recMeta, r, tblDef.ColNames(), []kind.MungeFunc{munge}, nil)
	require.ErrorIs(t, err, errBad)
	require.Contains(t, err.Error(), `column "A", row 3`)

	require.True(t, w.waited.Load(), "execInsertJSONA must wait for the writer before returning")
	require.Zero(t, db.Stats().InUse, "the writer's connection must be back in the pool")

	// Waiting again is a no-op here. It makes the row count below
	// deterministic even if execInsertJSONA didn't wait.
	_, _ = w.Wait()

	var count int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM munge_err").Scan(&count))
	require.Zero(t, count, "the records sent before the error must be rolled back")
}
