package diff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// These tests exercise recordDiffer.exec, which is the sole consumer of the
// github.com/neilotoole/tailbuf package in sq. The tailbuf holds the trailing
// window of record pairs so that exec can emit the "before" context lines that
// precede a differing record, via tailbuf.SliceNominal. Each test feeds a
// hand-crafted sequence of record pairs and asserts on the resulting diff
// hunks. The most important case is clear_tailbuf_on_hunk_max_size, which
// covers the previously-untested tb.Clear() path: tailbuf's Clear() semantics
// changed between v0.0.4 and v0.1.1, and these tests pin the behavior across
// that upgrade.

// capturedHunk records what recordDiffer.exec passed to the RecordHunkWriter
// for a single hunk: the nominal offset, plus the row index and equality of
// each record pair in the hunk. This captures exactly the tailbuf-driven record
// window, free of output-format noise.
type capturedHunk struct {
	offset int
	rows   []int
	equal  []bool
}

// fakeHunkWriter is a RecordHunkWriter that captures the pairs and offset for
// each hunk rather than rendering diff text. It isolates the tailbuf-driven
// record-window selection from output formatting (and avoids an import cycle
// that real output writers, which depend on this package, would introduce).
type fakeHunkWriter struct {
	hunks []capturedHunk
}

var _ RecordHunkWriter = (*fakeHunkWriter)(nil)

// WriteHunk implements RecordHunkWriter.
func (f *fakeHunkWriter) WriteHunk(_ context.Context, hunk *diffdoc.Hunk,
	_, _ record.Meta, pairs []record.Pair,
) {
	ch := capturedHunk{offset: hunk.Offset()}
	var body strings.Builder
	for _, p := range pairs {
		ch.rows = append(ch.rows, p.Row())
		ch.equal = append(ch.equal, p.Equal())
		fmt.Fprintf(&body, "%d:%t\n", p.Row(), p.Equal())
	}
	f.hunks = append(f.hunks, ch)

	// Write the body before sealing; it's a programming error to write after
	// Seal. The header is arbitrary deterministic text; exec doesn't inspect it.
	_, _ = hunk.Write([]byte(body.String()))
	hunk.Seal([]byte(fmt.Sprintf("@@ offset=%d @@\n", hunk.Offset())), nil)
}

// runRecordDiffer drives recordDiffer.exec with a synthetic stream of record
// pairs. The equal slice describes the stream: equal[i] == true produces a
// matching pair at row i, false produces a differing pair. It returns the
// captured hunks and the fully-rendered (sealed) diff document.
func runRecordDiffer(t *testing.T, numLines, hunkMaxSize int, equal []bool) (*fakeHunkWriter, string) {
	t.Helper()

	fake := &fakeHunkWriter{}
	rd := &recordDiffer{
		cfg: &Config{
			Lines:            numLines,
			HunkMaxSize:      hunkMaxSize,
			RecordHunkWriter: fake,
		},
		// The fake writer ignores record.Meta, so recMetaFn may return nil.
		recMetaFn: func() (rm1, rm2 record.Meta) { return nil, nil },
	}

	doc := diffdoc.NewHunkDoc(
		diffdoc.Titlef(nil, "test diff"),
		diffdoc.Headerf(nil, "left", "right"),
	)

	ch := make(chan record.Pair, len(equal)+1)
	for i, eq := range equal {
		if eq {
			rec := record.Record{fmt.Sprintf("r%d", i)}
			ch <- record.NewPair(i, rec, rec)
			continue
		}
		ch <- record.NewPair(i, record.Record{fmt.Sprintf("a%d", i)}, record.Record{fmt.Sprintf("b%d", i)})
	}
	close(ch)

	err := rd.exec(context.Background(), ch, doc)
	require.NoError(t, err)

	doc.Seal(nil)
	require.NoError(t, doc.Err())

	// Read the sealed doc to confirm hunk sealing/reading works end-to-end and
	// doesn't deadlock.
	out, err := io.ReadAll(doc)
	require.NoError(t, err)

	return fake, string(out)
}

// TestRecordDifferExec_CancelMidLookahead is the regression test for issue
// #906. When the context is canceled while exec is in its look-ahead loop, exec
// has already created a hunk (via doc.NewHunk) but has not yet populated it (the
// only path that seals it). exec must seal that orphaned hunk before returning,
// otherwise a reader that traverses the doc's hunks blocks forever on the
// unsealed hunk.
func TestRecordDifferExec_CancelMidLookahead(t *testing.T) {
	fake := &fakeHunkWriter{}
	rd := &recordDiffer{
		cfg: &Config{
			// numLines=1 means the look-ahead needs two contiguous matching pairs
			// before it stops, so a single matching pair leaves exec blocked in the
			// look-ahead select, waiting for more.
			Lines:            1,
			HunkMaxSize:      100,
			RecordHunkWriter: fake,
		},
		recMetaFn: func() (rm1, rm2 record.Meta) { return nil, nil },
	}

	doc := diffdoc.NewHunkDoc(
		diffdoc.Titlef(nil, "test diff"),
		diffdoc.Headerf(nil, "left", "right"),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Unbuffered channel: each send completes only once exec receives it, which
	// makes the sequence below deterministic with no timing assumptions.
	ch := make(chan record.Pair)
	execErrCh := make(chan error, 1)
	go func() {
		execErrCh <- rd.exec(ctx, ch, doc)
	}()

	// A differing pair makes exec create a hunk and enter the look-ahead loop.
	ch <- record.NewPair(0, record.Record{"a0"}, record.Record{"b0"})
	// A matching pair is consumed inside the look-ahead select; with numLines=1
	// it is not enough to stop, so exec loops back to the select and waits.
	ch <- record.NewPair(1, record.Record{"r1"}, record.Record{"r1"})
	// Now exec is committed to the look-ahead select with an empty channel, so
	// canceling makes it take the ctx-done branch (break LOOP) with a hunk
	// created but not populated.
	cancel()

	err := <-execErrCh
	require.Error(t, err, "exec should return the context error")

	// The hunk was orphaned mid-look-ahead: it was created but populateHunk (the
	// only path that calls the writer) never ran. Asserting the writer saw no
	// hunks confirms we are exercising the orphaned-hunk path, not a normally
	// populated one, so the test cannot pass for the wrong reason.
	require.Empty(t, fake.hunks, "populateHunk must not have run on the cancel path")

	// Seal the doc without an error to force the reader to traverse the hunks.
	// (The production caller seals with the error, which short-circuits Read and
	// masks an unsealed hunk; sealing nil here exposes it.)
	doc.Seal(nil)

	type readResult struct {
		err error
	}
	done := make(chan readResult, 1)
	go func() {
		_, readErr := io.ReadAll(doc)
		done <- readResult{err: readErr}
	}()

	select {
	case res := <-done:
		// Reader completed (did not hang): the orphaned hunk was sealed. It was
		// sealed with the context error, so reading it surfaces that error, which
		// also proves a hunk really was created and is now readable.
		require.Error(t, res.err, "the orphaned hunk should be sealed with the context error")
	case <-time.After(10 * time.Second):
		t.Fatal("io.ReadAll hung: exec left a hunk unsealed (issue #906)")
	}
}

// panicHunkWriter mimics recordHunkWriterAdapter.WriteHunk's contract: it always
// seals the hunk via a defer (even when it panics), then panics. It is used to
// prove that exec does not double-seal the hunk on a populateHunk panic, which
// would replace the original panic with a confusing "already sealed" panic.
type panicHunkWriter struct{}

var _ RecordHunkWriter = panicHunkWriter{}

func (panicHunkWriter) WriteHunk(_ context.Context, hunk *diffdoc.Hunk,
	_, _ record.Meta, _ []record.Pair,
) {
	defer hunk.Seal(nil, nil)
	panic("boom in WriteHunk")
}

// TestRecordDifferExec_WriteHunkPanicNoDoubleSeal guards the #906 fix against
// regressing to a deferred seal. populateHunk (via WriteHunk) seals the hunk in
// its own defer even on panic, so exec must not also seal it on the panic path,
// or it double-seals and the original panic is masked.
func TestRecordDifferExec_WriteHunkPanicNoDoubleSeal(t *testing.T) {
	rd := &recordDiffer{
		cfg: &Config{
			// numLines=0 makes a single matching pair after the difference enough
			// to close the look-ahead and reach populateHunk.
			Lines:            0,
			HunkMaxSize:      100,
			RecordHunkWriter: panicHunkWriter{},
		},
		recMetaFn: func() (rm1, rm2 record.Meta) { return nil, nil },
	}

	doc := diffdoc.NewHunkDoc(
		diffdoc.Titlef(nil, "test diff"),
		diffdoc.Headerf(nil, "left", "right"),
	)

	ch := make(chan record.Pair, 2)
	ch <- record.NewPair(0, record.Record{"a0"}, record.Record{"b0"}) // differs: creates a hunk
	ch <- record.NewPair(1, record.Record{"r1"}, record.Record{"r1"}) // matches: closes look-ahead
	close(ch)

	defer func() {
		r := recover()
		require.NotNil(t, r, "exec should propagate the original WriteHunk panic")
		require.Equal(t, "boom in WriteHunk", r,
			"exec must not convert the WriteHunk panic into a double-seal panic")
	}()

	_ = rd.exec(context.Background(), ch, doc)
}

// collectPairs runs collateByKey over two synthetic PK-ordered streams and
// returns the emitted pairs. It builds a record.Meta whose column names map
// back to keyIdxs, then passes the corresponding pkColNames so that collateByKey
// resolves indices via pkColIndexes exactly as production does.
func collectPairs(t *testing.T, keyIdxs []int, left, right []record.Record) []record.Pair {
	t.Helper()
	// Build a record.Meta with one named column per record position, so
	// pkColIndexes(recMeta, pkColNames) resolves back to keyIdxs.
	nCols := 0
	for _, r := range append(append([]record.Record{}, left...), right...) {
		if len(r) > nCols {
			nCols = len(r)
		}
	}
	names := make([]string, nCols)
	rm := make(record.Meta, nCols)
	for i := range names {
		names[i] = fmt.Sprintf("col%d", i)
		rm[i] = newFieldMeta(names[i])
	}
	// Deliver the records as the query engine does.
	newResults := func(recs []record.Record) *dbResults {
		rs := newDBResults(len(recs), nil)
		recCh, _, err := rs.Open(context.Background(), nil, rm)
		require.NoError(t, err)
		for _, r := range recs {
			recCh <- r
		}
		close(recCh)
		rs.finish(nil)
		return rs
	}
	rs1, rs2 := newResults(left), newResults(right)

	pkColNames := make([]string, len(keyIdxs))
	for i, idx := range keyIdxs {
		pkColNames[i] = names[idx]
	}

	recPairsCh := make(chan record.Pair, len(left)+len(right)+2)
	cfg := &Config{Lines: 3, StopAfter: 0}
	kc := collation{
		rs1:        rs1,
		rs2:        rs2,
		pkColNames: pkColNames,
		recPairsCh: recPairsCh,
		cfg:        cfg,
		incr:       func(int64) {},
		dbCancel:   func(error) {},
		cancelFn:   func(error) {},
	}
	err := collateByKey(context.Background(), kc)
	require.NoError(t, err)

	var got []record.Pair
	for rp := range recPairsCh {
		got = append(got, rp)
	}
	return got
}

func TestCollateByKey_ScatteredInserts(t *testing.T) {
	left := []record.Record{{int64(1)}, {int64(3)}, {int64(4)}}
	right := []record.Record{{int64(1)}, {int64(2)}, {int64(3)}, {int64(4)}}
	pairs := collectPairs(t, []int{0}, left, right)

	require.Len(t, pairs, 4)
	// Only the inserted key (2) is an "added" pair; the rest are equal.
	require.True(t, pairs[0].Equal()) // 1
	require.Nil(t, pairs[1].Rec1())   // 2 added
	require.Equal(t, int64(2), pairs[1].Rec2()[0])
	require.True(t, pairs[2].Equal()) // 3
	require.True(t, pairs[3].Equal()) // 4
}

func TestRecordDifferExec(t *testing.T) {
	testCases := []struct {
		name        string
		numLines    int
		hunkMaxSize int
		equal       []bool
		want        []capturedHunk
	}{
		{
			name:        "all_equal_no_hunks",
			numLines:    1,
			hunkMaxSize: 100,
			equal:       []bool{true, true, true, true},
			want:        nil,
		},
		{
			name:        "empty_stream_no_hunks",
			numLines:    1,
			hunkMaxSize: 100,
			equal:       []bool{},
			want:        nil,
		},
		{
			name:        "single_diff_mid_stream",
			numLines:    2,
			hunkMaxSize: 100,
			equal:       []bool{true, true, true, false, true, true, true, true},
			want: []capturedHunk{
				{offset: 1, rows: []int{1, 2, 3, 4, 5}, equal: []bool{true, true, false, true, true}},
			},
		},
		{
			name:        "diff_at_row_zero_clamps_before_context",
			numLines:    1,
			hunkMaxSize: 100,
			equal:       []bool{false, true, true},
			want: []capturedHunk{
				{offset: 0, rows: []int{0, 1}, equal: []bool{false, true}},
			},
		},
		{
			name:        "diff_at_final_row_truncates_after_context",
			numLines:    1,
			hunkMaxSize: 100,
			equal:       []bool{true, true, false},
			want: []capturedHunk{
				{offset: 1, rows: []int{1, 2}, equal: []bool{true, false}},
			},
		},
		{
			name:        "back_to_back_diffs_single_hunk",
			numLines:    1,
			hunkMaxSize: 100,
			equal:       []bool{true, false, false, true, true, true},
			want: []capturedHunk{
				{offset: 0, rows: []int{0, 1, 2, 3}, equal: []bool{true, false, false, true}},
			},
		},
		{
			name:        "zero_context_lines",
			numLines:    0,
			hunkMaxSize: 100,
			equal:       []bool{true, false, true, true},
			want: []capturedHunk{
				{offset: 1, rows: []int{1}, equal: []bool{false}},
			},
		},
		{
			// The critical case: a run of differing pairs long enough to hit
			// HunkMaxSize forces tb.Clear(), and the next difference must start a
			// fresh hunk with no carried-over (duplicate) context. This pins the
			// tailbuf Clear()/SliceNominal interaction across the v0.0.4 -> v0.1.1
			// upgrade.
			name:        "clear_tailbuf_on_hunk_max_size",
			numLines:    1,
			hunkMaxSize: 3,
			equal:       []bool{true, false, false, false, false, true, true, true},
			want: []capturedHunk{
				{offset: 0, rows: []int{0, 1, 2}, equal: []bool{true, false, false}},
				{offset: 3, rows: []int{3, 4, 5}, equal: []bool{false, false, true}},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fake, out := runRecordDiffer(t, tc.numLines, tc.hunkMaxSize, tc.equal)

			require.Equal(t, tc.want, fake.hunks)

			// The offset reported to NewHunk must equal the nominal row of the
			// first pair in each hunk; this is the invariant that tailbuf's
			// nominal indexing underpins.
			for _, h := range fake.hunks {
				require.NotEmpty(t, h.rows)
				require.Equal(t, h.rows[0], h.offset,
					"hunk offset must equal the row of its first pair")
			}

			if len(tc.want) == 0 {
				require.Empty(t, out, "no hunks should render an empty doc")
			}
		})
	}
}

// makeAllDiff returns a []bool of length n where every element is false
// (all record pairs differ). Used to construct an all-differing stream for
// stop-trailer tests.
func makeAllDiff(n int) []bool {
	// Zero value of bool is false, so a plain make is enough.
	return make([]bool, n)
}

// runRecordDifferStop is the stop-trailer analogue of runRecordDiffer. It
// accepts a stopAfter parameter and simulates the production stop signal by
// cancelling a synthetic dbCtx with errz.ErrStop (mirroring what
// collateByKey/collatePositional do when the threshold is reached). It drives
// recordDiffer.execAndSeal, which is the method that owns the trailer logic,
// so the assertion exercises the real production code path.
func runRecordDifferStop(t *testing.T, numLines, hunkMaxSize, stopAfter int, equal []bool) string {
	t.Helper()

	fake := &fakeHunkWriter{}
	rd := &recordDiffer{
		cfg: &Config{
			Lines:            numLines,
			HunkMaxSize:      hunkMaxSize,
			StopAfter:        stopAfter,
			RecordHunkWriter: fake,
		},
		recMetaFn: func() (rm1, rm2 record.Meta) { return nil, nil },
	}

	doc := diffdoc.NewHunkDoc(
		diffdoc.Titlef(nil, "test diff"),
		diffdoc.Headerf(nil, "left", "right"),
	)

	ch := make(chan record.Pair, len(equal)+1)
	for i, eq := range equal {
		if eq {
			rec := record.Record{fmt.Sprintf("r%d", i)}
			ch <- record.NewPair(i, rec, rec)
			continue
		}
		ch <- record.NewPair(i, record.Record{fmt.Sprintf("a%d", i)}, record.Record{fmt.Sprintf("b%d", i)})
	}
	close(ch)

	// Simulate the stop signal. In production, collateByKey/collatePositional
	// call dbCancel(errz.ErrStop) when the stop threshold is reached, cancelling
	// dbCtx (not the outer ctx). We pre-cancel dbCtx here to mimic that. When
	// stopAfter is 0 no stop is configured and dbCtx is left uncancelled.
	dbCtx, dbCancel := context.WithCancelCause(context.Background())
	defer dbCancel(nil)
	if stopAfter > 0 {
		dbCancel(errz.ErrStop)
	}

	rd.execAndSeal(context.Background(), dbCtx, ch, doc)

	out, err := io.ReadAll(doc)
	require.NoError(t, err)

	return string(out)
}

// failOnTextBuffer is an [ioz.Buffer] that fails each write that contains text
// with err.
type failOnTextBuffer struct {
	ioz.Buffer
	err  error
	text string
}

func (b *failOnTextBuffer) Write(p []byte) (int, error) {
	if strings.Contains(string(p), b.text) {
		return 0, b.err
	}
	return b.Buffer.Write(p)
}

// TestExecAndSeal_noteWriteError verifies that a failed write of the stop
// trailer, or of the positional fallback note, fails the doc. Otherwise, the
// diff would end without saying that it's incomplete, or how rows were aligned.
func TestExecAndSeal_noteWriteError(t *testing.T) {
	for _, text := range []string{"stopped after", "no usable primary key"} {
		t.Run(text, func(t *testing.T) {
			errFull := errors.New("disk full")
			var canceled []error
			rd := &recordDiffer{
				cfg:       &Config{HunkMaxSize: 5000, StopAfter: 1, RecordHunkWriter: &fakeHunkWriter{}},
				recMetaFn: func() (rm1, rm2 record.Meta) { return nil, nil },
				cancelFn:  func(err error) { canceled = append(canceled, err) },
			}
			doc := diffdoc.NewHunkDoc(nil, nil, diffdoc.OptBufferFactory(func() ioz.Buffer {
				return &failOnTextBuffer{Buffer: ioz.NewDefaultBuffer(), err: errFull, text: text}
			}))

			ch := make(chan record.Pair, 1)
			ch <- record.NewPair(0, record.Record{"a"}, record.Record{"b"})
			close(ch)
			dbCtx, dbCancel := context.WithCancelCause(t.Context())
			dbCancel(errz.ErrStop)

			rd.execAndSeal(t.Context(), dbCtx, ch, doc)

			require.ErrorIs(t, doc.Err(), errFull)
			require.Len(t, canceled, 1)
			require.ErrorIs(t, canceled[0], errFull)
			got, err := io.ReadAll(doc)
			require.ErrorIs(t, err, errFull)
			require.Empty(t, got, "should not print part of a diff")
		})
	}
}

// TestStopTrailer_PresentWhenTruncated verifies that execAndSeal appends a
// "stopped after N differences" trailer when the db context was cancelled with
// errz.ErrStop, and emits no trailer when StopAfter is 0.
func TestStopTrailer_PresentWhenTruncated(t *testing.T) {
	// 10 differing pairs, StopAfter=2 -> stop occurred -> trailer present.
	out := runRecordDifferStop(t, 0, 5000, 2, makeAllDiff(10))
	require.Contains(t, out, "stopped after")

	// No StopAfter -> no stop -> no trailer.
	out = runRecordDifferStop(t, 0, 5000, 0, makeAllDiff(10))
	require.NotContains(t, out, "stopped after")
}

// runRecordDifferWithPK is like runRecordDifferStop but lets the caller
// supply pkColNames to test the positional-fallback note path. A nil
// pkColNames simulates a table with no usable integer primary key.
func runRecordDifferWithPK(t *testing.T, pkColNames []string,
	numLines, hunkMaxSize int, equal []bool,
) string {
	t.Helper()
	return runRecordDifferSorted(t, pkColNames, false, numLines, hunkMaxSize, equal)
}

// runRecordDifferSorted is like runRecordDifferWithPK, and also sets
// recordDiffer.sorted.
func runRecordDifferSorted(t *testing.T, pkColNames []string, sorted bool,
	numLines, hunkMaxSize int, equal []bool,
) string {
	t.Helper()

	pairs := make([]record.Pair, len(equal))
	for i, eq := range equal {
		if eq {
			rec := record.Record{fmt.Sprintf("r%d", i)}
			pairs[i] = record.NewPair(i, rec, rec)
			continue
		}
		pairs[i] = record.NewPair(i, record.Record{fmt.Sprintf("a%d", i)}, record.Record{fmt.Sprintf("b%d", i)})
	}
	return runRecordDifferPairs(t, pkColNames, sorted, numLines, hunkMaxSize, pairs)
}

// runRecordDifferPairs is like runRecordDifferSorted, but takes the record
// pairs themselves.
func runRecordDifferPairs(t *testing.T, pkColNames []string, sorted bool,
	numLines, hunkMaxSize int, pairs []record.Pair,
) string {
	t.Helper()

	fake := &fakeHunkWriter{}
	rd := &recordDiffer{
		cfg: &Config{
			Lines:            numLines,
			HunkMaxSize:      hunkMaxSize,
			RecordHunkWriter: fake,
		},
		pkColNames: pkColNames,
		sorted:     sorted,
		recMetaFn:  func() (rm1, rm2 record.Meta) { return nil, nil },
	}

	doc := diffdoc.NewHunkDoc(
		diffdoc.Titlef(nil, "test diff"),
		diffdoc.Headerf(nil, "left", "right"),
	)

	ch := make(chan record.Pair, len(pairs))
	for _, rp := range pairs {
		ch <- rp
	}
	close(ch)

	dbCtx := context.Background()
	rd.execAndSeal(context.Background(), dbCtx, ch, doc)

	out, err := io.ReadAll(doc)
	require.NoError(t, err)
	return string(out)
}

// TestPositionalFallbackNote verifies that execAndSeal appends the fallback note
// exactly when pkColNames is nil AND the tables actually differ, and both have
// rows (see TestPositionalFallbackNote_OneSided).
func TestPositionalFallbackNote(t *testing.T) {
	const noteText = "no usable primary key"
	const notePosition = "by position"

	// No PK, tables differ: note must be present.
	out := runRecordDifferWithPK(t, nil, 1, 5000, makeAllDiff(3))
	require.Contains(t, out, noteText, "note must appear when no PK and tables differ")
	require.Contains(t, out, notePosition, "note must mention positional alignment")

	// No PK, tables identical: no hunks -> note must NOT be present.
	out = runRecordDifferWithPK(t, nil, 1, 5000, []bool{true, true, true})
	require.NotContains(t, out, noteText, "note must not appear when tables are identical")

	// Has eligible PK, tables differ: note must NOT be present.
	out = runRecordDifferWithPK(t, []string{"id"}, 1, 5000, makeAllDiff(3))
	require.NotContains(t, out, noteText, "note must not appear when an eligible PK exists")
}

// TestPositionalFallbackNote_Sorted verifies that the positional note doesn't
// mention the same rows in a different order when both tables were read
// sorted, because those rows line up.
func TestPositionalFallbackNote_Sorted(t *testing.T) {
	out := runRecordDifferSorted(t, nil, false, 1, 5000, makeAllDiff(3))
	require.Contains(t, out, strings.TrimSuffix(positionalNote, "\n"))

	out = runRecordDifferSorted(t, nil, true, 1, 5000, makeAllDiff(3))
	require.Contains(t, out, strings.TrimSuffix(positionalNoteSorted, "\n"))
	require.NotContains(t, out, "different order")
}

// TestPositionalFallbackNote_OneSided verifies that the positional note is
// omitted when one side has no rows: every row is one-sided, so nothing can
// be out of step (sq#1598).
func TestPositionalFallbackNote_OneSided(t *testing.T) {
	const noteText = "no usable primary key"
	recs := []record.Record{{"a"}, {"b"}, {"c"}}

	var leftOnly, rightOnly, shorter []record.Pair
	for i, rec := range recs {
		leftOnly = append(leftOnly, record.NewPair(i, rec, nil))
		rightOnly = append(rightOnly, record.NewPair(i, nil, rec))
		if i == 0 {
			shorter = append(shorter, record.NewPair(i, rec, rec))
		} else {
			shorter = append(shorter, record.NewPair(i, rec, nil))
		}
	}

	// The left side's row comes after a differing pair, while exec gathers
	// the pairs that follow it into the hunk.
	late := []record.Pair{
		record.NewPair(0, recs[0], nil),
		record.NewPair(1, nil, recs[1]),
	}

	for _, sorted := range []bool{false, true} {
		out := runRecordDifferPairs(t, nil, sorted, 1, 5000, late)
		require.Contains(t, out, noteText)

		out = runRecordDifferPairs(t, nil, sorted, 1, 5000, leftOnly)
		require.Contains(t, out, "@@", "the rows must differ")
		require.NotContains(t, out, noteText)

		out = runRecordDifferPairs(t, nil, sorted, 1, 5000, rightOnly)
		require.Contains(t, out, "@@", "the rows must differ")
		require.NotContains(t, out, noteText)

		// Both sides have rows, so the note is there.
		out = runRecordDifferPairs(t, nil, sorted, 1, 5000, shorter)
		require.Contains(t, out, noteText)
	}
}

// TestRowProbe verifies that rowProbe reports whether its query sent a
// record, including when the query sends more records than the probe's
// buffer holds, and when it never opens the probe, as for a table that
// doesn't exist; and that one record is enough for it to stop the query,
// with errz.ErrStop, and that it stops the query only then (sq#1598).
func TestRowProbe(t *testing.T) {
	rm := record.Meta{newFieldMeta("id"), newFieldMeta("v")}

	testCases := []struct {
		name    string
		records int
		open    bool
		want    bool
	}{
		{name: "not_opened", open: false, want: false},
		{name: "no_rows", open: true, records: 0, want: false},
		{name: "one_row", open: true, records: 1, want: true},
		{name: "many_rows", open: true, records: 5, want: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithCancelCause(context.Background())
			defer stop(nil)
			p := newRowProbe(stop)
			if tc.open {
				recCh, _, err := p.Open(ctx, nil, rm)
				require.NoError(t, err)
				require.Equal(t, rm, p.recMeta)
				for i := range tc.records {
					recCh <- record.Record{int64(i), "a"}
					if i == 0 {
						// The probe stops the query once it gets the first
						// record, not when the query returns.
						select {
						case <-ctx.Done():
						case <-time.After(10 * time.Second):
							t.Fatal("probe didn't stop the query at the first record")
						}
					}
				}
				close(recCh)
			}
			require.Equal(t, tc.want, p.hasRow())
			if tc.want {
				require.ErrorIs(t, context.Cause(ctx), errz.ErrStop)
			} else {
				require.NoError(t, ctx.Err())
			}
		})
	}
}

// TestCollateByKey_MissingSide verifies that collateByKey treats a side whose
// table doesn't exist as empty, instead of blocking. On the key-aware path this
// arises when a table is dropped between the metadata fetch (which found the
// primary key on both sides) and the query: the query goroutine then calls
// signalNotExist, and Open is never invoked for that side.
func TestCollateByKey_MissingSide(t *testing.T) {
	rm := record.Meta{newFieldMeta("id"), newFieldMeta("v")}

	rs1, rs2 := newDBResults(4, nil), newDBResults(4, nil)

	// Left: two rows, delivered via the usual Open path.
	recCh, _, err := rs1.Open(context.Background(), nil, rm)
	require.NoError(t, err)
	recCh <- record.Record{int64(1), "a"}
	recCh <- record.Record{int64(2), "b"}
	close(recCh)
	rs1.finish(nil)

	// Right: the table doesn't exist.
	rs2.signalNotExist()
	rs2.finish(nil)

	recPairsCh := make(chan record.Pair, 8)
	kc := collation{
		rs1:        rs1,
		rs2:        rs2,
		pkColNames: []string{"id"},
		recPairsCh: recPairsCh,
		cfg:        &Config{Lines: 3},
		incr:       func(int64) {},
		dbCancel:   func(error) {},
		cancelFn:   func(error) {},
	}

	done := make(chan error, 1)
	go func() { done <- collateByKey(context.Background(), kc) }()
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("collateByKey blocked on the missing side")
	}
	require.NoError(t, err)

	var got []record.Pair
	for rp := range recPairsCh {
		got = append(got, rp)
	}
	require.Len(t, got, 2)
	for _, rp := range got {
		require.NotNil(t, rp.Rec1())
		require.Nil(t, rp.Rec2(), "every left row is removed: the right table is empty")
	}
}

// TestStopTracker pins the --stop bookkeeping shared by both collation paths.
// In each input, 'D' is a differing pair and 'E' an equal pair. wantEmit lists
// the indexes of the emitted pairs, and wantStopAt is the index of the pair at
// which the collation stops reading (-1 if it reads to the end), with action
// wantStop: stopTruncated for a difference beyond the limit, stopUnchecked when
// the look-ahead reaches its cap. lookahead is the cap; 0 means the default.
func TestStopTracker(t *testing.T) {
	testCases := []struct {
		name        string
		in          string
		wantEmit    []int
		stop, lines int
		lookahead   int
		wantStopAt  int
		wantStop    stopAction
	}{
		{name: "no_limit", stop: 0, lines: 1, in: "DDDD", wantEmit: []int{0, 1, 2, 3}, wantStopAt: -1},
		{
			name: "adjacent_2", stop: 1, lines: 1, in: "EDDEE",
			wantEmit: []int{0, 1}, wantStopAt: 2, wantStop: stopTruncated,
		},
		{
			name: "adjacent_3", stop: 1, lines: 1, in: "EDDDE",
			wantEmit: []int{0, 1}, wantStopAt: 2, wantStop: stopTruncated,
		},
		{
			name: "diff_in_context", stop: 1, lines: 2, in: "DEDE",
			wantEmit: []int{0, 1}, wantStopAt: 2, wantStop: stopTruncated,
		},
		{
			name: "diff_after_context", stop: 1, lines: 1, in: "DEEED",
			wantEmit: []int{0, 1}, wantStopAt: 4, wantStop: stopTruncated,
		},
		{name: "exact", stop: 1, lines: 1, in: "DEEE", wantEmit: []int{0, 1}, wantStopAt: -1},
		{name: "exact_short_tail", stop: 1, lines: 3, in: "DE", wantEmit: []int{0, 1}, wantStopAt: -1},
		{
			name: "zero_context", stop: 2, lines: 0, in: "DDED",
			wantEmit: []int{0, 1}, wantStopAt: 3, wantStop: stopTruncated,
		},
		{
			name: "stop_2", stop: 2, lines: 2, in: "DEDEEED",
			wantEmit: []int{0, 1, 2, 3, 4}, wantStopAt: 6, wantStop: stopTruncated,
		},
		// The look-ahead reads at most lookahead pairs after the context.
		{
			name: "cap_reached", stop: 1, lines: 1, lookahead: 3, in: "DEEEEED",
			wantEmit: []int{0, 1}, wantStopAt: 4, wantStop: stopUnchecked,
		},
		{
			name: "diff_within_cap", stop: 1, lines: 1, lookahead: 3, in: "DEEED",
			wantEmit: []int{0, 1}, wantStopAt: 4, wantStop: stopTruncated,
		},
		{name: "eof_within_cap", stop: 1, lines: 1, lookahead: 3, in: "DEEE", wantEmit: []int{0, 1}, wantStopAt: -1},
		{
			name: "cap_zero_context", stop: 1, lines: 0, lookahead: 2, in: "DEEE",
			wantEmit: []int{0}, wantStopAt: 2, wantStop: stopUnchecked,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newStopTracker(&Config{StopAfter: tc.stop, Lines: tc.lines})
			require.Equal(t, stopLookaheadRows, st.lookaheadMax)
			if tc.lookahead > 0 {
				st.lookaheadMax = tc.lookahead
			}
			gotEmit := []int{}
			gotStopAt := -1
			var gotStop stopAction
		LOOP:
			for i, c := range tc.in {
				rec := record.Record{int64(i)}
				rp := record.NewPair(i, rec, rec)
				if c == 'D' {
					rp = record.NewPair(i, rec, record.Record{int64(-i - 1)})
				}
				switch action := st.next(rp); action {
				case stopEmit:
					gotEmit = append(gotEmit, i)
				case stopSkip:
				case stopTruncated, stopUnchecked:
					gotStopAt, gotStop = i, action
					break LOOP
				}
			}
			require.Equal(t, tc.wantEmit, gotEmit)
			require.Equal(t, tc.wantStopAt, gotStopAt)
			if tc.wantStopAt >= 0 {
				require.Equal(t, tc.wantStop, gotStop)
			}
		})
	}
}

// TestCollate_StopWithContext runs both collation paths over adjacent changed
// rows with a nonzero context, which is where an earlier version emitted the
// next difference as if it were context. With --stop 1 and -U1, the output
// must hold the first difference and at most one context row, and the stop
// must be signaled exactly when a further difference exists.
func TestCollate_StopWithContext(t *testing.T) {
	// row returns a two-column record: an int64 id and a value.
	row := func(id int64, v string) record.Record { return record.Record{id, v} }
	left := []record.Record{row(1, "a"), row(2, "b"), row(3, "c"), row(4, "d"), row(5, "e"), row(6, "f")}

	testCases := []struct {
		name       string
		right      []record.Record
		wantRows   []int64 // ids of the emitted pairs
		wantStop   bool
		wantDiffAt int // index in wantRows of the single emitted difference
	}{
		{
			name: "two_adjacent",
			right: []record.Record{
				row(1, "a"), row(2, "B"), row(3, "C"), row(4, "d"), row(5, "e"), row(6, "f"),
			},
			wantRows: []int64{1, 2}, wantStop: true, wantDiffAt: 1,
		},
		{
			name: "three_adjacent",
			right: []record.Record{
				row(1, "a"), row(2, "B"), row(3, "C"), row(4, "D"), row(5, "e"), row(6, "f"),
			},
			wantRows: []int64{1, 2}, wantStop: true, wantDiffAt: 1,
		},
		{
			name: "one_change",
			right: []record.Record{
				row(1, "a"), row(2, "B"), row(3, "c"), row(4, "d"), row(5, "e"), row(6, "f"),
			},
			wantRows: []int64{1, 2, 3}, wantStop: false, wantDiffAt: 1,
		},
	}

	rm := record.Meta{newFieldMeta("id"), newFieldMeta("v")}
	newResults := func(recs []record.Record) *dbResults {
		rs := newDBResults(len(recs), nil)
		recCh, _, err := rs.Open(context.Background(), nil, rm)
		require.NoError(t, err)
		for _, r := range recs {
			recCh <- r
		}
		close(recCh)
		rs.finish(nil)
		return rs
	}

	for _, tc := range testCases {
		for _, keyed := range []bool{false, true} {
			name := tc.name + "/positional"
			if keyed {
				name = tc.name + "/key"
			}
			t.Run(name, func(t *testing.T) {
				cfg := &Config{StopAfter: 1, Lines: 1}
				rs1, rs2 := newResults(left), newResults(tc.right)
				recPairsCh := make(chan record.Pair, len(left)+len(tc.right)+2)
				var stopped bool
				dbCancel := func(cause error) {
					require.ErrorIs(t, cause, errz.ErrStop)
					stopped = true
				}

				c := collation{
					rs1: rs1, rs2: rs2, recPairsCh: recPairsCh,
					cfg: cfg, incr: func(int64) {}, dbCancel: dbCancel, cancelFn: func(error) {},
				}
				if keyed {
					c.pkColNames = []string{"id"}
					require.NoError(t, collateByKey(context.Background(), c))
				} else {
					collatePositional(context.Background(), c)
				}

				var gotRows []int64
				var diffs []int
				for rp := range recPairsCh {
					if !rp.Equal() {
						diffs = append(diffs, len(gotRows))
					}
					gotRows = append(gotRows, rp.Rec1()[0].(int64))
				}
				require.Equal(t, tc.wantRows, gotRows)
				require.Equal(t, []int{tc.wantDiffAt}, diffs, "exactly one difference is emitted")
				require.Equal(t, tc.wantStop, stopped)
			})
		}
	}
}

func TestStopTrailerText(t *testing.T) {
	require.Equal(t, "… (stopped after 1 difference; more exist)\n", stopTrailer(1, false))
	require.Equal(t, "… (stopped after 3 differences; more exist)\n", stopTrailer(3, false))
	require.Equal(t, "… (stopped after 1 difference; remaining rows not compared)\n", stopTrailer(1, true))
	require.Equal(t, "… (stopped after 3 differences; remaining rows not compared)\n", stopTrailer(3, true))
}

// TestStopTrailer_Unchecked verifies that execAndSeal picks the "not
// compared" trailer when the collation stopped because its look-ahead reached
// the cap (dbCtx cancelled with errStopUnchecked), and that errStopUnchecked
// still counts as an explicit stop.
func TestStopTrailer_Unchecked(t *testing.T) {
	require.ErrorIs(t, errStopUnchecked, errz.ErrStop)

	fake := &fakeHunkWriter{}
	rd := &recordDiffer{
		cfg:       &Config{Lines: 0, HunkMaxSize: 5000, StopAfter: 2, RecordHunkWriter: fake},
		recMetaFn: func() (rm1, rm2 record.Meta) { return nil, nil },
	}
	doc := diffdoc.NewHunkDoc(diffdoc.Titlef(nil, "test diff"), diffdoc.Headerf(nil, "left", "right"))
	ch := make(chan record.Pair, 3)
	ch <- record.NewPair(0, record.Record{"a"}, record.Record{"b"})
	ch <- record.NewPair(1, record.Record{"c"}, record.Record{"d"})
	close(ch)

	dbCtx, dbCancel := context.WithCancelCause(context.Background())
	dbCancel(errStopUnchecked)
	rd.execAndSeal(context.Background(), dbCtx, ch, doc)

	out, err := io.ReadAll(doc)
	require.NoError(t, err)
	require.Contains(t, string(out), "stopped after 2 differences; remaining rows not compared")
	require.NotContains(t, string(out), "more exist")
}

// TestExecAndSeal_NotExistBothSides verifies that execAndSeal seals an error,
// rather than an empty diff, when the table doesn't exist on either side. With
// both sides treated as empty, nothing was compared, so the diff must not pass
// as finding no differences. One missing side is not an error: that table is
// diffed as all added or all removed. See #1498.
func TestExecAndSeal_NotExistBothSides(t *testing.T) {
	testCases := []struct {
		name                 string
		notExist1, notExist2 bool
		wantErr              bool
	}{
		{name: "both_exist"},
		{name: "left_missing", notExist1: true},
		{name: "right_missing", notExist2: true},
		{name: "both_missing", notExist1: true, notExist2: true, wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rd := &recordDiffer{
				cfg: &Config{
					Lines:            3,
					HunkMaxSize:      5000,
					RecordHunkWriter: &fakeHunkWriter{},
				},
				td1:       source.Table{Handle: "@left", Name: "tbl"},
				td2:       source.Table{Handle: "@right", Name: "tbl"},
				recMetaFn: func() (rm1, rm2 record.Meta) { return nil, nil },
				notExistFn: func() (notExist1, notExist2 bool) {
					return tc.notExist1, tc.notExist2
				},
			}

			doc := diffdoc.NewHunkDoc(
				diffdoc.Titlef(nil, "test diff"),
				diffdoc.Headerf(nil, "left", "right"),
			)

			ch := make(chan record.Pair)
			close(ch)
			rd.execAndSeal(context.Background(), context.Background(), ch, doc)

			_, err := io.ReadAll(doc)
			if !tc.wantErr {
				require.NoError(t, err)
				require.NoError(t, doc.Err())
				return
			}

			require.Error(t, doc.Err())
			require.Contains(t, doc.Err().Error(), "@left.tbl")
			require.Contains(t, doc.Err().Error(), "@right.tbl")
		})
	}
}

// TestNotExistNamesTable verifies that a not-found error is taken to be about
// the queried table only if its name matches the table's name exactly. See
// #1568.
func TestNotExistNamesTable(t *testing.T) {
	td := source.Table{Handle: "@h", Name: "t"}
	newNFE := func(name string) *driver.NotExistError {
		nfe, ok := errz.As[*driver.NotExistError](driver.NewNotExistError(errz.New("not found"), name))
		require.True(t, ok)
		return nfe
	}

	require.False(t, notExistNamesTable(nil, td))
	require.False(t, notExistNamesTable(newNFE(""), td))
	require.False(t, notExistNamesTable(newNFE("other"), td))
	require.False(t, notExistNamesTable(newNFE("T"), td), "case differs")
	require.True(t, notExistNamesTable(newNFE("t"), td))
}

// TestDBResultsNext verifies that dbResults.next returns every record the
// query sent before it reports the query's error, and treats a closed record
// channel as the end of the data only if the query succeeded. It also verifies
// that waitOpen, and next, report the error of a query that failed before it
// invoked Open, as a diff's query does if its first row fails to scan, and
// report that a query that returned without error, but without invoking Open,
// returned no results. When a query that invoked Open has returned, the
// channels of next and waitOpen are ready together, so each case is repeated.
// See #1602.
func TestDBResultsNext(t *testing.T) {
	rm := record.Meta{newFieldMeta("id")}
	errQuery := errz.New("query failed")

	testCases := []struct {
		name     string
		recs     []record.Record
		queryErr error
		noOpen   bool // The query returned without invoking Open.
	}{
		{name: "success", recs: []record.Record{{int64(1)}, {int64(2)}}},
		{name: "success_empty"},
		{name: "fails_after_records", recs: []record.Record{{int64(1)}, {int64(2)}}, queryErr: errQuery},
		{name: "fails_before_records", queryErr: errQuery},
		{name: "fails_before_open", queryErr: errQuery, noOpen: true},
		{name: "no_open", noOpen: true},
	}

	// requireErr requires that err is what waitOpen or next returns at the
	// end of tc's query.
	requireErr := func(t *testing.T, err, queryErr error, noOpen bool) {
		t.Helper()
		switch {
		case queryErr != nil:
			require.ErrorIs(t, err, queryErr)
		case noOpen:
			require.ErrorContains(t, err, "returned no results")
		default:
			require.NoError(t, err)
		}
	}

	// lastNext calls rs.next, which must return at the end of the query. If
	// it blocks, the test fails rather than hangs.
	lastNext := func(t *testing.T, rs *dbResults) (record.Record, error) {
		t.Helper()
		type result struct {
			rec record.Record
			err error
		}
		resultCh := make(chan result, 1)
		go func() {
			rec, err := rs.next(context.Background(), nil)
			resultCh <- result{rec, err}
		}()
		select {
		case r := <-resultCh:
			return r.rec, r.err
		case <-time.After(10 * time.Second):
			t.Fatal("next didn't return at the end of the query")
			return nil, nil
		}
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for range 100 {
				rs := newDBResults(len(tc.recs), nil)
				if !tc.noOpen {
					recCh, _, err := rs.Open(context.Background(), nil, rm)
					require.NoError(t, err)
					for _, r := range tc.recs {
						recCh <- r
					}
					close(recCh)
				}
				rs.finish(tc.queryErr)

				// The deadline makes a waitOpen that misses the query's return
				// fail the test, rather than hang it.
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err := rs.waitOpen(ctx, nil)
				cancel()
				if tc.noOpen {
					requireErr(t, err, tc.queryErr, true)
				} else {
					require.NoError(t, err)
				}

				for _, want := range tc.recs {
					got, err := rs.next(context.Background(), nil)
					require.NoError(t, err)
					require.Equal(t, want, got)
				}
				got, err := lastNext(t, rs)
				require.Nil(t, got)
				requireErr(t, err, tc.queryErr, tc.noOpen)
			}
		})
	}

	// The query engine closes recCh before the query returns. Until it has,
	// the closed recCh isn't the end of the data, so next waits, here until
	// ctx is done. The test runs in a synctest bubble, so the deadline passes
	// only once next is blocked.
	t.Run("closed_before_return", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rs := newDBResults(1, nil)
			recCh, _, err := rs.Open(context.Background(), nil, rm)
			require.NoError(t, err)
			close(recCh)

			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			got, err := rs.next(ctx, nil)
			require.Nil(t, got)
			require.ErrorIs(t, err, context.DeadlineExceeded)

			rs.finish(errQuery)
			_, err = rs.next(context.Background(), nil)
			require.ErrorIs(t, err, errQuery)
		})
	})
}

// TestStopTrackerMinPairsToStop pins the fewest pairs after which a
// collation could stop, which the peer watch relies on.
func TestStopTrackerMinPairsToStop(t *testing.T) {
	st := newStopTracker(&Config{StopAfter: 0})
	require.Equal(t, math.MaxInt, st.minPairsToStop())

	// The largest limit mustn't overflow.
	st = newStopTracker(&Config{StopAfter: math.MaxInt})
	require.Equal(t, math.MaxInt, st.minPairsToStop())

	st = newStopTracker(&Config{StopAfter: 3, Lines: 1})
	differ := record.NewPair(0, record.Record{int64(1)}, record.Record{int64(2)})
	same := record.NewPair(0, record.Record{int64(1)}, record.Record{int64(1)})
	require.Equal(t, 4, st.minPairsToStop())
	st.next(same)
	require.Equal(t, 4, st.minPairsToStop())
	st.next(differ)
	require.Equal(t, 3, st.minPairsToStop())
	st.next(differ)
	st.next(differ) // Reaches the limit.
	require.Equal(t, 1, st.minPairsToStop())
	require.Equal(t, stopEmit, st.next(same)) // Trailing context.
	require.Equal(t, 1, st.minPairsToStop())
	require.Equal(t, stopTruncated, st.next(differ))
}

// TestDBResultsPeer verifies that while next, waitOpen or wait waits for one
// side, it returns the other side's query error if needs reports that the
// collation is certain to read it, and otherwise keeps waiting. needs gets
// the number of the other side's records that the collation hasn't read. A
// peer whose query succeeded isn't checked. See #1602.
func TestDBResultsPeer(t *testing.T) {
	rm := record.Meta{newFieldMeta("id")}
	errPeer := errz.New("peer query failed")

	for _, state := range []string{"waitOpen", "next", "wait"} {
		for _, tc := range []struct {
			name     string
			peerErr  error
			needs    bool
			wantPeer bool
		}{
			{name: "needed", peerErr: errPeer, needs: true, wantPeer: true},
			{name: "not_needed", peerErr: errPeer},
			{name: "peer_succeeded", needs: true},
		} {
			t.Run(state+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					rs, peer := newDBResults(1, nil), newDBResults(2, nil)
					pairResults(rs, peer)

					// The peer sent two records, which the collation hasn't read.
					recCh, _, err := peer.Open(context.Background(), nil, rm)
					require.NoError(t, err)
					recCh <- record.Record{int64(1)}
					recCh <- record.Record{int64(2)}
					close(recCh)
					peer.finish(tc.peerErr)

					// rs's query never sends a record or returns. In the wait
					// state, its record channel is closed, as the query engine
					// closes it before the query returns.
					if state != "waitOpen" {
						recCh, _, err = rs.Open(context.Background(), nil, rm)
						require.NoError(t, err)
						if state == "wait" {
							close(recCh)
						}
					}

					gotUnread := -1
					needs := func(unread int) bool {
						gotUnread = unread
						return tc.needs
					}

					// In the synctest bubble, the deadline passes only once the
					// call is blocked, so a case that expects waiting ends there,
					// and one that expects the peer's error can't race it.
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					switch state {
					case "waitOpen":
						err = rs.waitOpen(ctx, needs)
					case "next":
						_, err = rs.next(ctx, needs)
					default:
						// Call wait directly: next would sometimes take the ready
						// peer case before it got to wait.
						err = rs.wait(ctx, needs, rs.peerDone(needs))
					}

					if tc.wantPeer {
						require.ErrorIs(t, err, errPeer)
					} else {
						require.ErrorIs(t, err, context.DeadlineExceeded)
					}
					if tc.peerErr == nil {
						require.Equal(t, -1, gotUnread, "needs must not be called for a peer that succeeded")
						return
					}
					require.Equal(t, 2, gotUnread)
				})
			})
		}
	}
}

// TestDBResultsNextHandsWatchToWait verifies that when next finds its record
// channel closed, the wait for the query to return still watches the peer.
// The peer fails only once next is blocked, which synctest.Wait establishes,
// so that next sees the closed channel first. If the peer failed first, next
// would return its error without waiting, and the test would pass without
// checking the hand-off.
func TestDBResultsNextHandsWatchToWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rm := record.Meta{newFieldMeta("id")}
		errPeer := errz.New("peer query failed")

		rs, peer := newDBResults(1, nil), newDBResults(1, nil)
		pairResults(rs, peer)
		recCh, _, err := rs.Open(context.Background(), nil, rm)
		require.NoError(t, err)
		close(recCh) // rs's query never returns.
		_, _, err = peer.Open(context.Background(), nil, rm)
		require.NoError(t, err)

		errCh := make(chan error, 1)
		go func() {
			_, err := rs.next(context.Background(), func(int) bool { return true })
			errCh <- err
		}()
		// If next doesn't return, end rs's query, so that the goroutine
		// exits and the test fails, rather than synctest reporting a deadlock
		// that aborts the test binary.
		defer rs.finish(nil)

		synctest.Wait() // next is blocked waiting for rs's query to return.
		close(peer.recCh)
		peer.finish(errPeer)
		synctest.Wait()
		select {
		case err := <-errCh:
			require.ErrorIs(t, err, errPeer)
		default:
			t.Fatal("next didn't return the peer's error")
		}
	})
}

// fakeQuery feeds a dbResults as the query engine does, under the test's
// control.
type fakeQuery struct {
	rs    *dbResults
	recCh chan<- record.Record
}

// newFakeQuery returns a fakeQuery whose results are open, and that has sent
// a record for each of ids.
func newFakeQuery(t *testing.T, ids ...int64) *fakeQuery {
	t.Helper()
	q := &fakeQuery{rs: newDBResults(len(ids)+8, nil)}
	var err error
	q.recCh, _, err = q.rs.Open(context.Background(), nil, record.Meta{newFieldMeta("id")})
	require.NoError(t, err)
	q.send(ids...)
	return q
}

func (q *fakeQuery) send(ids ...int64) {
	for _, id := range ids {
		q.recCh <- record.Record{id}
	}
}

func (q *fakeQuery) fail(err error) {
	close(q.recCh)
	q.rs.finish(err)
}

// end ends q's query without error, as a stalled query that finally
// returns would. If q never invoked Open, the collation then reports that
// the query returned no results.
func (q *fakeQuery) end() {
	if q.recCh != nil {
		close(q.recCh)
	}
	q.rs.finish(nil)
}

// TestCollate_PeerError verifies both collations against queries whose state
// the test controls. One query fails, by default the right one, while the
// other stalls. If the collation is certain to read the failed query's error,
// given how far it has got, it must report the error without waiting for the
// stalled query. If it isn't, it must wait: here the stalled query's next
// records make the collation stop, before it reads the error. Each case runs
// in a synctest bubble, so a check that the collation is still waiting is
// exact, not a timeout. See #1602.
func TestCollate_PeerError(t *testing.T) {
	errQuery := errz.New("query failed")

	testCases := []struct {
		name      string
		keyed     bool
		failLeft  bool // The left query fails, and the right one stalls.
		stopAfter int
		left      []int64 // Sent before the left query stalls or fails.
		right     []int64 // Sent before the right query stalls or fails.
		release   []int64 // If the error isn't certain: sent by the stalled query afterward.
		wantErr   bool

		// stalledUnopened is true if the stalled query never invokes Open.
		stalledUnopened bool
	}{
		{
			// The rows match, and the collation reads the right side's
			// error right after the left side's third row.
			name: "positional/after_matching_rows", stopAfter: 1,
			left: []int64{1, 2}, right: []int64{1, 2}, wantErr: true,
		},
		{
			// Five matching rows. The earliest stop is at the ninth pair,
			// so the error after the seventh right row is certain.
			name: "positional/unread_within_stop", stopAfter: 3,
			left: []int64{1, 2, 3, 4, 5}, right: []int64{1, 2, 3, 4, 5, 6, 7}, wantErr: true,
		},
		{
			// While the collation waits for left row 2, right row 2 is unread.
			// The earliest stop is at the second pair from now, after the
			// collation reads right row 2, so the error after it is certain.
			name: "positional/unread_at_bound", stopAfter: 1,
			left: []int64{1}, right: []int64{1, 2}, wantErr: true,
		},
		{
			// The first pair reaches the limit, so a difference at the second
			// pair stops the collation before it reads the error.
			name: "positional/unread_beyond_stop", stopAfter: 1,
			left: []int64{1}, right: []int64{9, 8}, release: []int64{2},
		},
		{
			// While the collation waits for right row 2, left row 3 is unread.
			// The earliest stop is at the second pair from now, so the error
			// after it isn't certain.
			name: "positional/left_unread_beyond_stop", failLeft: true, stopAfter: 1,
			left: []int64{1, 2, 3}, right: []int64{1}, release: []int64{8, 9},
		},
		{
			// While the collation waits for right row 2, left row 3 is unread.
			// With --stop 2, the earliest stop is at pair 4, if pairs 2 to 4
			// all differ, and the collation reads the left side's error for
			// pair 4 before it can stop there, so the error is certain.
			name: "positional/left_unread_within_stop", failLeft: true, stopAfter: 2,
			left: []int64{1, 2, 3}, right: []int64{1}, wantErr: true,
		},
		{
			// While the collation waits for right row 2, no left row is
			// unread, so the error is read at the next pair, before any stop.
			name: "positional/left_after_matching_rows", failLeft: true, stopAfter: 1,
			left: []int64{1, 2}, right: []int64{1}, wantErr: true,
		},
		{
			name: "keyed/after_matching_rows", keyed: true, stopAfter: 1,
			left: []int64{1, 2}, right: []int64{1, 2}, wantErr: true,
		},
		{
			// Left row 1 is removed, which reaches the limit, while the merge
			// holds right row 5. Left row 2 is removed too, which stops the
			// collation before it reads the right side again.
			name: "keyed/other_side_held", keyed: true, stopAfter: 1,
			left: []int64{1}, right: []int64{5}, release: []int64{2},
		},
		{
			// The merge pairs left row 1 with nothing, and right row 2 with
			// nothing, which reaches the limit, while it holds left row 5. So
			// it reads the right side, not the left, before its next pair, and
			// right row 3 stops it before it reads the left side's error.
			name: "keyed/left_held", keyed: true, failLeft: true, stopAfter: 2,
			left: []int64{1, 5}, right: []int64{2}, release: []int64{3},
		},
		{
			// The merge waits for the left side to open, and reads the right
			// side before it pairs a record.
			name: "keyed/left_not_opened", keyed: true, stopAfter: 1,
			stalledUnopened: true, wantErr: true,
		},
		{
			name: "keyed/right_not_opened", keyed: true, failLeft: true, stopAfter: 1,
			stalledUnopened: true, wantErr: true,
		},
		{
			// The merge waits for left row 1 and must read the right side
			// before it pairs a record, but right row 5 is unread, so the
			// error after it isn't certain. Left rows 1 and 2 are removed,
			// which stops the collation while it holds right row 5.
			name: "keyed/pending_one_unread", keyed: true, stopAfter: 1,
			right: []int64{5}, release: []int64{1, 2},
		},
		{
			// With --stop 0, the collation reads all the data, so the error is
			// certain, although right rows 2 and 3 are unread.
			name: "no_stop", keyed: true,
			left: []int64{1}, right: []int64{1, 2, 3}, wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				newQuery := func(ids []int64, stalled bool) *fakeQuery {
					if stalled && tc.stalledUnopened {
						return &fakeQuery{rs: newDBResults(1, nil)}
					}
					return newFakeQuery(t, ids...)
				}
				left, right := newQuery(tc.left, !tc.failLeft), newQuery(tc.right, tc.failLeft)
				pairResults(left.rs, right.rs)
				failed, stalled := right, left
				if tc.failLeft {
					failed, stalled = left, right
				}
				failed.fail(errQuery)

				canceled := make(chan error, 1)
				stopped := make(chan error, 1)
				c := collation{
					rs1: left.rs, rs2: right.rs, recPairsCh: make(chan record.Pair, 64),
					cfg: &Config{StopAfter: tc.stopAfter}, incr: func(int64) {},
					dbCancel: func(cause error) { stopped <- cause },
					cancelFn: func(cause error) { canceled <- cause },
				}
				if tc.keyed {
					c.pkColNames = []string{"id"}
				}

				ctx := context.Background()
				done := make(chan struct{})
				go func() {
					defer close(done)
					if tc.keyed {
						_ = collateByKey(ctx, c)
						return
					}
					collatePositional(ctx, c)
				}()
				// If a check fails while the collation waits for the stalled
				// query, end that query so that the collation returns, and the
				// test fails, rather than synctest reporting a deadlock that
				// aborts the test binary.
				defer func() {
					select {
					case <-done:
					default:
						stalled.end()
						<-done
					}
				}()

				// Wait until the collation is blocked, or has returned. The stalled
				// query hasn't sent its next record, so a collation that waits
				// for it is blocked now.
				synctest.Wait()

				if tc.wantErr {
					select {
					case err := <-canceled:
						require.ErrorIs(t, err, errQuery)
					default:
						t.Fatal("the collation waited for the stalled query")
					}
					<-done
					require.Empty(t, stopped)
					return
				}

				select {
				case err := <-canceled:
					t.Fatalf("the collation reported an error it might not need: %v", err)
				case <-done:
					t.Fatal("the collation returned before the stalled query's next record")
				default:
				}
				stalled.send(tc.release...)
				synctest.Wait()
				select {
				case cause := <-stopped:
					require.ErrorIs(t, cause, errz.ErrStop)
				default:
					t.Fatal("the collation didn't stop")
				}
				<-done
				require.Empty(t, canceled)
			})
		})
	}
}

// TestCollate_LookaheadCapQueryError verifies both collations where a query
// fails at the --stop look-ahead's cap. With --stop 1 and no context, the
// first pair differs, and the look-ahead then reads up to stopLookaheadRows
// matching pairs. If the failed read comes before the cap, the collation
// reads it, and must report the error. If it comes after, the collation stops
// at the cap without reading it.
//
// The right query fails after its last row, while the left query holds back
// its rows from the cap's row on, so the collation waits for the left side at
// the last pair it could need. With the two sides unpaired, the collation must
// wait, and then read the error itself or stop at the cap. With them paired,
// the peer watch must return the error while the collation waits if it's
// certain to be read, with no right row unread, and must not if a right row
// is unread, since the pair it makes reaches the cap. Each case runs in a
// synctest bubble, so the check that the collation waits is exact. See #1602.
func TestCollate_LookaheadCapQueryError(t *testing.T) {
	for _, keyed := range []bool{false, true} {
		for _, paired := range []bool{false, true} {
			for _, matching := range []int{stopLookaheadRows - 1, stopLookaheadRows} {
				name := fmt.Sprintf("positional/paired_%t/matching_%d", paired, matching)
				if keyed {
					name = fmt.Sprintf("keyed/paired_%t/matching_%d", paired, matching)
				}
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						testLookaheadCapQueryError(t, keyed, paired, matching)
					})
				})
			}
		}
	}
}

// testLookaheadCapQueryError runs one case of
// TestCollate_LookaheadCapQueryError, in a synctest bubble.
func testLookaheadCapQueryError(t *testing.T, keyed, paired bool, matching int) {
	t.Helper()
	errQuery := errz.New("query failed")

	// Positionally, the first pair is (100, 200). Keyed, left row 0 is
	// removed. Rows 1 to matching match, and then the left side has one more
	// row, while the right query fails. The left side holds back its rows
	// from row stopLookaheadRows on.
	left, right := []int64{100}, []int64{200}
	if keyed {
		left, right = []int64{0}, nil
	}
	var held []int64
	for id := int64(1); id <= int64(matching)+1; id++ {
		if id <= int64(matching) {
			right = append(right, id)
		}
		if id < stopLookaheadRows {
			left = append(left, id)
		} else {
			held = append(held, id)
		}
	}

	lq, rq := newFakeQuery(t, left...), newFakeQuery(t, right...)
	if paired {
		pairResults(lq.rs, rq.rs)
	}
	rq.fail(errQuery)

	// recPairsCh holds every pair the collation could emit, so that a
	// collation that emits look-ahead pairs fails the test rather than
	// blocking.
	recPairsCh := make(chan record.Pair, len(left)+len(held)+1)
	canceled := make(chan error, 1)
	stopped := make(chan error, 1)
	c := collation{
		rs1: lq.rs, rs2: rq.rs, recPairsCh: recPairsCh,
		cfg: &Config{StopAfter: 1}, incr: func(int64) {},
		dbCancel: func(cause error) { stopped <- cause },
		cancelFn: func(cause error) { canceled <- cause },
	}
	if keyed {
		c.pkColNames = []string{"id"}
	}

	ctx := context.Background()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if keyed {
			_ = collateByKey(ctx, c)
			return
		}
		collatePositional(ctx, c)
	}()
	// Send the held rows and end the left query, once. Deferred too, so that
	// if a check fails while the collation waits, it returns rather than
	// synctest reporting a deadlock that aborts the test binary.
	var released bool
	release := func() {
		if !released {
			released = true
			lq.send(held...)
			lq.end()
		}
	}
	defer func() {
		release()
		<-done
	}()

	// Wait until the collation is blocked, or has returned.
	synctest.Wait()
	if paired && matching < stopLookaheadRows {
		select {
		case err := <-canceled:
			require.ErrorIs(t, err, errQuery)
		default:
			t.Fatal("the collation waited for the left query")
		}
		<-done
	} else {
		select {
		case err := <-canceled:
			t.Fatalf("the collation reported an error it might not need: %v", err)
		case <-done:
			t.Fatal("the collation returned before the left query's held rows")
		default:
		}
		release()
		<-done
		if matching < stopLookaheadRows {
			require.Len(t, canceled, 1)
			require.ErrorIs(t, <-canceled, errQuery)
		}
	}

	// Only the first pair, the difference, is emitted.
	require.Len(t, recPairsCh, 1)
	require.False(t, (<-recPairsCh).Equal())
	if matching < stopLookaheadRows {
		require.Empty(t, stopped)
		return
	}
	require.Empty(t, canceled)
	require.Len(t, stopped, 1)
	require.ErrorIs(t, <-stopped, errStopUnchecked)
}

// TestCollate_CancelBeforeClose verifies that when a query fails, each
// collation sets the cause, via cancelFn, before it closes recPairsCh. The
// exec goroutine seals the diff when recPairsCh closes, with the cause of ctx
// at that moment, so a close that came first could seal the diff without the
// error. cancelFn blocks here, so the test can check that recPairsCh is still
// open while it runs. The test runs in a synctest bubble, so that check is
// exact. See #1602.
func TestCollate_CancelBeforeClose(t *testing.T) {
	errQuery := errz.New("query failed")

	for _, keyed := range []bool{false, true} {
		name := "positional"
		if keyed {
			name = "keyed"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The collation reads left row 1, and then the right query's
				// error, before it makes any pair.
				left, right := newFakeQuery(t, 1), newFakeQuery(t)
				right.fail(errQuery)

				recPairsCh := make(chan record.Pair, 1)
				canceled := make(chan error, 1)
				unblock := make(chan struct{})
				c := collation{
					rs1: left.rs, rs2: right.rs, recPairsCh: recPairsCh,
					cfg: &Config{StopAfter: 1}, incr: func(int64) {},
					dbCancel: func(error) {},
					cancelFn: func(cause error) {
						canceled <- cause
						<-unblock
					},
				}
				if keyed {
					c.pkColNames = []string{"id"}
				}

				ctx := context.Background()
				done := make(chan struct{})
				go func() {
					defer close(done)
					if keyed {
						_ = collateByKey(ctx, c)
						return
					}
					collatePositional(ctx, c)
				}()
				// If a check fails, let the collation return, so that synctest
				// doesn't report a deadlock that aborts the test binary.
				var unblocked bool
				release := func() {
					if !unblocked {
						unblocked = true
						close(unblock)
					}
				}
				defer func() {
					release()
					<-done
				}()

				// Wait until the collation is blocked in cancelFn.
				synctest.Wait()
				require.Len(t, canceled, 1, "the collation didn't set the cause")
				require.ErrorIs(t, <-canceled, errQuery)
				select {
				case _, ok := <-recPairsCh:
					require.True(t, ok, "recPairsCh closed before the cause was set")
					t.Fatal("the collation emitted a pair")
				default:
				}

				release()
				<-done
				select {
				case _, ok := <-recPairsCh:
					require.False(t, ok, "the collation emitted a pair")
				default:
					t.Fatal("recPairsCh must be closed once the collation returns")
				}
			})
		})
	}
}

// TestErrTableNoMeta_ListedOrUnknown preserves coverage of #1563 for drivers
// that still return no table metadata when a listed object's dependency is
// missing. SQLite now returns partial metadata for such views (#2482).
func TestErrTableNoMeta_ListedOrUnknown(t *testing.T) {
	ctx := context.Background()
	td := source.Table{Handle: "@src", Name: "broken"}
	nfe := &driver.NotExistError{Name: "gone"}
	require.ErrorContains(t, errTableNoMeta(ctx, td, nfe, listedPresent),
		"matches a table in source metadata")
	unknown := &sideListing{l: listingUnknown, err: errz.New("injected listing failure")}
	require.ErrorContains(t, errTableNoMeta(ctx, td, nfe, unknown), "injected listing failure")
	require.NoError(t, errTableNoMeta(ctx, td, nfe, listedAbsent))
	require.NoError(t, errTableNoMeta(ctx, td, &driver.NotExistError{Name: "broken"}, unknown))
}

func testDiffConfig(t *testing.T, srcs ...*source.Source) *Config {
	t.Helper()
	coll := &source.Collection{}
	for _, src := range srcs {
		require.NoError(t, coll.Add(src))
	}
	return &Config{Run: &run.Run{Config: &config.Config{Collection: coll}}}
}

func testSource(handle string, typ drivertype.Type) *source.Source {
	loc := "postgres://u:p@localhost/db"
	if typ == drivertype.SQLite {
		loc = "sqlite3:///tmp/x.db"
	}
	return &source.Source{Handle: handle, Location: location.Parse(typ, loc)}
}

// TestSerializeSameSourceKeylessPostgres verifies that only a keyless Postgres
// diff of two tables on the same handle is serialized. Diffs with TxStmts
// empty (a usable primary key) and diffs of two handles stay concurrent.
func TestSerializeSameSourceKeylessPostgres(t *testing.T) {
	tx := []string{"SELECT 1"}
	pg := testDiffConfig(t, testSource("@pg", drivertype.Pg), testSource("@pg2", drivertype.Pg))
	sl3 := testDiffConfig(t, testSource("@sl3", drivertype.SQLite))

	td := func(handle string) source.Table { return source.Table{Handle: handle, Name: "t"} }

	require.True(t, pg.serializeSameSourceKeylessPostgres(td("@pg"), td("@pg"), tx, tx))
	require.False(t, pg.serializeSameSourceKeylessPostgres(td("@pg"), td("@pg"), nil, nil),
		"a keyed read has empty TxStmts and stays concurrent")
	require.False(t, pg.serializeSameSourceKeylessPostgres(td("@pg"), td("@pg2"), tx, tx),
		"two handles stay concurrent")
	require.False(t, sl3.serializeSameSourceKeylessPostgres(td("@sl3"), td("@sl3"), tx, tx),
		"a non-Postgres source stays concurrent")
}

func fillRecBuffer(t *testing.T, buf *recBuffer, n int) {
	t.Helper()
	recCh, _, err := buf.Open(context.Background(), nil, record.Meta{newFieldMeta("id")})
	require.NoError(t, err)
	for i := 0; i < n; i++ {
		recCh <- record.Record{int64(i)}
	}
	close(recCh)
	buf.wait()
}

func waitDone(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not finish", what)
	}
}

// TestSequentialTableReads_LeftBeforeRight verifies that the sequential
// runner finishes the left read before the right read starts.
func TestSequentialTableReads_LeftBeforeRight(t *testing.T) {
	var mu sync.Mutex
	var order []string
	recordStep := func(step string) {
		mu.Lock()
		order = append(order, step)
		mu.Unlock()
	}

	var wg sync.WaitGroup
	startSequentialTableReads(&wg, nil, func() {
		recordStep("left-start")
		recordStep("left-done")
		var readers sync.WaitGroup
		readers.Go(func() { recordStep("right") })
		readers.Go(func() { recordStep("replay") })
		readers.Wait()
	})
	wg.Wait()

	require.GreaterOrEqual(t, len(order), 4)
	require.Equal(t, "left-start", order[0])
	require.Equal(t, "left-done", order[1])
	require.ElementsMatch(t, []string{"right", "replay"}, order[2:])
}

// TestReplayBufferedResults_StopDoesNotBlock sends more records than recCh
// holds, then stops reading, as --stop 1 does. The replay must observe the
// stop, finish the left side, and let every goroutine return.
func TestReplayBufferedResults_StopDoesNotBlock(t *testing.T) {
	const n = 1500
	buf := newRecBuffer(make(chan error), 1024)
	fillRecBuffer(t, buf, n)

	rs := newDBResults(1024, make(chan error))
	ctx := context.Background()
	dbCtx, dbCancel := context.WithCancelCause(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		replayBufferedResults(ctx, dbCtx, rs, buf, nil, false)
	}()

	rec, err := rs.next(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, record.Record{int64(0)}, rec)

	dbCancel(errz.ErrStop)
	waitDone(t, done, "replay")
	select {
	case <-rs.done:
	default:
		t.Fatal("finish of the left side did not run after the replay returned")
	}
}

// TestReplayBufferedResults_ErrorBeforeOpen finishes the left side without
// Open when the query failed before it returned a result.
func TestReplayBufferedResults_ErrorBeforeOpen(t *testing.T) {
	buf := newRecBuffer(make(chan error), 8)
	rs := newDBResults(8, make(chan error))
	errQuery := errz.New("open failed")

	done := make(chan struct{})
	go func() {
		defer close(done)
		replayBufferedResults(context.Background(), context.Background(), rs, buf, errQuery, false)
	}()
	waitDone(t, done, "replay")

	require.False(t, rs.isOpened())
	_, err := rs.next(context.Background(), nil)
	require.ErrorIs(t, err, errQuery)
}

// TestReplayBufferedResults_Empty opens and finishes an empty left result.
func TestReplayBufferedResults_Empty(t *testing.T) {
	buf := newRecBuffer(make(chan error), 8)
	fillRecBuffer(t, buf, 0)
	rs := newDBResults(8, make(chan error))

	done := make(chan struct{})
	go func() {
		defer close(done)
		replayBufferedResults(context.Background(), context.Background(), rs, buf, nil, false)
	}()
	waitDone(t, done, "replay")

	rec, err := rs.next(context.Background(), nil)
	require.NoError(t, err)
	require.Nil(t, rec)
}

// TestReplayBufferedResults_CancelDuringBuffer stops the buffer drain and the
// replay when the diff context is canceled while the first side is still
// being read.
func TestReplayBufferedResults_CancelDuringBuffer(t *testing.T) {
	buf := newRecBuffer(make(chan error), 1)
	recCh, _, err := buf.Open(context.Background(), nil, record.Meta{newFieldMeta("id")})
	require.NoError(t, err)

	ctx, cancel := context.WithCancelCause(context.Background())
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		defer close(recCh)
		for i := 0; i < 100; i++ {
			select {
			case <-ctx.Done():
				return
			case recCh <- record.Record{int64(i)}:
			}
		}
	}()

	cancel(context.Canceled)
	waitDone(t, sent, "buffer writer")
	buf.wait()

	rs := newDBResults(8, make(chan error))
	done := make(chan struct{})
	go func() {
		defer close(done)
		replayBufferedResults(ctx, ctx, rs, buf, nil, false)
	}()
	waitDone(t, done, "replay")
	select {
	case <-rs.done:
	default:
		t.Fatal("left side was not finished after cancel during the buffer")
	}
}

// TestSequentialTableReads_GoroutinesExit runs the sequential left-then-right
// path with an empty result, an error before Open, a cancel during the
// buffer, and a stop during replay, and checks that every goroutine returns.
func TestSequentialTableReads_GoroutinesExit(t *testing.T) {
	execSeq := func(t *testing.T, left, right func()) {
		t.Helper()
		var wg sync.WaitGroup
		done := make(chan struct{})
		go func() {
			defer close(done)
			startSequentialTableReads(&wg, nil, func() {
				left()
				var readers sync.WaitGroup
				readers.Go(right)
				readers.Wait()
			})
			wg.Wait()
		}()
		waitDone(t, done, "sequential reads")
	}

	t.Run("empty", func(t *testing.T) {
		buf := newRecBuffer(make(chan error), 8)
		rs := newDBResults(8, make(chan error))
		execSeq(t, func() { fillRecBuffer(t, buf, 0) }, func() {
			replayBufferedResults(context.Background(), context.Background(), rs, buf, nil, false)
			_, _ = rs.next(context.Background(), nil)
		})
	})
	t.Run("error_before_open", func(t *testing.T) {
		buf := newRecBuffer(make(chan error), 8)
		rs := newDBResults(8, make(chan error))
		execSeq(t, func() {}, func() {
			replayBufferedResults(context.Background(), context.Background(), rs, buf, errz.New("fail"), false)
		})
	})
	t.Run("stop_replay", func(t *testing.T) {
		buf := newRecBuffer(make(chan error), 1024)
		fillRecBuffer(t, buf, 1500)
		rs := newDBResults(1024, make(chan error))
		dbCtx, dbCancel := context.WithCancelCause(context.Background())
		execSeq(t, func() {}, func() {
			replayDone := make(chan struct{})
			go func() {
				defer close(replayDone)
				replayBufferedResults(context.Background(), dbCtx, rs, buf, nil, false)
			}()
			_, err := rs.next(context.Background(), nil)
			require.NoError(t, err)
			dbCancel(errz.ErrStop)
			waitDone(t, replayDone, "replay")
		})
	})
}
