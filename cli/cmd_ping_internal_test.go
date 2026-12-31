package cli

import (
	"bytes"
	"context"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// pingGoroutineLives reports whether pingSource's spawned send goroutine
// is currently alive, by scanning a full stack dump for its closure frame
// ("pingSource.func"). This targets that specific goroutine rather than
// comparing runtime.NumGoroutine to a baseline, which other parallel
// tests' background goroutines would make flaky. The "pingSource.func"
// marker matches only the spawned closure, not this helper's own frame.
func pingGoroutineLives() bool {
	// Grow the buffer until the full dump fits: runtime.Stack truncates
	// silently at len(buf), and a truncated tail could drop the frame we
	// look for (a false negative that would mask a real leak).
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return bytes.Contains(buf[:n], []byte("pingSource.func"))
		}
		buf = make([]byte, 2*len(buf))
	}
}

// fakePingProvider returns drvr for any source type.
type fakePingProvider struct{ drvr driver.Driver }

func (p fakePingProvider) DriverFor(drivertype.Type) (driver.Driver, error) {
	return p.drvr, nil
}

// fakePingDriver implements driver.Driver but overrides only Ping;
// pingSource calls nothing else on the driver. Other methods panic via
// the embedded nil interface if ever reached.
type fakePingDriver struct {
	driver.Driver
	pingFn func(ctx context.Context, src *source.Source, mode driver.AccessMode) error
}

func (d *fakePingDriver) Ping(ctx context.Context, src *source.Source, mode driver.AccessMode) error {
	return d.pingFn(ctx, src, mode)
}

// TestPingSource_TimeoutDoesNotLeakGoroutine pins the buffered-doneCh
// fix: when a ping times out, pingSource returns via ctx.Done() with no
// receiver left for doneCh, so the ping goroutine must still be able to
// complete its send (doneCh is buffered, size 1) and exit. An unbuffered
// doneCh would block that send forever, leaking the goroutine.
func TestPingSource_TimeoutDoesNotLeakGoroutine(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	releaseFn := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseFn) // Unblock Ping even if an assertion fails early.

	drvr := &fakePingDriver{
		pingFn: func(_ context.Context, _ *source.Source, _ driver.AccessMode) error {
			<-release // Block well past the ping timeout.
			return nil
		},
	}
	dp := fakePingProvider{drvr: drvr}
	src := &source.Source{
		Handle: "@p",
		// No placeholders: ResolveSourceSecrets is a no-op.
		Location: location.Parse(drivertype.SQLite, "sqlite3:///tmp/sq_ping_leak_test.db"),
	}
	resultCh := make(chan pingResult, 1)

	pingSource(context.Background(), dp, nil, nil, src, 20*time.Millisecond, resultCh)

	res := <-resultCh
	require.ErrorIs(t, res.err, context.DeadlineExceeded,
		"timeout path must return a deadline error")
	require.True(t, pingGoroutineLives(),
		"ping goroutine should still be blocked in Ping at this point")

	// Release Ping; with a buffered doneCh its send completes and the
	// goroutine exits. Poll a stack dump for that specific goroutine
	// (bare sleep loop, not require.Eventually, which spawns its own
	// goroutines).
	releaseFn()
	deadline := time.Now().Add(3 * time.Second)
	for pingGoroutineLives() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	require.False(t, pingGoroutineLives(),
		"ping goroutine must exit after Ping returns; if it doesn't, doneCh blocked the send (leak)")
}

// TestPingSource_Duration verifies that a ping's duration is the ping timeout
// only if the ping timeout ended it, and not a deadline of the parent ctx or
// the driver's own timeout, whichever of the driver and pingSource notices that
// ctx is done first.
func TestPingSource_Duration(t *testing.T) {
	const short, long = 20 * time.Millisecond, time.Minute

	// check verifies that each ping takes exactly short.
	check := func(t *testing.T, timeout, parentTimeout, driverTimeout time.Duration) {
		t.Helper()
		drvr := &fakePingDriver{
			pingFn: func(ctx context.Context, _ *source.Source, _ driver.AccessMode) error {
				ctx, cancel := context.WithTimeout(ctx, driverTimeout)
				defer cancel()
				<-ctx.Done()
				return ctx.Err()
			},
		}
		src := &source.Source{
			Handle: "@p", Location: location.Parse(drivertype.SQLite, "sqlite3:///p.db"),
		}

		// pingSource can get the timeout from ctx or from the driver, so
		// run it repeatedly.
		for range 20 {
			ctx, cancel := context.WithTimeout(t.Context(), parentTimeout)
			resultCh := make(chan pingResult, 1)
			pingSource(ctx, fakePingProvider{drvr: drvr}, nil, nil, src, timeout, resultCh)
			cancel()

			res := <-resultCh
			require.ErrorIs(t, res.err, context.DeadlineExceeded)
			require.Equal(t, short, res.duration)
		}
	}

	// This uses the real clock, because the time taken is never exactly the
	// ping timeout on it. So it shows that the duration isn't measured.
	t.Run("ping_timeout", func(t *testing.T) {
		check(t, short, long, long)
	})

	// In these, the duration is measured, so they use a fake clock.
	testCases := []struct {
		name          string
		timeout       time.Duration
		parentTimeout time.Duration
		driverTimeout time.Duration
	}{
		{name: "parent_deadline", timeout: long, parentTimeout: short, driverTimeout: long},
		{name: "driver_timeout", timeout: long, parentTimeout: long, driverTimeout: short},
		{name: "no_ping_timeout", parentTimeout: short, driverTimeout: long},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				check(t, tc.timeout, tc.parentTimeout, tc.driverTimeout)
			})
		})
	}
}
