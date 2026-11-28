// Package retry implements retry functionality.
package retry

import (
	"context"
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

	return do(ctx, maxDuration, fn, b, matches...)
}

// DoConstant is similar to Do, but uses a constant backoff instead of fibonacci.
// The interval must be positive; a non-positive interval panics.
func DoConstant(ctx context.Context, interval, maxDuration time.Duration, fn func() error, matches ...MatchFunc) error {
	b := goretry.NewConstant(interval)
	b = goretry.WithJitterPercent(10, b)

	return do(ctx, maxDuration, fn, b, matches...)
}

func do(
	ctx context.Context,
	maxDuration time.Duration,
	fn func() error,
	b goretry.Backoff,
	matches ...MatchFunc,
) error {
	// go-retry v0.7.0 removed WithMaxDuration; bounding the total retry time is
	// now done via the context deadline (see goretry.WithCappedDuration docs).
	if maxDuration != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, maxDuration)
		defer cancel()
	}

	return goretry.Do(ctx, b, func(_ context.Context) error {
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

// newFibonacci returns a backoff that clamps each interval to 5 seconds.
// The cap applies per-interval: the underlying fibonacci sequence keeps
// advancing internally, but no returned interval exceeds maxFibBackoff.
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
