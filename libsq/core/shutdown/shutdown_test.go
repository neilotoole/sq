package shutdown_test

import (
	"os"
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
