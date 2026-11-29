// Package retry implements retry functionality.
package retry

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"time"

	goretry "github.com/sethvargo/go-retry"
)

// Do implements retry using fibonacci backoff, up to a total
// execution time of maxDuration (use zero to indicate no max). The
// maximum interval between retries is 5 seconds.
//
// If len(matches) is zero, retry will be attempted until ctx is canceled
// or times out, or maxDuration is reached. If one or more MatchFuncs are
// supplied, retry is performed only if the error returned by fn is
// matched by one of the MatchFunc args.
//
// For simple string matching, use retry.Match("value") for convenience.
//
//	err = retry.Do(ctx, time.Second*10, dbConnect, retry.Match("connection refused"))
func Do(ctx context.Context, maxDuration time.Duration, fn func() error, matches ...MatchFunc) error {
	b := newFibonacci(time.Millisecond * 100)
	b = goretry.WithJitterPercent(10, b)

	if maxDuration != 0 {
		b = withMaxDuration(maxDuration, b)
	}

	return do(ctx, fn, b, matches...)
}

// DoConstant is similar to Do, but uses a constant backoff instead of fibonacci.
// The interval must be positive; a non-positive interval panics.
func DoConstant(ctx context.Context, interval, maxDuration time.Duration, fn func() error, matches ...MatchFunc) error {
	b := goretry.NewConstant(interval)
	b = goretry.WithJitterPercent(10, b)

	if maxDuration != 0 {
		b = withMaxDuration(maxDuration, b)
	}

	return do(ctx, fn, b, matches...)
}

func do(ctx context.Context, fn func() error, b goretry.Backoff, matches ...MatchFunc) error {
	err := goretry.Do(ctx, b, func(_ context.Context) error {
		err := fn()
		if err == nil {
			return nil
		}

		if len(matches) == 0 {
			return goretry.RetryableError(err)
		}

		for _, matchFn := range matches {
			if matchFn(err) {
				return goretry.RetryableError(err)
			}
		}

		return err
	})

	return bareCtxErr(ctx, err)
}

// bareCtxErr returns the bare ctx error if err is goretry.Do reporting that
// ctx is done, which go-retry v0.7.0 does by joining the ctx error with the
// last error from fn. Callers expect the bare ctx error (cli/error.go renders
// it as "timeout" or "canceled"), as go-retry v0.5.0 returned. Any other err,
// including an error from fn that itself wraps a ctx error, is returned as-is.
func bareCtxErr(ctx context.Context, err error) error {
	cause := context.Cause(ctx)
	if err == nil || cause == nil {
		return err
	}

	// Only a join at the top level is goretry.Do's own; a joined error
	// returned by fn would be deeper in the chain.
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return err
	}

	if errs := joined.Unwrap(); len(errs) > 0 && errors.Is(errs[0], cause) {
		return cause
	}

	return err
}

// withMaxDuration stops b once maxDuration has elapsed since withMaxDuration
// was called, and shortens the last wait to the time remaining, so fn gets a
// final attempt at the deadline. When b stops, goretry.Do returns the last
// error from fn, which is what callers expect when the retry budget is
// exhausted.
//
// This is a port of go-retry v0.5.0's WithMaxDuration, which v0.7.0 removed
// in favor of a ctx deadline. A ctx deadline would change the error returned
// when time runs out to a ctx error joined with fn's error, and its benefit
// (canceling an in-flight call) doesn't apply here, because fn takes no ctx.
// The returned Backoff holds the start time, so create one per retry loop.
func withMaxDuration(maxDuration time.Duration, b goretry.Backoff) goretry.Backoff {
	start := time.Now()
	return func(attempt uint64) (time.Duration, bool) {
		remaining := maxDuration - time.Since(start)
		if remaining <= 0 {
			return 0, true
		}

		next, stop := b(attempt)
		if stop {
			return 0, true
		}

		return min(next, remaining), false
	}
}

// MatchFunc returns true if err matches a condition for retry.
type MatchFunc func(err error) bool

// Match is a MatchFunc that tests if the retry func's error
// string contains s.
func Match(s string) MatchFunc {
	return func(err error) bool {
		if err == nil {
			return false
		}

		return strings.Contains(err.Error(), s)
	}
}

const maxFibBackoff = time.Second * 5

// newFibonacci returns a fibonacci backoff that clamps each interval to
// maxFibBackoff. The cap applies per-interval: later attempts keep advancing
// through the sequence, but no returned interval exceeds maxFibBackoff. The
// backoff never signals stop on its own.
func newFibonacci(d time.Duration) goretry.Backoff {
	return goretry.WithCappedDuration(maxFibBackoff, goretry.NewFibonacci(d))
}

// Jitter returns some amount of jitter between 5ms and 25ms.
func Jitter() time.Duration {
	r := rand.Intn(21) //nolint:gosec
	j := time.Millisecond*5 + time.Millisecond*time.Duration(r)
	return j
}

// SleepJitter sleeps for a jittery amount of time.
func SleepJitter() {
	time.Sleep(Jitter())
}
