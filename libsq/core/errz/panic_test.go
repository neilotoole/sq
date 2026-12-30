package errz_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func panicWith(v any) func() error {
	return func() error { panic(v) }
}

func TestGuard(t *testing.T) {
	stepErr := errors.New("step failed")
	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, nil))

	require.NoError(t, errz.Guard(log, "do it", func() error { return nil }))
	require.Same(t, stepErr, errz.Guard(log, "do it", func() error { return stepErr }))
	require.Empty(t, buf.String())

	// The panic value isn't wrapped, even if it's an error.
	err := errz.Guard(log, "do it", panicWith(context.Canceled))
	require.EqualError(t, err, "do it: panic: context canceled")
	require.NotErrorIs(t, err, context.Canceled)
	require.True(t, errz.Has[*errz.PanicError](err))
	require.True(t, errz.Has[*errz.PanicError](errz.Combine(stepErr, errz.Wrap(err, "outer"))))
	require.False(t, errz.Has[*errz.PanicError](stepErr))
	require.Contains(t, buf.String(), "Recovered from panic")
	require.Contains(t, fmt.Sprintf("%+v", err), "panicWith", "the stack must include the frames that panicked")
	require.Contains(t, fmt.Sprintf("%+v", errz.LastStack(err).Frames), "panicWith")
}

func TestGuard_PanicNil(t *testing.T) {
	t.Setenv("GODEBUG", "panicnil=1")
	err := errz.Guard(slog.New(slog.DiscardHandler), "do it", panicWith(nil))
	require.EqualError(t, err, "do it: did not finish")
	require.True(t, errz.Has[*errz.PanicError](err))
}

func TestGuardWithin(t *testing.T) {
	const long = 10 * time.Second
	log := slog.New(slog.DiscardHandler)
	stepErr := errors.New("step failed")

	returned, err := errz.GuardWithin(log, "do it", long, func() error { return stepErr })
	require.True(t, returned)
	require.Same(t, stepErr, err)

	returned, err = errz.GuardWithin(log, "do it", long, panicWith("bug"))
	require.True(t, returned)
	require.EqualError(t, err, "do it: panic: bug")
	require.True(t, errz.Has[*errz.PanicError](err))

	block := make(chan struct{})
	defer close(block)
	returned, err = errz.GuardWithin(log, "do it", time.Millisecond, func() error { <-block; return nil })
	require.False(t, returned)
	require.EqualError(t, err, "do it: did not return within 1ms")
	require.False(t, errz.Has[*errz.PanicError](err))
}
