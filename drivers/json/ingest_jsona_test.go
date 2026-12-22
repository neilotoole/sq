package json_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/json"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/testh"
)

func TestIngestJSONA_NestedValues(t *testing.T) {
	t.Parallel()

	const input = `[1, 42, null]
[2, [10, 20], {"city": "Galway"}]
[3, [], {}]
[4, {"z": [18446744073709551616], "a": true}, [{"name": "a b"}, null]]`
	newRdrFn := func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(input)), nil
	}

	// Exercise nested values both in the sample and after an integer column
	// has already been created.
	for _, sampleSize := range []int{1000, 1} {
		th := testh.New(t)
		grip, err := th.Grips().OpenEphemeral(th.Context)
		require.NoError(t, err)
		job := json.NewIngestJob(grip.Source(), newRdrFn, grip, sampleSize, true)
		require.NoError(t, json.IngestJSONA(th.Context, job))

		sink, err := th.QuerySQL(grip.Source(), nil, "SELECT * FROM data ORDER BY a")
		require.NoError(t, err)
		require.Equal(t, []string{"a", "b", "c"}, sink.RecMeta.Names())
		require.Equal(t, []kind.Kind{kind.Int, kind.Text, kind.Text}, sink.RecMeta.Kinds())
		require.Equal(t, []record.Record{
			{int64(1), "42", nil},
			{int64(2), `[10,20]`, `{"city":"Galway"}`},
			{int64(3), `[]`, `{}`},
			{int64(4), `{"z":[18446744073709551616],"a":true}`, `[{"name":"a b"},null]`},
		}, sink.Recs)
	}
}

// waitSpy records whether Wait was invoked. It defers cancellation until
// Wait, so only the writer's error channel can interrupt a blocked Scan.
type waitSpy struct {
	libsq.RecordWriter
	cancel context.CancelFunc
	waited atomic.Bool
}

// Open implements libsq.RecordWriter.
func (w *waitSpy) Open(ctx context.Context, cancel context.CancelFunc, meta record.Meta) (
	chan<- record.Record, <-chan error, error,
) {
	w.cancel = cancel
	return w.RecordWriter.Open(ctx, nil, meta)
}

// Wait implements libsq.RecordWriter.
func (w *waitSpy) Wait() (int64, error) {
	defer w.cancel()
	w.waited.Store(true)
	return w.RecordWriter.Wait()
}

// blockedJSONA returns the input rows and then blocks until closed.
type blockedJSONA struct {
	*io.PipeReader
	rows    *strings.Reader
	blocked chan struct{}
}

func (r *blockedJSONA) Read(p []byte) (int, error) {
	if r.rows.Len() > 0 {
		return r.rows.Read(p)
	}
	close(r.blocked)
	return r.PipeReader.Read(p)
}

// TestExecInsertJSONA_MungeError verifies that when a JSONA value fails to
// munge, execInsertJSONA rolls back the records it has already sent to the
// writer, rather than committing them, and that the writer has finished, with
// its connection back in the pool, before execInsertJSONA returns. The caller
// (ingest) closes the DB and deletes its file next, which must not happen while
// the writer's tx is still open (gh1463).
func TestExecInsertJSONA_MungeError(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	ctx := th.Context
	grip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	tblDef := schema.NewTable("munge_err", []string{"A"}, []kind.Kind{kind.Text})
	require.NoError(t, grip.SQLDriver().CreateTable(ctx, db, tblDef))

	pr, pw := io.Pipe()
	defer pw.Close()
	r := &blockedJSONA{
		PipeReader: pr,
		rows:       strings.NewReader("[\"a\"]\n[\"b\"]\n[\"bad\"]\n"),
		blocked:    make(chan struct{}),
	}
	errBad := errors.New("bad value")
	munge := func(v any) (any, error) {
		if v == "bad" {
			// Fail only once Scan has started reading the next line.
			<-r.blocked
			return nil, errBad
		}
		return v, nil
	}

	w := &waitSpy{RecordWriter: libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tblDef, libsq.IngestOptions{
		MungeFuncs: []kind.MungeFunc{munge},
	})}
	timer := time.AfterFunc(5*time.Second, func() { _ = pw.Close() })
	_, err = json.ExecInsertJSONA(ctx, w, tblDef, r)
	require.True(t, timer.Stop(), "writer failure did not interrupt Scan")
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
