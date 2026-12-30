package errz

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/neilotoole/sq/libsq/core/lg/lga"
)

// PanicError is the error for a step that panicked, or that didn't finish because
// it called runtime.Goexit: see Guard. Use Has to find one in an error tree:
//
//	if errz.Has[*errz.PanicError](err) {
//		// The step panicked
//	}
//
// After a panic in a database driver, database/sql may hold a lock that it never
// releases, so a call that ends a transaction or closes a connection can block
// forever. See GuardWithin.
type PanicError struct {
	msg string
}

// Error implements error.
func (e *PanicError) Error() string {
	return e.msg
}

// NewPanicError returns an error that contains a *PanicError with message msg. It's
// for code that finds out in some other way than Guard that a step didn't finish.
func NewPanicError(msg string) error {
	return Err(&PanicError{msg: msg})
}

// Guard runs step, and returns its error. If step panics, Guard logs the panic,
// and returns an error that contains a *PanicError, and whose message starts with
// desc, which describes step. The error's stack trace includes the frames that
// panicked.
//
// Guard recovers a panic only on the goroutine that called it, and not one on a
// goroutine that step starts.
func Guard(log *slog.Logger, desc string, step func() error) (err error) {
	var finished bool
	defer func() {
		if finished {
			return
		}

		// The recovered value is nil for panic(nil) under
		// GODEBUG=panicnil=1. The step didn't finish all the same, so it's
		// still an error: a nil error could read as success, such as a nil
		// record that reads as the end of the results. The value is also nil
		// for runtime.Goexit, but then the goroutine exits after this func
		// anyway, and only the log line has an effect.
		r := recover()

		// The panic value is formatted, not wrapped. A wrapped value can
		// mislead: a panic with context.Canceled would read as a canceled
		// query. The error's stack trace still includes the frames that
		// panicked, because this deferred func runs on top of them.
		if r == nil {
			err = NewPanicError(desc + ": did not finish")
			log.Error("Step did not finish", lga.Err, err)
			return
		}
		err = NewPanicError(fmt.Sprintf("%s: panic: %v", desc, r))
		log.Error("Recovered from panic", lga.Err, err)
	}()

	err = step()
	finished = true
	return err
}

// GuardWithin is like Guard, but waits at most limit for step to return. It's for
// cleanup after a panic, when a call into the code that panicked may never
// return. If step doesn't return in time, GuardWithin returns false, and an error
// that says so. Then step is still running, on its own goroutine, so the caller
// must not use anything that step writes to.
func GuardWithin(log *slog.Logger, desc string, limit time.Duration, step func() error) (returned bool, err error) {
	done := make(chan error, 1)
	go func() { done <- Guard(log, desc, step) }()

	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case err = <-done:
		return true, err
	case <-timer.C:
		err = Errorf("%s: did not return within %s", desc, limit)
		log.Warn("Step did not return in time", lga.Err, err)
		return false, err
	}
}
