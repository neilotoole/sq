// Package retry implements retry functionality.
//
// Earlier versions of this package were built on
// github.com/sethvargo/go-retry.
package retry

import (
	"context"
	"math"
	rand "math/rand/v2"
	"strings"
	"time"
)

// Do implements retry using fibonacci backoff, up to a total
// execution time of maxDuration (use zero to indicate no max). The
// interval between retries grows to at most 5 seconds, before jitter of up
// to 10% either way.
//
// If len(matches) is zero, retry will be attempted until ctx is canceled
// or times out, or maxDuration is reached. If one or more MatchFuncs are
// supplied, retry is performed only if the error returned by fn is
// matched by one of the MatchFunc args.
//
// When maxDuration is reached, Do returns the last error from fn. When ctx
// is done, Do returns context.Cause(ctx). An error from fn that isn't
// retried is returned as-is.
//
// For simple string matching, use retry.Match("value") for convenience.
//
//	err = retry.Do(ctx, time.Second*10, dbConnect, retry.Match("connection refused"))
func Do(ctx context.Context, maxDuration time.Duration, fn func() error, matches ...MatchFunc) error {
	return do(ctx, maxDuration, fibonacci(fibBase, maxFibBackoff), fn, matches)
}

// DoConstant is similar to Do, but uses a constant backoff instead of fibonacci.
// The interval must be positive; a non-positive interval panics.
func DoConstant(ctx context.Context, interval, maxDuration time.Duration, fn func() error, matches ...MatchFunc) error {
	if interval <= 0 {
		panic("retry: interval must be greater than 0")
	}

	return do(ctx, maxDuration, constant(interval), fn, matches)
}

// backoff returns the wait before the next attempt, given the number of
// retries made so far, starting at 0.
type backoff func(retries int) time.Duration

const (
	// fibBase is the base interval of the fibonacci backoff used by Do.
	fibBase = time.Millisecond * 100

	// maxFibBackoff caps each interval of the fibonacci backoff used by Do.
	maxFibBackoff = time.Second * 5

	// jitterPercent is the jitter applied to each wait, as a percentage of
	// the wait, in either direction.
	jitterPercent = 10
)

// fibonacci returns a backoff whose intervals are the fibonacci numbers
// scaled by base: base, base, 2*base, 3*base, 5*base, and so on. Each
// interval is capped at limit.
func fibonacci(base, limit time.Duration) backoff {
	return func(retries int) time.Duration {
		cur, next := base, base
		for range retries {
			if cur >= limit {
				break
			}
			cur, next = next, cur+next
		}
		return min(cur, limit)
	}
}

// constant returns a backoff that always waits d.
func constant(d time.Duration) backoff {
	return func(int) time.Duration {
		return d
	}
}

// withJitter returns d plus a random offset in [-spread, spread), where
// spread is jitterPercent of d.
func withJitter(d time.Duration) time.Duration {
	return jitter(d, rand.Float64()) //nolint:gosec // Jitter needn't be secure.
}

// jitter returns d plus an offset in [-spread, spread), where spread is
// jitterPercent of d, and u, in [0, 1), picks the point in that range. The
// result saturates at math.MaxInt64 rather than wrapping to a negative
// duration, which would make the timer fire at once and escape the clip to
// maxDuration.
func jitter(d time.Duration, u float64) time.Duration {
	spread := float64(d) * jitterPercent / 100
	offset := time.Duration(spread * (2*u - 1))
	if offset > 0 && d > math.MaxInt64-offset {
		return math.MaxInt64
	}
	return d + offset
}

// do calls fn until it succeeds, returns an error that isn't retried, ctx
// is done, or maxDuration (if non-zero) has elapsed since do was called.
// Between attempts, it waits for the next interval from b, with jitter. If
// that wait would overshoot maxDuration, it's shortened to the time
// remaining, so that fn gets a final attempt at the deadline.
func do(ctx context.Context, maxDuration time.Duration, b backoff, fn func() error, matches []MatchFunc) error {
	var deadline time.Time
	if maxDuration != 0 {
		deadline = time.Now().Add(maxDuration)
	}

	// Allocated lazily: most calls succeed on the first attempt and never
	// need to wait.
	var t *time.Timer
	defer func() {
		if t != nil {
			t.Stop()
		}
	}()

	for retries := 0; ; retries++ {
		if err := context.Cause(ctx); err != nil {
			return err
		}

		err := fn()
		if err == nil || !isRetryable(err, matches) {
			return err
		}

		wait := withJitter(b(retries))
		if maxDuration != 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return err
			}
			wait = min(wait, remaining)
		}

		if t == nil {
			t = time.NewTimer(wait)
		} else {
			t.Reset(wait)
		}

		// A done ctx cuts the wait short. Loop around so that the ctx check
		// returns its cause.
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

// isRetryable returns true if matches is empty, or if any of matches
// matches err.
func isRetryable(err error, matches []MatchFunc) bool {
	if len(matches) == 0 {
		return true
	}

	for _, matchFn := range matches {
		if matchFn(err) {
			return true
		}
	}

	return false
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

// Jitter returns some amount of jitter between 5ms and 25ms.
func Jitter() time.Duration {
	r := rand.IntN(21) //nolint:gosec
	j := time.Millisecond*5 + time.Millisecond*time.Duration(r)
	return j
}

// SleepJitter sleeps for a jittery amount of time.
func SleepJitter() {
	time.Sleep(Jitter())
}
