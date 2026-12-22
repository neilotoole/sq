package explore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
)

// drainMsgs reads up to n messages from a channel or fails the test
// on timeout.
func drainMsgs(t *testing.T, ch <-chan any, n int) []any {
	t.Helper()
	out := make([]any, 0, n)
	timeout := time.After(2 * time.Second)
	for len(out) < n {
		select {
		case m, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, m)
		case <-timeout:
			t.Fatalf("timed out waiting for messages; got %d/%d", len(out), n)
		}
	}
	return out
}

func TestPreviewWriter_EmitsMetaThenRows(t *testing.T) {
	msgCh := make(chan any, 16)
	stopped := false
	pw := newPreviewWriter("@x", "actor", 3, func(m any) { msgCh <- m }, func() { stopped = true })

	recMeta := record.Meta{}
	cancelled := false
	cancel := func() { cancelled = true }
	recCh, errCh, err := pw.Open(context.Background(), cancel, recMeta)
	require.NoError(t, err)

	go func() {
		recCh <- record.Record{nil}
		recCh <- record.Record{nil}
		close(recCh)
	}()

	// Expect a meta msg first, then at least one row batch.
	msgs := drainMsgs(t, msgCh, 2)
	_, ok := msgs[0].(previewMetaLoadedMsg)
	require.True(t, ok, "first msg should be meta; got %T", msgs[0])
	_, ok = msgs[1].(previewRowsAppendedMsg)
	require.True(t, ok, "second msg should be rows; got %T", msgs[1])

	written, err := pw.Wait()
	require.NoError(t, err)
	require.Equal(t, int64(2), written)
	_ = errCh
	require.False(t, stopped, "should not stop the pipeline when caller closes recCh below cap")
	require.True(t, cancelled, "Wait must invoke the Open cancelFn per the RecordWriter contract")
}

func TestPreviewWriter_SnapshotsMetadata(t *testing.T) {
	msgs := make(chan any, 2)
	pw := newPreviewWriter("@x", "actor", 2, func(msg any) { msgs <- msg }, nil)
	meta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{
		Name: "a\tname", Kind: kind.Unknown, DatabaseTypeName: "TIMETZ",
	}, "")}
	ch, _, err := pw.Open(t.Context(), nil, meta)
	require.NoError(t, err)
	close(ch)
	record.SetKindIfUnknown(meta, 0, kind.Int)
	got := (<-msgs).(previewMetaLoadedMsg).recMeta
	require.Equal(t, kind.Unknown, got[0].Kind())
	require.Equal(t, "TIMETZ", got[0].DatabaseTypeName())
	require.NotContains(t, got[0].MungedName(), "\t")
	_, err = pw.Wait()
	require.NoError(t, err)
}

func TestPreviewWriter_CancelsAtCap(t *testing.T) {
	stopped := false
	pw := newPreviewWriter("@x", "actor", 2, func(_ any) {}, func() { stopped = true })

	cancelled := false
	cancel := func() { cancelled = true }
	recCh, _, err := pw.Open(context.Background(), cancel, record.Meta{})
	require.NoError(t, err)

	// Simulate a producer that hasn't seen the stop yet. Send enough
	// records to fill the channel and require the drain to make progress.
	defer close(recCh)
	timeout := time.After(2 * time.Second)
	for range 2 + cap(recCh) + 1 {
		select {
		case recCh <- record.Record{nil}:
		case <-timeout:
			t.Fatal("writer did not drain records after reaching the cap")
		}
	}

	written, err := pw.Wait()
	require.NoError(t, err)
	require.Equal(t, int64(2), written, "should have written exactly capRows records")
	require.True(t, stopped, "writer must stop the pipeline at row cap")
	require.True(t, cancelled, "Wait must invoke the Open cancelFn per the RecordWriter contract")
}

func TestPreviewWriter_NoRowsBeforeClose(t *testing.T) {
	msgCh := make(chan any, 16)
	pw := newPreviewWriter("@x", "actor", 100, func(m any) { msgCh <- m }, func() {})

	recCh, errCh, err := pw.Open(context.Background(), func() {}, record.Meta{})
	require.NoError(t, err)
	_ = errCh

	close(recCh)
	written, err := pw.Wait()
	require.NoError(t, err)
	require.Equal(t, int64(0), written)
}
