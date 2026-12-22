package mdcache

import (
	"context"
	"sync/atomic"
	"testing"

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
			c := oncecache.New[string, int](func(ctx context.Context, key string) (int, error) {
				if key == failFirst {
					return 0, failErr
				}
				if peerCalls.Add(1) == 1 {
					<-ctx.Done()
					return 0, context.Cause(ctx)
				}
				return 7, nil
			})

			_, _, err := getPair(ctx, c, "left", "right")
			require.ErrorIs(t, err, failErr)

			v, err := c.Get(ctx, peer)
			require.NoError(t, err, "the canceled fetch must not stay cached as failed")
			require.Equal(t, 7, v)
			require.Equal(t, int32(2), peerCalls.Load())
		})
	}
}
