// Package shutdown decides how long sq waits for a command to finish after the
// user interrupts it.
package shutdown

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const (
	// BaseLimit is how long an interrupted command has to finish. It starts
	// again when the last hold is released, so that the command can clean up and
	// report its outcome.
	BaseLimit = 2 * time.Second

	// HoldLimit is how long an interrupted command has in all, whatever the
	// holds. Code that holds needs a limit of its own that's shorter, or else
	// there's no time to report the outcome.
	HoldLimit = 10 * time.Second

	// notifyDelay is how long sq waits for a hold before it says so. Most holds
	// end sooner.
	notifyDelay = 500 * time.Millisecond
)

// Grace lets code that's running, such as a database driver, ask for more time
// when the user interrupts sq. The driver gets the Grace from its Provider. See
// [Grace.Hold].
//
// A nil *Grace is valid: its Hold does nothing.
type Grace struct {
	// lastRelease is when the last hold was released.
	lastRelease time.Time

	notify func(msg string)

	// changed gets a value when Wait has to look at the holds again.
	changed chan struct{}

	// shown has a value for each message that notify has been called with. Its
	// channel is closed when notify returns.
	shown map[string]chan struct{}

	// interrupted is closed when Wait is called.
	interrupted chan struct{}

	// holds are the current holds, oldest first.
	holds []*hold

	interruptOnce sync.Once

	mu sync.Mutex

	// notifyMu has notify called for one message at a time.
	notifyMu sync.Mutex
}

// hold is a call of Grace.Hold that hasn't been released.
type hold struct {
	since time.Time
	msg   string
}

// New returns a new Grace.
func New() *Grace {
	return &Grace{
		changed: make(chan struct{}, 1), shown: map[string]chan struct{}{}, interrupted: make(chan struct{}),
	}
}

// Hold asks for up to HoldLimit, instead of BaseLimit, if sq is interrupted
// before release is called. It's for work that must go on after the command's
// context is canceled, such as finding out whether a write was saved. Until sq
// is interrupted, Hold has no effect, so call it before the work starts.
//
// The msg tells the user what sq is waiting for, as in "Waiting for BigQuery to
// confirm the write". It's shown only if the wait isn't short. The release func
// can be called more than once.
func (g *Grace) Hold(msg string) (release func()) {
	if g == nil {
		return func() {}
	}
	h := &hold{msg: msg, since: time.Now()}
	g.mu.Lock()
	g.holds = append(g.holds, h)
	g.mu.Unlock()
	g.wake()

	return sync.OnceFunc(func() {
		g.mu.Lock()
		g.holds = slices.DeleteFunc(g.holds, func(other *hold) bool { return other == h })
		g.lastRelease = time.Now()
		shown := g.shown[h.msg]
		g.mu.Unlock()
		g.wake()
		if shown != nil {
			<-shown
		}
	})
}

// Interrupted returns a channel that's closed when the user interrupts sq. It's for work whose
// context isn't canceled, and that can be cut short, such as rolling back a transaction. The
// channel of a nil *Grace is nil, so it blocks forever.
func (g *Grace) Interrupted() <-chan struct{} {
	if g == nil {
		return nil
	}
	return g.interrupted
}

// OnInterrupt has fn called when the user interrupts sq, or at once if that has happened already.
// It's for a call that has no context, such as the commit of a transaction. The caller must call
// stop when that call has ended. If sq has been interrupted by then, fn has been called when stop
// returns. After that, fn isn't called. The stop func can be called more than once.
func (g *Grace) OnInterrupt(fn func()) (stop func()) {
	if g == nil {
		return func() {}
	}
	fn = sync.OnceFunc(fn)
	fnIfInterrupted := func() {
		select {
		case <-g.interrupted:
			fn()
		default:
		}
	}
	fnIfInterrupted()

	stopped := make(chan struct{})
	go func() {
		select {
		case <-stopped:
		case <-g.interrupted:
			select {
			case <-stopped:
			default:
				fn()
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(stopped)
		fnIfInterrupted() // The goroutine may not have got to it.
	})
}

// Extend returns a context for a request that the server can't be asked to stop, such as a
// write. If ctx is canceled, the returned context lives on for up to limit, so that the
// caller can wait for the server's answer, and Extend holds with msg in the meantime: see
// [Grace.Hold]. If ctx has a deadline, the returned context has the same one.
//
// The caller must call stop when the request has ended. After that, msg isn't shown. The stop
// func can be called more than once.
func (g *Grace) Extend(ctx context.Context, limit time.Duration, msg string) (
	extended context.Context, stop func(),
) {
	extended, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if deadline, ok := ctx.Deadline(); ok {
		cancelParent := cancel
		var cancelChild context.CancelFunc
		extended, cancelChild = context.WithDeadline(extended, deadline)
		cancel = func() { cancelChild(); cancelParent() }
	}

	handled := make(chan struct{})
	unwatch := context.AfterFunc(ctx, func() {
		defer close(handled)
		if !errors.Is(ctx.Err(), context.Canceled) {
			return // The deadline passed.
		}
		defer g.Hold(msg)()
		select {
		case <-extended.Done():
		case <-time.After(limit):
			cancel()
		}
	})
	return extended, sync.OnceFunc(func() {
		cancel()
		if !unwatch() {
			<-handled
		}
	})
}

// SetNotify sets the function that shows the message of a hold to the user. It's
// called for one message at a time, but not by the goroutine that called Hold. The
// release func of the hold doesn't return while its message is being shown, so the
// message never comes after the command's own output.
func (g *Grace) SetNotify(fn func(msg string)) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.notify = fn
	g.mu.Unlock()
	g.wake()
}

// Wait is called once, when the user interrupts sq. It returns an error that says
// why sq has to exit now: either the command has had long enough to finish, or
// force got a value, because the user interrupted sq again. If the command
// finishes first, sq exits while Wait is still waiting.
func (g *Grace) Wait(force <-chan os.Signal) error {
	g.interruptOnce.Do(func() { close(g.interrupted) })
	start := time.Now()
	for {
		pause, ok := g.next(start)
		if !ok {
			return errz.New("hard shutdown (timeout)")
		}
		select {
		case <-time.After(pause):
		case <-g.changed:
		case <-force:
			return errz.New("hard shutdown")
		}
	}
}

// next shows the message that's due, if any. It returns the time until next has to
// be called again, or false if the command has had long enough. The user interrupted
// sq at start.
func (g *Grace) next(start time.Time) (pause time.Duration, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// Read the clock only once. Otherwise, a message could become due between two
	// reads, and look like the end of the limit.
	now := time.Now()
	limit := start.Add(HoldLimit)
	if len(g.holds) == 0 {
		limit = earlier(limit, later(start, g.lastRelease).Add(BaseLimit))
	}
	if !now.Before(limit) {
		return 0, false
	}

	wake := limit
	for _, h := range g.holds {
		if g.notify == nil || g.shown[h.msg] != nil {
			continue
		}
		due := later(start, h.since).Add(notifyDelay)
		if now.Before(due) {
			wake = earlier(wake, due)
			continue
		}
		// Not in this goroutine, because a write to a terminal can block, and Wait
		// must return in time even so.
		notify, shown := g.notify, make(chan struct{})
		g.shown[h.msg] = shown
		go func() {
			defer close(shown)
			g.notifyMu.Lock()
			defer g.notifyMu.Unlock()
			notify(h.msg)
		}()
	}
	return wake.Sub(now), true
}

// wake has Wait look at the holds again.
func (g *Grace) wake() {
	select {
	case g.changed <- struct{}{}:
	default: // There's a value already.
	}
}

// earlier returns the earlier of a and b.
func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// later returns the later of a and b.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
