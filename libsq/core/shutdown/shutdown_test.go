package shutdown_test

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/shutdown"
)

const (
	msgTimeout = "hard shutdown (timeout)"
	msgForced  = "hard shutdown"
)

// TestGrace_Wait verifies how long Wait waits, and what it shows.
func TestGrace_Wait(t *testing.T) {
	testCases := []struct {
		name string
		// run runs alongside Wait. It's called when Wait is.
		run       func(g *shutdown.Grace, force chan<- os.Signal)
		wantErr   string
		wantAfter time.Duration
		wantMsgs  []string
	}{
		{
			name:      "no_hold",
			wantErr:   msgTimeout,
			wantAfter: 2 * time.Second,
		},
		{
			name: "held_too_long",
			run: func(g *shutdown.Grace, _ chan<- os.Signal) {
				g.Hold("a")
			},
			wantErr:   msgTimeout,
			wantAfter: 10 * time.Second,
			wantMsgs:  []string{"a"},
		},
		{
			name: "late_hold",
			run: func(g *shutdown.Grace, _ chan<- os.Signal) {
				time.Sleep(1900 * time.Millisecond)
				g.Hold("a")
			},
			wantErr:   msgTimeout,
			wantAfter: 10 * time.Second,
			wantMsgs:  []string{"a"},
		},
		{
			name: "short_hold_has_no_message",
			run: func(g *shutdown.Grace, _ chan<- os.Signal) {
				release := g.Hold("a")
				time.Sleep(400 * time.Millisecond)
				release()
			},
			wantErr:   msgTimeout,
			wantAfter: 2400 * time.Millisecond,
		},
		{
			name: "released",
			run: func(g *shutdown.Grace, _ chan<- os.Signal) {
				release := g.Hold("a")
				time.Sleep(5 * time.Second)
				release()
				time.Sleep(time.Second)
				release() // Does nothing.
			},
			wantErr:   msgTimeout,
			wantAfter: 7 * time.Second,
			wantMsgs:  []string{"a"},
		},
		{
			name: "released_near_limit",
			run: func(g *shutdown.Grace, _ chan<- os.Signal) {
				release := g.Hold("a")
				time.Sleep(9 * time.Second)
				release()
			},
			wantErr:   msgTimeout,
			wantAfter: 10 * time.Second,
			wantMsgs:  []string{"a"},
		},
		{
			name: "several_holds",
			run: func(g *shutdown.Grace, _ chan<- os.Signal) {
				releaseA, releaseB, releaseA2 := g.Hold("a"), g.Hold("b"), g.Hold("a")
				time.Sleep(3 * time.Second)
				releaseA()
				releaseA2()
				time.Sleep(time.Second)
				releaseB()
			},
			wantErr:   msgTimeout,
			wantAfter: 6 * time.Second,
			wantMsgs:  []string{"a", "b"},
		},
		{
			name: "second_interrupt",
			run: func(g *shutdown.Grace, force chan<- os.Signal) {
				g.Hold("a")
				time.Sleep(time.Second)
				force <- os.Interrupt
			},
			wantErr:   msgForced,
			wantAfter: time.Second,
			wantMsgs:  []string{"a"},
		},
		{
			name: "second_interrupt_no_hold",
			run: func(_ *shutdown.Grace, force chan<- os.Signal) {
				force <- os.Interrupt
			},
			wantErr: msgForced,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := shutdown.New()
				msgCh := make(chan string, 10)
				g.SetNotify(func(msg string) { msgCh <- msg })
				// What was held and released before the interrupt doesn't matter.
				g.Hold("before")()
				time.Sleep(time.Minute)

				force := make(chan os.Signal, 1)
				if tc.run != nil {
					go tc.run(g, force)
				}
				start := time.Now()
				err := g.Wait(force)
				require.EqualError(t, err, tc.wantErr)
				require.Equal(t, tc.wantAfter, time.Since(start))
				synctest.Wait()
				close(msgCh)
				var msgs []string
				for msg := range msgCh {
					msgs = append(msgs, msg)
				}
				require.ElementsMatch(t, tc.wantMsgs, msgs)
			})
		})
	}
}

// TestGrace_HeldBefore verifies that a hold from before the interrupt counts, and
// that its message is due only after the interrupt.
func TestGrace_HeldBefore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := shutdown.New()
		shownAt := make(chan time.Time, 1)
		g.SetNotify(func(string) { shownAt <- time.Now() })
		g.Hold("a")
		time.Sleep(time.Minute)

		start := time.Now()
		require.EqualError(t, g.Wait(nil), msgTimeout)
		require.Equal(t, 10*time.Second, time.Since(start))
		require.Equal(t, 500*time.Millisecond, (<-shownAt).Sub(start))
	})
}

// TestGrace_ReleaseWaitsForMessage verifies that release doesn't return while the
// message is being shown, so that the command's own output comes after it.
func TestGrace_ReleaseWaitsForMessage(t *testing.T) {
	g := shutdown.New()
	showing, finish := make(chan struct{}), make(chan struct{})
	g.SetNotify(func(string) {
		close(showing)
		<-finish
	})
	release := g.Hold("a")
	force := make(chan os.Signal, 1)
	waited := make(chan error, 1)
	go func() { waited <- g.Wait(force) }()

	<-showing
	released := make(chan struct{})
	go func() {
		release()
		close(released)
	}()
	select {
	case <-released:
		t.Fatal("released while the message was being shown")
	case <-time.After(50 * time.Millisecond):
	}
	close(finish)
	<-released
	force <- os.Interrupt
	require.EqualError(t, <-waited, msgForced)
}

// TestGrace_LateNotify verifies that a message is shown even if SetNotify is called
// only once Wait is waiting.
func TestGrace_LateNotify(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := shutdown.New()
		g.Hold("a")
		shown := make(chan string, 1)
		go func() {
			time.Sleep(time.Second)
			g.SetNotify(func(msg string) { shown <- msg })
		}()
		require.EqualError(t, g.Wait(nil), msgTimeout)
		require.Len(t, shown, 1)
	})
}

// TestGrace_BlockedMessage verifies that the limit holds even if the message can't be
// shown, as when the terminal's output is paused.
func TestGrace_BlockedMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := shutdown.New()
		unblock := make(chan struct{})
		defer close(unblock)
		g.SetNotify(func(string) { <-unblock })
		g.Hold("a")
		start := time.Now()
		require.EqualError(t, g.Wait(nil), msgTimeout)
		require.Equal(t, 10*time.Second, time.Since(start))
	})
}

func TestGrace_Nil(_ *testing.T) {
	var g *shutdown.Grace
	g.SetNotify(nil)
	release := g.Hold("a")
	release()
	release()
	_, stop := g.Extend(context.Background(), time.Second, "a")
	stop()
}

// TestGrace_Extend tests how long the context that Extend returns lives on.
func TestGrace_Extend(t *testing.T) {
	const limit = 8 * time.Second
	type key struct{}
	setup := func(ctx context.Context) (
		g *shutdown.Grace, parent, extended context.Context, cancel context.CancelFunc, stop func(),
	) {
		g = shutdown.New()
		parent, cancel = context.WithCancel(context.WithValue(ctx, key{}, "val"))
		extended, stop = g.Extend(parent, limit, "a")
		return g, parent, extended, cancel, stop
	}

	t.Run("no_answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g, _, extended, cancel, stop := setup(t.Context())
			msgs := make(chan string, 1)
			g.SetNotify(func(msg string) { msgs <- msg })
			require.Equal(t, "val", extended.Value(key{}))

			start := time.Now()
			cancel()
			go func() {
				<-extended.Done()
				stop()
			}()
			// After the hold, there are another 2 seconds.
			require.EqualError(t, g.Wait(nil), msgTimeout)
			require.Equal(t, 10*time.Second, time.Since(start))
			require.ErrorIs(t, extended.Err(), context.Canceled)
			require.Equal(t, "a", <-msgs)
		})
	})

	t.Run("limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, _, extended, cancel, stop := setup(t.Context())
			defer stop()
			time.Sleep(time.Minute)
			require.NoError(t, extended.Err())
			start := time.Now()
			cancel()
			<-extended.Done()
			require.Equal(t, limit, time.Since(start))
		})
	})

	t.Run("answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g, _, extended, cancel, stop := setup(t.Context())
			start := time.Now()
			cancel()
			go func() {
				time.Sleep(3 * time.Second)
				require.NoError(t, extended.Err())
				stop()
			}()
			require.EqualError(t, g.Wait(nil), msgTimeout)
			require.Equal(t, 5*time.Second, time.Since(start))
		})
	})

	t.Run("stop_twice", func(t *testing.T) {
		_, _, extended, cancel, stop := setup(t.Context())
		defer cancel()
		stop()
		stop()
		require.ErrorIs(t, extended.Err(), context.Canceled)
	})

	t.Run("stop_waits_for_message", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g, _, _, cancel, stop := setup(t.Context())
			g.SetNotify(func(string) { time.Sleep(time.Second) })
			waited := make(chan error)
			go func() { waited <- g.Wait(nil) }()
			start := time.Now()
			cancel()
			time.Sleep(600 * time.Millisecond) // The message is being shown since 500ms.
			stop()
			require.Equal(t, 1500*time.Millisecond, time.Since(start))
			require.EqualError(t, <-waited, msgTimeout)
		})
	})

	t.Run("deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancelCtx := context.WithTimeout(t.Context(), time.Second)
			defer cancelCtx()
			_, parent, extended, _, stop := setup(ctx)
			start := time.Now()
			<-extended.Done()
			require.Equal(t, time.Second, time.Since(start))
			require.ErrorIs(t, extended.Err(), context.DeadlineExceeded)
			synctest.Wait() // The two timers fire in any order.
			require.ErrorIs(t, parent.Err(), context.DeadlineExceeded)
			stop()
			require.Equal(t, time.Second, time.Since(start))
		})
	})

	t.Run("deadline_after_cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancelCtx := context.WithTimeout(t.Context(), time.Second)
			defer cancelCtx()
			_, _, extended, cancel, stop := setup(ctx)
			defer stop()
			start := time.Now()
			cancel()
			<-extended.Done()
			require.Equal(t, time.Second, time.Since(start))
		})
	})
}

func TestGrace_OnInterrupt(t *testing.T) {
	var none *shutdown.Grace
	none.OnInterrupt(func() { require.Fail(t, "never interrupted") })()

	synctest.Test(t, func(t *testing.T) {
		g := shutdown.New()
		var calls, stoppedCalls atomic.Int32
		stop := g.OnInterrupt(func() { calls.Add(1) })
		g.OnInterrupt(func() { stoppedCalls.Add(1) })()
		synctest.Wait()
		require.Zero(t, calls.Load())

		require.Error(t, g.Wait(nil))
		synctest.Wait()
		require.Equal(t, int32(1), calls.Load())
		require.Zero(t, stoppedCalls.Load())
		stop()
		stop() // It can be called again.

		// If sq is interrupted just before stop is called, fn has been called when stop returns.
		for range 100 {
			g, called := shutdown.New(), false
			stop = g.OnInterrupt(func() { called = true })
			exited := make(chan error, 1)
			go func() { exited <- g.Wait(nil) }()
			<-g.Interrupted()
			stop()
			require.True(t, called)
			require.Error(t, <-exited)
		}

		// If sq has been interrupted already, fn has been called when OnInterrupt returns.
		g.OnInterrupt(func() { calls.Add(1) })()
		require.Equal(t, int32(2), calls.Load())
	})
}

func TestGrace_Interrupted(t *testing.T) {
	var none *shutdown.Grace
	require.Nil(t, none.Interrupted())

	synctest.Test(t, func(t *testing.T) {
		g := shutdown.New()
		select {
		case <-g.Interrupted():
			require.Fail(t, "not interrupted yet")
		default:
		}
		go func() { <-g.Interrupted() }() // Otherwise, synctest reports a deadlock.
		require.Error(t, g.Wait(nil))
	})
}
