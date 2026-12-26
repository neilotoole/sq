package mdcache

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/oncecache"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// TestGetPair_canceledPeerReturnsCause verifies that when one fetch of a pair
// fails and cancels the other, the other fetch isn't left cached as failed,
// even if its error is the very error that canceled it. A fetch can return
// context.Cause directly, and the cause of the cancellation is the first
// fetch's error, so the two errors are identical: comparing them can't tell
// which fetch failed first. See #1563.
func TestGetPair_canceledPeerReturnsCause(t *testing.T) {
	for _, failFirst := range []string{"left", "right"} {
		t.Run("fail_"+failFirst, func(t *testing.T) {
			ctx := context.Background()
			failErr := errz.New("the real failure")
			peer := "right"
			if failFirst == "right" {
				peer = "left"
			}

			var peerCalls atomic.Int32
			c := newOnceCache(func(ctx context.Context, key string) (int, error) {
				if key == failFirst {
					return 0, failErr
				}
				if peerCalls.Add(1) == 1 {
					<-ctx.Done()
					return 0, context.Cause(ctx)
				}
				return 7, nil
			}, "test")

			_, _, err := getPair(ctx, c, "left", "right")
			require.ErrorIs(t, err, failErr)

			v, err := c.Get(ctx, peer)
			require.NoError(t, err, "the canceled fetch must not stay cached as failed")
			require.Equal(t, 7, v)
			require.Equal(t, int32(2), peerCalls.Load())
		})
	}
}

// TestGetPair_bothFailBeforeCancel verifies that when both fetches fail on
// their own, before either failure cancels the other, only the failure that
// getPair returns stays cached, and a later fetch of the other key retries it.
// sq diff --data relies on that retry when it gets each side's metadata.
func TestGetPair_bothFailBeforeCancel(t *testing.T) {
	ctx := context.Background()
	keys := []string{"left", "right"}
	errs := map[string]error{"left": errz.New("left failed"), "right": errz.New("right failed")}

	var fail atomic.Bool
	fail.Store(true)
	fetch := func(_ context.Context, key string) (int, error) {
		if fail.Load() {
			return 0, errs[key]
		}
		return len(key), nil
	}

	// Neither fetch returns to getPair, which is what cancels the other, until
	// dropCtxDoneFill has run for both.
	filled := make(chan struct{}, len(keys))
	bothFilled := make(chan struct{})
	go func() {
		for range keys {
			<-filled
		}
		close(bothFilled)
	}()
	var timedOut atomic.Bool
	c := oncecache.New[string, int](
		fetch,
		oncecache.OnFill(func(ctx context.Context, key string, val int, err error) {
			dropCtxDoneFill(ctx, key, val, err)
			if !fail.Load() {
				return
			}
			filled <- struct{}{}
			select {
			case <-bothFilled:
			case <-time.After(10 * time.Second):
				timedOut.Store(true)
			}
		}),
	)

	_, _, err := getPair(ctx, c, keys[0], keys[1])
	require.False(t, timedOut.Load(), "both fetches didn't fail")
	first, other := keys[0], keys[1]
	if errors.Is(err, errs[other]) {
		first, other = other, first
	}
	require.ErrorIs(t, err, errs[first])
	require.True(t, c.Has(first), "the returned failure stays cached")
	require.False(t, c.Has(other), "the other failure must not stay cached")

	fail.Store(false)
	_, err = c.Get(ctx, first)
	require.ErrorIs(t, err, errs[first])
	v, err := c.Get(ctx, other)
	require.NoError(t, err)
	require.Equal(t, len(other), v)
}

// TestGetPair_keepsRefetchedPeer verifies that if the canceled peer's key is
// fetched again before getPair returns, getPair doesn't remove the new entry.
func TestGetPair_keepsRefetchedPeer(t *testing.T) {
	for _, failFirst := range []string{"left", "right"} {
		t.Run(failFirst+"_fails_first", func(t *testing.T) {
			ctx := context.Background()
			failErr := errz.New("the real failure")
			peer := "right"
			if failFirst == "right" {
				peer = "left"
			}

			var peerCalls atomic.Int32
			fetch := func(ctx context.Context, key string) (int, error) {
				if key == failFirst {
					return 0, failErr
				}
				if peerCalls.Add(1) > 1 {
					return 7, nil
				}
				select {
				case <-ctx.Done():
					return 0, context.Cause(ctx)
				case <-time.After(10 * time.Second):
					return 0, errz.New("test fetch was never canceled")
				}
			}

			// When the canceled peer's entry is removed, another caller fetches
			// the key again. That must happen in dropCtxDoneFill, so before
			// getPair gets the peer's error.
			var refetched, refetchedInFill bool
			var refetchVal int
			var refetchErr error
			c := oncecache.New[string, int](
				fetch,
				oncecache.OnFill(func(fillCtx context.Context, key string, val int, err error) {
					dropCtxDoneFill(fillCtx, key, val, err)
					if key == peer && err != nil {
						refetchedInFill = refetched
					}
				}),
				oncecache.OnEvict(func(evictCtx context.Context, key string, _ int, err error) {
					if key == peer && err != nil {
						refetched = true
						refetchVal, refetchErr = oncecache.FromContext[string, int](evictCtx).Get(ctx, key)
					}
				}),
			)

			_, _, err := getPair(ctx, c, "left", "right")
			require.ErrorIs(t, err, failErr)
			require.True(t, refetchedInFill, "dropCtxDoneFill must remove the canceled peer's entry")
			require.NoError(t, refetchErr)
			require.Equal(t, 7, refetchVal)
			require.True(t, c.Has(peer), "the new entry must stay cached")

			v, err := c.Get(ctx, peer)
			require.NoError(t, err)
			require.Equal(t, 7, v)
			require.Equal(t, int32(2), peerCalls.Load(), "the peer isn't fetched a third time")
		})
	}
}

// blockingFetcher is a fetch func for tests. While block is set, a fetch
// signals entered, then waits until its ctx ends, or until release is closed,
// in which case it fails with errReal.
type blockingFetcher struct {
	block   atomic.Bool
	calls   atomic.Int32
	entered chan string
	release chan struct{}
}

var errReal = errz.New("the real failure")

func newBlockingFetcher() *blockingFetcher {
	return &blockingFetcher{entered: make(chan string, 2), release: make(chan struct{})}
}

func (f *blockingFetcher) fetch(ctx context.Context, key string) (int, error) {
	f.calls.Add(1)
	if !f.block.Load() {
		return len(key), nil
	}
	f.entered <- key
	select {
	case <-ctx.Done():
		return 0, context.Cause(ctx)
	case <-f.release:
		return 0, errReal
	case <-time.After(10 * time.Second):
		return 0, errz.New("test fetch was never released")
	}
}

// cancelOnEntered starts a goroutine that calls cancel once n fetches have
// entered. If they haven't within 10s, it calls cancel anyway, so the test
// doesn't hang, and the returned func, called from the test goroutine, fails
// the test.
func (f *blockingFetcher) cancelOnEntered(n int, cancel context.CancelFunc) (requireEntered func(t *testing.T)) {
	timedOut := make(chan bool, 1)
	go func() {
		defer cancel()
		timeout := time.After(10 * time.Second)
		for range n {
			select {
			case <-f.entered:
			case <-timeout:
				timedOut <- true
				return
			}
		}
		timedOut <- false
	}()
	return func(t *testing.T) {
		t.Helper()
		require.False(t, <-timedOut, "%d fetches didn't start", n)
	}
}

// TestOnceCache_ctxDoneNotCached verifies that a fetch that fails after its
// ctx ends isn't kept in the cache, so that a later call with a live ctx
// fetches again, and that a real failure is kept, even when a caller whose
// ctx has ended is the one that gets it. See #1675.
func TestOnceCache_ctxDoneNotCached(t *testing.T) {
	t.Run("single", func(t *testing.T) {
		f := newBlockingFetcher()
		c := newOnceCache(f.fetch, "test")
		f.block.Store(true)

		ctx, cancel := context.WithCancel(context.Background())
		requireEntered := f.cancelOnEntered(1, cancel)
		_, err := c.Get(ctx, "left")
		requireEntered(t)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, c.Has("left"), "left must not stay cached as failed")

		f.block.Store(false)
		v, err := c.Get(context.Background(), "left")
		require.NoError(t, err)
		require.Equal(t, 4, v)
		require.Equal(t, int32(2), f.calls.Load())
	})

	t.Run("pair_neither_cached", func(t *testing.T) {
		f := newBlockingFetcher()
		c := newOnceCache(f.fetch, "test")
		f.block.Store(true)

		ctx, cancel := context.WithCancel(context.Background())
		requireEntered := f.cancelOnEntered(2, cancel)
		_, _, err := getPair(ctx, c, "left", "right")
		requireEntered(t)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, c.Has("left"), "left must not stay cached as failed")
		require.False(t, c.Has("right"), "right must not stay cached as failed")

		f.block.Store(false)
		v1, v2, err := getPair(context.Background(), c, "left", "right")
		require.NoError(t, err)
		require.Equal(t, 4, v1)
		require.Equal(t, 5, v2)
		require.Equal(t, int32(4), f.calls.Load())
	})

	t.Run("pair_one_cached", func(t *testing.T) {
		f := newBlockingFetcher()
		c := newOnceCache(f.fetch, "test")
		v, err := c.Get(context.Background(), "left")
		require.NoError(t, err)
		require.Equal(t, 4, v)

		f.block.Store(true)
		ctx, cancel := context.WithCancel(context.Background())
		requireEntered := f.cancelOnEntered(1, cancel)
		_, _, err = getPair(ctx, c, "left", "right")
		requireEntered(t)
		require.ErrorIs(t, err, context.Canceled)
		require.True(t, c.Has("left"), "left's value stays cached")
		require.False(t, c.Has("right"), "right must not stay cached as failed")

		f.block.Store(false)
		v1, v2, err := getPair(context.Background(), c, "left", "right")
		require.NoError(t, err)
		require.Equal(t, 4, v1)
		require.Equal(t, 5, v2)
		require.Equal(t, int32(3), f.calls.Load(), "left isn't fetched again")
	})

	t.Run("real_error_hit_by_done_ctx", func(t *testing.T) {
		f := newBlockingFetcher()
		c := newOnceCache(f.fetch, "test")
		f.block.Store(true)
		close(f.release)

		_, err := c.Get(context.Background(), "left")
		require.ErrorIs(t, err, errReal)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = c.Get(ctx, "left")
		require.ErrorIs(t, err, errReal)
		require.True(t, c.Has("left"), "a real failure stays cached")
		require.Equal(t, int32(1), f.calls.Load())
	})

	t.Run("real_error_waited_on_by_done_ctx", func(t *testing.T) {
		f := newBlockingFetcher()
		c := newOnceCache(f.fetch, "test")
		f.block.Store(true)

		// The fill runs with a live ctx. Another caller, whose ctx has
		// ended, either waits on it or gets the result once it's cached:
		// the test can't make sure which, but neither may drop the entry.
		ownerErr := make(chan error, 1)
		go func() {
			_, err := c.Get(context.Background(), "left")
			ownerErr <- err
		}()
		select {
		case <-f.entered:
		case <-time.After(10 * time.Second):
			t.Fatal("fetch didn't start")
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		waiterErr := make(chan error, 1)
		go func() {
			_, err := c.Get(ctx, "left")
			waiterErr <- err
		}()
		close(f.release)

		require.ErrorIs(t, <-ownerErr, errReal)
		require.ErrorIs(t, <-waiterErr, errReal)
		require.True(t, c.Has("left"), "a real failure stays cached")
		require.Equal(t, int32(1), f.calls.Load())
	})
}
