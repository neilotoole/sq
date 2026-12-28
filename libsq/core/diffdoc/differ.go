package diffdoc

import (
	"context"
	"io"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/contextio"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
)

// Differ encapsulates a [Doc] and a function that populates the [Doc].
// Create one via [NewDiffer], and then pass it to [Execute].
type Differ struct {
	doc Doc
	fn  func(ctx context.Context, cancelFn func(error))
}

// NewDiffer returns a new [Differ] that can be passed to [Execute]. Arg doc is
// the [Doc] to be populated, and fn populates the [Doc]. The cancelFn arg to fn
// must only be invoked in the event of an error; it must not be invoked on the
// happy path.
//
// [Execute] waits for fn to return, so fn must not leave work running when it
// returns, and on the happy path it must return without waiting for ctx to be
// canceled: Execute cancels ctx only if there's an error.
func NewDiffer(doc Doc, fn func(ctx context.Context, cancelFn func(error))) *Differ {
	return &Differ{doc: doc, fn: fn}
}

// execute returns a function that, when invoked, populates the doc by executing
// the function passed to NewDiffer. If that function returns an error,
// cancelFn is invoked with that error, and the error is returned.
func (d *Differ) execute(ctx context.Context, cancelFn func(error)) func() error {
	if cancelFn == nil {
		ctx, cancelFn = context.WithCancelCause(ctx)
	}
	return func() error {
		d.fn(ctx, cancelFn)
		err := d.doc.Err()
		if err != nil {
			cancelFn(err)
		}
		return err
	}
}

// Execute executes differs concurrently, writing output sequentially to w.
//
// Arg concurrency specifies the maximum number of concurrent Differ executions.
// Zero indicates sequential execution; a negative value indicates unbounded
// concurrency.
//
// The first error encountered is returned; hasDiff returns true if differences
// were found, and false if no differences.
//
// Output is written as it becomes available: Execute doesn't wait for the
// differs before reading their docs. But it doesn't return until every differ
// has returned, so that no differ outlives Execute, or writes to a doc after
// Execute closes it. If a differ fails, the others are canceled first. The
// trade-off is that a differ stuck in a call that ignores cancellation, such
// as a driver call, holds up Execute until that call returns.
func Execute(ctx context.Context, w io.Writer, concurrency int, differs []*Differ) (hasDiffs bool, err error) {
	defer func() {
		for _, differ := range differs {
			if differ == nil || differ.doc == nil {
				continue
			}
			if closeErr := differ.doc.Close(); closeErr != nil {
				lg.FromContext(ctx).Warn(lgm.CloseDiffDoc, lga.Doc, differ.doc.String(), lga.Err, closeErr)
			}
		}
	}()

	var cancelFn context.CancelCauseFunc
	ctx, cancelFn = context.WithCancelCause(ctx)
	defer func() { cancelFn(err) }()

	// The differs cancel ctx via differCancelFn, which tags the cause as that
	// of one of this Execute's differs. Only the first cancellation of ctx takes
	// effect, so after the differs return, the tag on context.Cause(ctx) tells
	// whether one of this Execute's differs made the cancellation that took
	// effect, rather than ctx's parent, or Execute itself: see below. The
	// parent's cause can be tagged too, by an outer Execute, so the tag names
	// its owner.
	owner := new(byte)
	differCancelFn := func(cause error) {
		if cause != nil {
			cause = &differError{err: cause, owner: owner}
		}
		cancelFn(cause)
	}

	g := &errgroup.Group{}
	// errgroup.SetLimit(0) would deadlock: no goroutine could ever acquire a
	// token, so g.Go would block forever. A concurrency of zero means
	// sequential execution, which is a limit of one goroutine at a time.
	if concurrency == 0 {
		concurrency = 1
	}
	g.SetLimit(concurrency)

	// The differs are started on a separate goroutine, because g.Go blocks
	// while concurrency differs are running, and the output should be streamed
	// (via io.Copy below) as soon as it's available, not once all but the last
	// few differs have started. Every differ is started, even after ctx is
	// canceled: a canceled differ returns promptly, and it seals its doc, which
	// a Read below may be waiting on.
	started := make(chan struct{})
	go func() {
		defer close(started)
		for i := range differs {
			if differs[i] == nil {
				continue
			}
			g.Go(differs[i].execute(ctx, differCancelFn))
		}
	}()

	rdrs := make([]io.Reader, 0, len(differs))
	for i := range differs {
		if differs[i] == nil {
			continue
		}
		rdrs = append(rdrs, differs[i].doc)
	}

	var n int64
	ew := &errWriter{w: w}
	n, err = io.Copy(ew, contextio.NewReader(ctx, io.MultiReader(rdrs...)))
	// A failure to write the output is reported as is, even if a differ has
	// also failed, unless it's a context error: w may itself observe a
	// cancellation.
	if err != nil && (ew.err == nil || errz.IsErrContext(ew.err)) {
		// When a differ fails, it cancels ctx, and a peer differ that observes
		// the cancellation seals an error into its doc: the context error, or
		// whatever its driver returns for a query that the cancellation
		// interrupted, such as DuckDB's "INTERRUPT Error", which isn't a context
		// error. If that doc is read first, err is that error: report the
		// failure that canceled ctx instead.
		cause := context.Cause(ctx)
		if dc, ok := cause.(*differError); ok && dc.owner == owner { //nolint:errorlint // The cause itself, not one it wraps.
			err = dc
		} else if errz.IsErrContext(err) && cause != nil {
			err = cause
		}
	}

	// Wait for the differs, canceling them first if there was an error. The
	// error from g.Wait is ignored: err, set above, is what's returned.
	if err != nil {
		cancelFn(err)
	}
	<-started
	_ = g.Wait()

	if err == nil {
		// A differ can report an error via cancelFn after its doc has been
		// read, so the copy succeeded. But if ctx's parent was canceled after
		// the output was complete, that isn't a failure: only a differ's
		// cancellation that took effect is reported.
		dc, ok := context.Cause(ctx).(*differError) //nolint:errorlint // The cause itself, not one it wraps.
		if ok && dc.owner == owner {
			err = dc.err
		}
	}

	// The tag is private: the copy can return a tagged cause, directly or via
	// context.Cause above, so remove it.
	return n > 0, untagDifferError(err)
}

// errWriter writes to w, and records the first error, so that a failure to
// write can be told from a failure to read what's written.
type errWriter struct {
	w   io.Writer
	err error
}

// Write implements [io.Writer].
func (ew *errWriter) Write(p []byte) (n int, err error) {
	n, err = ew.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil && ew.err == nil {
		ew.err = err
	}
	return n, err
}

// differError wraps the cause of a differ's cancellation of the context that
// [Execute] passes to the differs. It reads as the cause it wraps.
type differError struct {
	err error

	// owner identifies the Execute whose differ canceled the context. It
	// points to a byte, not a zero-size value, so that each is distinct.
	owner *byte
}

func (c *differError) Error() string { return c.err.Error() }

func (c *differError) Unwrap() error { return c.err }

// untagDifferError returns the cause that err wraps, if err is a
// [differError], or else err.
func untagDifferError(err error) error {
	if dc, ok := err.(*differError); ok { //nolint:errorlint // The cause itself, not one it wraps.
		return dc.err
	}
	return err
}
