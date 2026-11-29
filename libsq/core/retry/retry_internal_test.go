package retry

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	goretry "github.com/sethvargo/go-retry"
	"github.com/stretchr/testify/require"
)

// TestFibonacci verifies that newFibonacci caps the backoff interval at
// maxFibBackoff (5s), while leaving smaller intervals untouched.
func TestFibonacci(t *testing.T) {
	// Base of 1s so the sequence (1s, 2s, 3s, 5s, 8s, ...) crosses the
	// 5s cap quickly, exercising both the capped and uncapped branches.
	b := newFibonacci(time.Second)

	var (
		sawUncapped bool
		maxSeen     time.Duration
	)
	for attempt := range uint64(10) {
		d, stop := b(attempt)
		// A bare fibonacci backoff never signals stop on its own.
		require.False(t, stop)
		require.LessOrEqual(t, d, maxFibBackoff, "interval must never exceed the cap")
		if d < maxFibBackoff {
			sawUncapped = true
		}
		if d > maxSeen {
			maxSeen = d
		}
	}

	require.True(t, sawUncapped, "early intervals should be below the cap")
	require.Equal(t, maxFibBackoff, maxSeen, "later intervals should be clamped to the cap")
}

// TestWithMaxDuration verifies that withMaxDuration clips a wait to the time
// remaining, and stops once maxDuration has elapsed.
func TestWithMaxDuration(t *testing.T) {
	const maxDuration = time.Millisecond * 50
	b := withMaxDuration(maxDuration, goretry.NewConstant(time.Hour))

	d, stop := b(0)
	require.False(t, stop)
	require.Positive(t, d)
	require.LessOrEqual(t, d, maxDuration, "wait must be clipped to the time remaining")

	time.Sleep(maxDuration)
	d, stop = b(1)
	require.True(t, stop, "backoff must stop once maxDuration has elapsed")
	require.Zero(t, d)
}

// TestWithMaxDuration_InnerStop verifies that withMaxDuration passes through
// a stop from the wrapped backoff.
func TestWithMaxDuration_InnerStop(t *testing.T) {
	b := withMaxDuration(time.Hour, goretry.WithMaxRetries(1, goretry.NewConstant(time.Millisecond)))

	_, stop := b(0)
	require.False(t, stop)
	_, stop = b(1)
	require.True(t, stop)
}

// TestBareCtxErr verifies that bareCtxErr unwraps only goretry.Do's own
// report that ctx is done.
func TestBareCtxErr(t *testing.T) {
	fnErr := errors.New("fn failed")

	live := context.Background()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	require.NoError(t, bareCtxErr(canceled, nil))
	require.Same(t, fnErr, bareCtxErr(live, fnErr), "ctx not done: err returned as-is")

	joined := errors.Join(context.Canceled, fnErr)
	require.Same(t, joined, bareCtxErr(live, joined), "ctx not done: err returned as-is")
	require.Equal(t, context.Canceled, bareCtxErr(canceled, joined))

	onlyCtx := errors.Join(context.Canceled, nil)
	require.Equal(t, context.Canceled, bareCtxErr(canceled, onlyCtx),
		"ctx done before any attempt: goretry.Do joins the ctx error with nil")

	// An error from fn that wraps the ctx error is fn's own and keeps its
	// context.
	wrapped := fmt.Errorf("query: %w", context.Canceled)
	require.Same(t, wrapped, bareCtxErr(canceled, wrapped))

	// A join that doesn't lead with the ctx error isn't goretry.Do's.
	other := errors.Join(fnErr, context.Canceled)
	require.Same(t, other, bareCtxErr(canceled, other))
}
