package diffdoc_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// readAllByChunks reads r in small fixed-size chunks, exercising the Read path
// with buffers smaller than the content. It returns the accumulated bytes.
func readAllByChunks(t *testing.T, r io.Reader, chunk int) []byte {
	t.Helper()
	var got []byte
	buf := make([]byte, chunk)
	zeroReads := 0
	for {
		n, err := r.Read(buf)
		got = append(got, buf[:n]...)
		if err == io.EOF {
			return got
		}
		require.NoError(t, err)
		// Fail fast rather than spin forever if a (buggy) reader keeps
		// returning (0, nil) for a non-empty buffer.
		if n == 0 {
			zeroReads++
			require.Less(t, zeroReads, 100, "reader returned (0, nil) repeatedly")
		} else {
			zeroReads = 0
		}
	}
}

// TestHunkDoc_ReadRoundTrip is the regression test for the bug where
// HunkDoc.Read emitted the full peek buffer (zero-padded) instead of only the
// bytes actually read, corrupting output with NUL bytes.
func TestHunkDoc_ReadRoundTrip(t *testing.T) {
	const (
		title = "TITLE\n"
		hdr   = "HEADER\n"
	)
	newDoc := func() *diffdoc.HunkDoc {
		doc := diffdoc.NewHunkDoc(diffdoc.Title(title), []byte(hdr))
		h1, err := doc.NewHunk(1, 1, 1)
		require.NoError(t, err)
		_, err = h1.Write([]byte(" ctx\n-old\n+new\n"))
		require.NoError(t, err)
		h1.Seal([]byte("@@ -1,2 +1,2 @@\n"), nil)

		h2, err := doc.NewHunk(10, 10, 10)
		require.NoError(t, err)
		_, err = h2.Write([]byte(" more\n"))
		require.NoError(t, err)
		h2.Seal([]byte("@@ -10,1 +10,1 @@\n"), nil)

		doc.Seal(nil)
		return doc
	}

	const want = title + hdr +
		"@@ -1,2 +1,2 @@\n ctx\n-old\n+new\n" +
		"@@ -10,1 +10,1 @@\n more\n"

	// io.ReadAll uses a large internal buffer; the original bug surfaced here.
	got, err := io.ReadAll(newDoc())
	require.NoError(t, err)
	require.Equal(t, want, string(got))
	require.NotContains(t, string(got), "\x00", "output must not contain NUL padding")

	// Reading in tiny chunks must produce the identical result.
	got = readAllByChunks(t, newDoc(), 3)
	require.Equal(t, want, string(got))
	require.NotContains(t, string(got), "\x00")
}

// TestHunkDoc_ZeroLengthRead guards against a regression where a zero-length
// first read ran the internal peek, observed a zero-byte read, and permanently
// poisoned the doc with an "unexpected zero read" error.
func TestHunkDoc_ZeroLengthRead(t *testing.T) {
	doc := diffdoc.NewHunkDoc(diffdoc.Title("T\n"), []byte("H\n"))
	h, err := doc.NewHunk(1, 1, 1)
	require.NoError(t, err)
	_, err = h.Write([]byte("body\n"))
	require.NoError(t, err)
	h.Seal([]byte("@@ -1 +1 @@\n"), nil)
	doc.Seal(nil)

	// A zero-length read must be a no-op, not poison the doc.
	n, err := doc.Read([]byte{})
	require.NoError(t, err)
	require.Zero(t, n)

	// A subsequent real read must still return the full content.
	got, err := io.ReadAll(doc)
	require.NoError(t, err)
	require.Equal(t, "T\nH\n@@ -1 +1 @@\nbody\n", string(got))
}

func TestHunkDoc_Empty(t *testing.T) {
	doc := diffdoc.NewHunkDoc(diffdoc.Title("TITLE\n"), []byte("HEADER\n"))
	doc.Seal(nil)

	got, err := io.ReadAll(doc)
	require.NoError(t, err)
	require.Empty(t, got, "a doc with no hunks emits nothing, not the title/header")
}

func TestHunkDoc_SealError(t *testing.T) {
	wantErr := errz.New("boom")
	doc := diffdoc.NewHunkDoc(diffdoc.Title("TITLE\n"), nil)
	doc.Seal(wantErr)

	require.ErrorIs(t, doc.Err(), wantErr)
	_, err := io.ReadAll(doc)
	require.ErrorIs(t, err, wantErr)
}

func TestHunkDoc_DoubleSealPanics(t *testing.T) {
	doc := diffdoc.NewHunkDoc(nil, nil)
	doc.Seal(nil)
	require.Panics(t, func() { doc.Seal(nil) })
}

func TestHunkDoc_NewHunkAfterSeal(t *testing.T) {
	doc := diffdoc.NewHunkDoc(nil, nil)
	doc.Seal(nil)
	_, err := doc.NewHunk(1, 1, 1)
	require.Error(t, err)
}

func TestHunk_DoubleSealPanics(t *testing.T) {
	doc := diffdoc.NewHunkDoc(nil, nil)
	h, err := doc.NewHunk(1, 1, 1)
	require.NoError(t, err)
	h.Seal(nil, nil)
	require.Panics(t, func() { h.Seal(nil, nil) })
}

func TestUnifiedDoc_ReadRoundTrip(t *testing.T) {
	const (
		title = "TITLE\n"
		body  = "--- a\n+++ b\n@@ -1 +1 @@\n-x\n+y\n"
	)
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title(title))
	_, err := doc.Write([]byte(body))
	require.NoError(t, err)
	doc.Seal(nil)

	got, err := io.ReadAll(doc)
	require.NoError(t, err)
	require.Equal(t, title+body, string(got))
}

func TestUnifiedDoc_Empty(t *testing.T) {
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n"))
	doc.Seal(nil)

	got, err := io.ReadAll(doc)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestUnifiedDoc_CloseIdempotent(t *testing.T) {
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n"))
	_, err := doc.Write([]byte("body\n"))
	require.NoError(t, err)
	doc.Seal(nil)

	require.NoError(t, doc.Close())
	// A second Close must not panic and must return the same (nil) error.
	require.NotPanics(t, func() {
		require.NoError(t, doc.Close())
	})
}

// TestColorize_MalformedSection guards against the out-of-range panic on a
// line that starts with "@@ " but has no closing "@@".
func TestColorize_MalformedSection(t *testing.T) {
	clrs := diffdoc.NewColors()
	clrs.EnableColor(true)

	var got []byte
	r := diffdoc.NewColorizer(context.Background(), clrs, strings.NewReader("@@ x\n"))
	require.NotPanics(t, func() {
		var err error
		got, err = io.ReadAll(r)
		require.NoError(t, err)
	})
	// The malformed line must still be emitted (colorized as a section), not
	// silently dropped.
	require.Contains(t, string(got), "@@ x", "malformed section content must be preserved")
}

// TestExecute_NilDiffer ensures Execute (and its deferred cleanup) tolerates
// nil entries in the differs slice.
func TestExecute_NilDiffer(t *testing.T) {
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n"))
	_, err := doc.Write([]byte("body\n"))
	require.NoError(t, err)
	doc.Seal(nil)

	differ := diffdoc.NewDiffer(doc, func(_ context.Context, _ func(error)) {})
	differs := []*diffdoc.Differ{nil, differ, nil}

	buf := &bytes.Buffer{}
	hasDiffs, err := diffdoc.Execute(context.Background(), buf, 0, differs)
	require.NoError(t, err)
	require.True(t, hasDiffs)
	require.Equal(t, "TITLE\nbody\n", buf.String())
}

// TestExecute_ReportsCancelCause verifies that when one differ fails, and so
// cancels the others, Execute returns the failing differ's error, rather than
// the context error that a canceled differ sealed into its doc. The canceled
// differ's doc comes first in the output, so it's read first. Previously,
// Execute returned that doc's context error, and the CLI printed "canceled"
// instead of the cause. See #1563.
func TestExecute_ReportsCancelCause(t *testing.T) {
	wantErr := errz.New("the real failure")

	canceledDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("CANCELED\n"))
	canceled := diffdoc.NewDiffer(canceledDoc, func(ctx context.Context, _ func(error)) {
		<-ctx.Done()
		canceledDoc.Seal(errz.Err(ctx.Err()))
	})

	failingDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("FAILING\n"))
	failing := diffdoc.NewDiffer(failingDoc, func(_ context.Context, _ func(error)) {
		failingDoc.Seal(wantErr)
	})

	buf := &bytes.Buffer{}
	_, err := diffdoc.Execute(context.Background(), buf, -1, []*diffdoc.Differ{canceled, failing})
	require.Error(t, err)
	require.ErrorIs(t, err, wantErr)
	require.False(t, errz.IsErrContext(err), "want the cause, not the context error: %v", err)
}

// TestExecute_ReportsCancelCauseOverInterruptError verifies that when one
// differ fails, and so cancels the others, Execute returns the failing
// differ's error, rather than the error that a canceled differ sealed into its
// doc when the cancellation interrupted its query. A driver can report the
// interruption with an error of its own, such as DuckDB's "INTERRUPT Error:
// Interrupted!", which isn't a context error. The canceled differ's doc comes
// first in the output, so it's read first. See #1759.
func TestExecute_ReportsCancelCauseOverInterruptError(t *testing.T) {
	wantErr := errz.New("the real failure")
	interruptErr := errz.New("INTERRUPT Error: Interrupted!")

	canceledDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("CANCELED\n"))
	canceled := diffdoc.NewDiffer(canceledDoc, func(ctx context.Context, _ func(error)) {
		<-ctx.Done()
		canceledDoc.Seal(interruptErr)
	})

	failingDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("FAILING\n"))
	failing := diffdoc.NewDiffer(failingDoc, func(_ context.Context, _ func(error)) {
		failingDoc.Seal(wantErr)
	})

	buf := &bytes.Buffer{}
	_, err := diffdoc.Execute(context.Background(), buf, -1, []*diffdoc.Differ{canceled, failing})
	require.Error(t, err)
	require.ErrorIs(t, err, wantErr)
	require.NotErrorIs(t, err, interruptErr)
}

// TestExecute_ReportsWriteErrorOverDifferError verifies that when writing the
// output fails, Execute returns that error, even if a differ has also failed,
// and so canceled ctx, by the time the write returns. See #2168.
func TestExecute_ReportsWriteErrorOverDifferError(t *testing.T) {
	writeErr := errz.New("output file is full")

	var differCtx context.Context
	writing := make(chan struct{})
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("DOC\n"))
	_, err := doc.Write([]byte("body\n"))
	require.NoError(t, err)
	written := diffdoc.NewDiffer(doc, func(ctx context.Context, _ func(error)) {
		differCtx = ctx
		doc.Seal(nil)
	})

	failingDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("FAILING\n"))
	failing := diffdoc.NewDiffer(failingDoc, func(_ context.Context, _ func(error)) {
		<-writing
		failingDoc.Seal(errz.New("query failed for second table"))
	})

	// The write fails only once the failing differ has canceled ctx.
	w := writerFunc(func([]byte) (int, error) {
		close(writing)
		<-differCtx.Done()
		return 0, writeErr
	})

	_, err = diffdoc.Execute(context.Background(), w, -1, []*diffdoc.Differ{written, failing})
	require.ErrorIs(t, err, writeErr)
}

// writerFunc is an [io.Writer] that calls itself.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// TestExecute_ReportsDocError verifies that the error of the only differ's doc
// is returned. The differ doesn't call its cancel function: sealing the doc
// with an error is enough.
func TestExecute_ReportsDocError(t *testing.T) {
	wantErr := errz.New("doc failure")

	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("DOC\n"))
	differ := diffdoc.NewDiffer(doc, func(_ context.Context, _ func(error)) {
		doc.Seal(wantErr)
	})

	_, err := diffdoc.Execute(context.Background(), io.Discard, 1, []*diffdoc.Differ{differ})
	require.ErrorIs(t, err, wantErr)
}

// TestExecute_WaitsForDiffers verifies that Execute doesn't return until every
// differ has returned, even one that keeps working after its doc is sealed and
// read. Previously, Execute returned once it had read the docs, and a differ
// could outlive it: in tests, its log output then arrived after the test had
// completed, which panics.
func TestExecute_WaitsForDiffers(t *testing.T) {
	var returned atomic.Bool
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n"))
	differ := diffdoc.NewDiffer(doc, func(_ context.Context, _ func(error)) {
		doc.Seal(nil)
		time.Sleep(100 * time.Millisecond)
		returned.Store(true)
	})

	_, err := diffdoc.Execute(context.Background(), io.Discard, -1, []*diffdoc.Differ{differ})
	require.NoError(t, err)
	require.True(t, returned.Load(), "Execute returned before the differ did")
}

// TestExecute_CancelsDiffersOnError verifies that when writing the output
// fails, Execute cancels the differs before waiting for them, so that a differ
// that works until it's canceled doesn't hold up Execute indefinitely. A
// differ that fails cancels the others itself; a failed write doesn't.
func TestExecute_CancelsDiffersOnError(t *testing.T) {
	wantErr := errz.New("write failed")

	var returned atomic.Bool
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n"))
	differ := diffdoc.NewDiffer(doc, func(ctx context.Context, _ func(error)) {
		_, _ = doc.Write([]byte("body\n"))
		doc.Seal(nil)
		select {
		case <-ctx.Done():
			returned.Store(true)
		case <-time.After(5 * time.Second):
		}
	})

	_, err := diffdoc.Execute(context.Background(), errWriter{err: wantErr}, -1, []*diffdoc.Differ{differ})
	require.ErrorIs(t, err, wantErr)
	require.True(t, returned.Load(), "the differ wasn't canceled before Execute waited for it")
}

// errWriter is an io.Writer whose Write always fails with err.
type errWriter struct {
	err error
}

func (w errWriter) Write([]byte) (int, error) {
	return 0, w.err
}

// TestExecute_Streams verifies that Execute writes a doc's output while that
// doc's differ is still running, even when the concurrency limit means the
// next differ can't start until it returns. Here the first differ doesn't
// return until its output has been written to w.
func TestExecute_Streams(t *testing.T) {
	w := &signalWriter{written: make(chan struct{})}

	var sawOutput atomic.Bool
	firstDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("FIRST\n"))
	first := diffdoc.NewDiffer(firstDoc, func(_ context.Context, _ func(error)) {
		_, _ = firstDoc.Write([]byte("first body\n"))
		firstDoc.Seal(nil)
		select {
		case <-w.written:
			sawOutput.Store(true)
		case <-time.After(5 * time.Second):
		}
	})

	secondDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("SECOND\n"))
	second := diffdoc.NewDiffer(secondDoc, func(_ context.Context, _ func(error)) {
		_, _ = secondDoc.Write([]byte("second body\n"))
		secondDoc.Seal(nil)
	})

	_, err := diffdoc.Execute(context.Background(), w, 1, []*diffdoc.Differ{first, second})
	require.NoError(t, err)
	require.True(t, sawOutput.Load(), "the first doc's output wasn't written while its differ ran")
	require.Equal(t, "FIRST\nfirst body\nSECOND\nsecond body\n", w.buf.String())
}

// signalWriter is an io.Writer that closes written on its first write.
type signalWriter struct {
	written chan struct{}
	buf     bytes.Buffer
	once    sync.Once
}

func (w *signalWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	w.once.Do(func() { close(w.written) })
	return n, err
}

// eofDoc wraps a [diffdoc.UnifiedDoc], and closes drained once a Read returns
// io.EOF.
type eofDoc struct {
	*diffdoc.UnifiedDoc
	drained chan struct{}
	once    sync.Once
}

func (d *eofDoc) Read(p []byte) (int, error) {
	n, err := d.UnifiedDoc.Read(p)
	if errors.Is(err, io.EOF) {
		d.once.Do(func() { close(d.drained) })
	}
	return n, err
}

// TestExecute_ReportsLateCancelCause verifies that Execute returns an error
// that a differ reports via cancelFn after its doc has been read in full, and
// so after the output was copied without error. That includes an error that
// wraps a context error, such as a differ's own timeout.
func TestExecute_ReportsLateCancelCause(t *testing.T) {
	testCases := []struct {
		name    string
		wantErr error
	}{
		{name: "error", wantErr: errz.New("late differ failure")},
		{name: "wrapped_context_error", wantErr: errz.Wrap(context.DeadlineExceeded, "late flush timed out")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			doc := &eofDoc{UnifiedDoc: diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n")), drained: make(chan struct{})}
			differ := diffdoc.NewDiffer(doc, func(_ context.Context, cancelFn func(error)) {
				doc.Seal(nil)
				<-doc.drained
				// Let the copy return before the error is reported.
				time.Sleep(100 * time.Millisecond)
				cancelFn(tc.wantErr)
			})

			_, err := diffdoc.Execute(context.Background(), io.Discard, 1, []*diffdoc.Differ{differ})
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

// TestExecute_LateParentCancelNotAnError verifies that when ctx's parent is
// canceled after the output is complete, but before the differs return,
// Execute doesn't report the cancellation, whatever its cause: the diff was
// written in full. Nor does it report an error that a differ reports after,
// and because of, the parent's cancellation.
func TestExecute_LateParentCancelNotAnError(t *testing.T) {
	testCases := []struct {
		cause error
		name  string
		// differReports, if true, has the differ report the cancellation via
		// cancelFn after the parent is canceled.
		differReports bool
	}{
		{name: "canceled"},
		{name: "custom_cause", cause: errz.New("parent shutdown")},
		{name: "differ_reports_cause", cause: errz.New("parent shutdown"), differReports: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)

			doc := &eofDoc{UnifiedDoc: diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n")), drained: make(chan struct{})}
			differ := diffdoc.NewDiffer(doc, func(ctx context.Context, cancelFn func(error)) {
				_, _ = doc.Write([]byte("body\n"))
				doc.Seal(nil)
				<-doc.drained
				time.Sleep(100 * time.Millisecond)
				cancel(tc.cause)
				if tc.differReports {
					<-ctx.Done()
					cancelFn(errz.Err(context.Cause(ctx)))
				}
			})

			buf := &bytes.Buffer{}
			hasDiffs, err := diffdoc.Execute(ctx, buf, 1, []*diffdoc.Differ{differ})
			require.NoError(t, err)
			require.True(t, hasDiffs)
			require.Equal(t, "TITLE\nbody\n", buf.String())
		})
	}
}

// TestExecute_ConcurrentLateCancelReportsWinner verifies that when a differ and
// ctx's parent cancel ctx at the same time, after the output is complete,
// Execute's result follows the cancellation that took effect: the differ's
// error if the differ's won, and no error if the parent's won.
func TestExecute_ConcurrentLateCancelReportsWinner(t *testing.T) {
	parentErr := errz.New("parent canceled")
	differErr := errz.New("differ failed")

	for i := range 50000 {
		parent, cancelParent := context.WithCancelCause(context.Background())
		doc := &eofDoc{UnifiedDoc: diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n")), drained: make(chan struct{})}
		winnerCh := make(chan error, 1)
		differ := diffdoc.NewDiffer(doc, func(ctx context.Context, cancelFn func(error)) {
			doc.Seal(nil)
			<-doc.drained
			runtime.Gosched()
			done := make(chan struct{})
			go func() {
				cancelParent(parentErr)
				close(done)
			}()
			if i%2 == 0 {
				runtime.Gosched()
			}
			cancelFn(differErr)
			<-done
			winnerCh <- context.Cause(ctx)
		})

		_, err := diffdoc.Execute(parent, io.Discard, 1, []*diffdoc.Differ{differ})
		winner := <-winnerCh
		cancelParent(nil)

		if errors.Is(winner, differErr) {
			require.ErrorIs(t, err, differErr, "attempt %d: the differ's cancellation took effect", i)
		} else {
			require.NoError(t, err, "attempt %d: the parent's cancellation took effect", i)
		}
	}
}

// blockingWriter is an io.Writer whose first Write closes started, then waits
// for release before it returns.
type blockingWriter struct {
	started, release chan struct{}
}

func (w blockingWriter) Write(p []byte) (int, error) {
	close(w.started)
	<-w.release
	return len(p), nil
}

// TestExecute_ReturnsUntaggedCause verifies that when a differ cancels ctx
// while the output is being written, Execute returns the differ's error as
// is, not wrapped in the tag that Execute uses internally to identify a
// differ's cancellation.
func TestExecute_ReturnsUntaggedCause(t *testing.T) {
	wantErr := errz.New("differ failed during output")
	w := blockingWriter{started: make(chan struct{}), release: make(chan struct{})}
	doc := diffdoc.NewUnifiedDoc(diffdoc.Title("TITLE\n"))
	differ := diffdoc.NewDiffer(doc, func(_ context.Context, cancelFn func(error)) {
		_, _ = doc.Write([]byte("body\n"))
		doc.Seal(nil)
		<-w.started
		cancelFn(wantErr)
		close(w.release)
	})

	_, err := diffdoc.Execute(context.Background(), w, 1, []*diffdoc.Differ{differ})
	require.Same(t, wantErr, err)
}

// TestExecute_NestedReportsOwnDiffersOnly verifies that an Execute that runs
// within a differ of another Execute doesn't report an outer differ's
// cancellation as its own failure: for the inner Execute, that's a
// cancellation of its parent, after its output was complete.
func TestExecute_NestedReportsOwnDiffersOnly(t *testing.T) {
	wantErr := errz.New("outer differ failed")
	innerErrCh := make(chan error, 1)
	outerCanceled := make(chan struct{})

	innerDoc := &eofDoc{UnifiedDoc: diffdoc.NewUnifiedDoc(diffdoc.Title("INNER\n")), drained: make(chan struct{})}
	firstDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("FIRST\n"))
	secondDoc := diffdoc.NewUnifiedDoc(diffdoc.Title("SECOND\n"))

	first := diffdoc.NewDiffer(firstDoc, func(ctx context.Context, _ func(error)) {
		inner := diffdoc.NewDiffer(innerDoc, func(_ context.Context, _ func(error)) {
			innerDoc.Seal(nil)
			<-outerCanceled
		})
		_, err := diffdoc.Execute(ctx, io.Discard, 1, []*diffdoc.Differ{inner})
		innerErrCh <- err
		firstDoc.Seal(err)
	})
	second := diffdoc.NewDiffer(secondDoc, func(_ context.Context, cancelFn func(error)) {
		<-innerDoc.drained
		time.Sleep(100 * time.Millisecond)
		cancelFn(wantErr)
		close(outerCanceled)
		secondDoc.Seal(wantErr)
	})

	_, err := diffdoc.Execute(context.Background(), io.Discard, 2, []*diffdoc.Differ{first, second})
	require.ErrorIs(t, err, wantErr)
	require.NoError(t, <-innerErrCh, "the inner Execute's output was complete before its parent was canceled")
}

func TestWriteLines(t *testing.T) {
	testCases := []struct {
		name, in, want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "one_line", in: "a\n", want: "<+a>\n"},
		{name: "no_final_newline", in: "a\nb", want: "<+a>\n<+b>\n"},
		{name: "blank_line", in: "a\n\nb\n", want: "<+a>\n<+>\n<+b>\n"},
		{name: "carriage_return", in: "a\r\nb\n", want: "<+a\r>\n<+b>\n"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			require.NoError(t, diffdoc.WriteLines(buf, []byte("<+"), []byte(tc.in), []byte(">\n")))
			require.Equal(t, tc.want, buf.String())
		})
	}
}

// TestWriteLines_oneWrite verifies that WriteLines writes text with a single
// Write call, however many lines it has. A hunk's buffer can be a file, where a
// call per line makes a large diff many times slower.
func TestWriteLines_oneWrite(t *testing.T) {
	w := &countWriter{}
	require.NoError(t, diffdoc.WriteLines(w, []byte("+"), []byte("a\nb\nc\n"), []byte("\n")))
	require.Equal(t, 1, w.count)

	require.NoError(t, diffdoc.WriteLines(w, []byte("+"), nil, []byte("\n")))
	require.Equal(t, 1, w.count, "nothing to write")
}

// countWriter counts the calls to Write.
type countWriter struct {
	count int
}

func (w *countWriter) Write(p []byte) (int, error) {
	w.count++
	return len(p), nil
}
