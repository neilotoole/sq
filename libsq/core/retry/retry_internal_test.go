package retry

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// TestFibonacci verifies the fibonacci sequence (1, 1, 2, 3, 5... times
// base) and that each interval is capped at the limit.
func TestFibonacci(t *testing.T) {
	b := fibonacci(time.Second, time.Second*10)

	want := []int64{1, 1, 2, 3, 5, 8, 10, 10, 10, 10}
	for retries, w := range want {
		require.Equal(t, time.Duration(w)*time.Second, b(retries), "retries=%d", retries)
	}

	// Far past the cap, the interval stays at the limit without overflow.
	require.Equal(t, time.Second*10, b(1000))
}

// TestFibonacci_Do verifies the backoff that Do uses: a 100ms base, capped
// at maxFibBackoff (5s).
func TestFibonacci_Do(t *testing.T) {
	b := fibonacci(fibBase, maxFibBackoff)

	want := []int64{100, 100, 200, 300, 500, 800, 1300, 2100, 3400, 5000, 5000}
	for retries, w := range want {
		require.Equal(t, time.Duration(w)*time.Millisecond, b(retries), "retries=%d", retries)
	}
}

func TestConstant(t *testing.T) {
	b := constant(time.Millisecond * 7)
	for retries := range 10 {
		require.Equal(t, time.Millisecond*7, b(retries))
	}
}

// TestWithJitter verifies that jitter stays within jitterPercent of the wait,
// in both directions, and that it actually varies the wait.
func TestWithJitter(t *testing.T) {
	const d = time.Second
	lo := d - d*jitterPercent/100
	hi := d + d*jitterPercent/100

	var sawBelow, sawAbove bool
	for range 1000 {
		got := withJitter(d)
		require.GreaterOrEqual(t, got, lo)
		require.Less(t, got, hi)
		if got < d {
			sawBelow = true
		}
		if got > d {
			sawAbove = true
		}
	}

	require.True(t, sawBelow, "jitter should sometimes shorten the wait")
	require.True(t, sawAbove, "jitter should sometimes lengthen the wait")
	require.Zero(t, withJitter(0))
}

// TestJitter_Saturates verifies that jitter on a wait near math.MaxInt64
// saturates at math.MaxInt64 instead of wrapping to a negative duration.
func TestJitter_Saturates(t *testing.T) {
	const maxDur = time.Duration(math.MaxInt64)
	top := math.Nextafter(1, 0) // The largest value rand.Float64 returns.

	require.Equal(t, maxDur, jitter(maxDur, top))
	require.Equal(t, maxDur, jitter(maxDur-time.Second, top))

	// The lower edge shortens the wait by the full spread, without overflow.
	got := jitter(maxDur, 0)
	require.Positive(t, got)
	require.Less(t, got, maxDur)
	require.InDelta(t, float64(maxDur)*0.9, float64(got), float64(time.Second))
}

// TestDoConstant_HugeIntervalClipped verifies that an interval near
// math.MaxInt64 is still clipped to maxDuration. If jitter wrapped the wait
// to a negative duration, the timer would fire at once and fn would be
// called many times before the deadline.
func TestDoConstant_HugeIntervalClipped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const maxDuration = time.Millisecond * 50

		for range 20 {
			var calls int
			err := DoConstant(context.Background(), time.Duration(math.MaxInt64), maxDuration, func() error {
				calls++
				return errors.New("persistent")
			})
			require.Error(t, err)
			require.Equal(t, 2, calls, "fn must get one retry, at the deadline")
		}
	})
}

// TestDo_RetriesCount verifies that do passes the number of retries made so
// far to the backoff, starting at 0.
func TestDo_RetriesCount(t *testing.T) {
	var got []int
	b := func(retries int) time.Duration {
		got = append(got, retries)
		return time.Microsecond
	}

	var calls int
	err := do(context.Background(), 0, b, func() error {
		calls++
		if calls < 4 {
			return errors.New("transient")
		}
		return nil
	}, nil)

	require.NoError(t, err)
	require.Equal(t, 4, calls)
	require.Equal(t, []int{0, 1, 2}, got, "no backoff after the successful attempt")
}

// TestDo_CtxCanceledMidWait verifies that canceling ctx during a wait ends
// the wait right away, returns the bare ctx error, and makes no further
// attempt.
func TestDo_CtxCanceledMidWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls int
	start := time.Now()
	err := do(ctx, 0, constant(time.Hour), func() error {
		calls++
		time.AfterFunc(time.Millisecond*20, cancel)
		return errors.New("persistent")
	}, nil)

	require.Equal(t, 1, calls)
	require.Equal(t, context.Canceled, err)
	require.Less(t, time.Since(start), time.Minute, "the wait must end when ctx is canceled")
}

// TestDo_CtxCause verifies that when ctx is done, do returns
// context.Cause(ctx), which may differ from ctx.Err().
func TestDo_CtxCause(t *testing.T) {
	cause := errors.New("shutting down")
	ctx, cancel := context.WithCancelCause(context.Background())

	var calls int
	err := do(ctx, 0, constant(time.Millisecond), func() error {
		calls++
		cancel(cause)
		return errors.New("persistent")
	}, nil)

	require.Equal(t, 1, calls)
	require.Same(t, cause, err)
}

// TestDo_NotRetriedErrorAsIs verifies that an error that isn't retried is
// returned as-is, even when it wraps a ctx error and ctx is done.
func TestDo_NotRetriedErrorAsIs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	fnErr := fmt.Errorf("query: %w", context.Canceled)
	var calls int
	err := do(ctx, time.Hour, constant(time.Millisecond), func() error {
		calls++
		cancel()
		return fnErr
	}, []MatchFunc{Match("no such text")})

	require.Equal(t, 1, calls)
	require.Same(t, fnErr, err)
}

// TestDo_MaxDurationClipsWait verifies that a wait that would overshoot
// maxDuration is shortened to the time remaining, followed by a final
// attempt, and that do then returns the last error from fn.
func TestDo_MaxDurationClipsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const maxDuration = time.Millisecond * 50

		var (
			calls   int
			lastErr error
		)
		start := time.Now()
		err := do(context.Background(), maxDuration, constant(time.Hour), func() error {
			calls++
			lastErr = fmt.Errorf("attempt %d failed", calls)
			return lastErr
		}, nil)

		require.Equal(t, 2, calls, "fn must get a final attempt at the deadline")
		require.Same(t, lastErr, err)
		require.Equal(t, maxDuration, time.Since(start), "the wait must be clipped to maxDuration")
	})
}

// TestDo_NegativeMaxDuration verifies that a negative maxDuration, which is
// already exhausted, allows a single attempt.
func TestDo_NegativeMaxDuration(t *testing.T) {
	fnErr := errors.New("persistent")
	var calls int
	err := do(context.Background(), -time.Second, constant(time.Hour), func() error {
		calls++
		return fnErr
	}, nil)

	require.Equal(t, 1, calls)
	require.Same(t, fnErr, err)
}
