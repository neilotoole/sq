package versioncheck

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/neilotoole/sq/testh/tu"
)

// sessionChecker returns a Checker with a temp cache dir, the clock at
// *now, and fetch.
func sessionChecker(t *testing.T, now *time.Time, fetch func(context.Context) (string, error)) *Checker {
	t.Helper()
	return &Checker{
		CacheDir: tu.TempDir(t),
		Now:      func() time.Time { return *now },
		Fetch:    fetch,
	}
}

// waitStarted waits for a fake fetch to close started, and fails the test if
// that doesn't happen.
func waitStarted(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		require.Fail(t, "lookup didn't start")
	}
}

// offlineFetch fails as a fetch does without connectivity.
func offlineFetch(context.Context) (string, error) {
	return "", errors.New("offline")
}

func TestSession_freshCache(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	fetch, calls := countingFetch("9.9.9")
	c := sessionChecker(t, &now, fetch)
	require.NoError(t, writeCache(c.CacheDir, cacheEntry{LatestVersion: "v0.60.0", CheckedAt: now.Add(-time.Hour)}))

	// A fresh cache means no request, and a notice for a newer release.
	require.Equal(t, "v0.60.0", c.Start(ctx, "v0.50.0").Finish(ctx, ExitGrace))
	require.Equal(t, 0, calls())

	entry, ok := readCache(c.CacheDir)
	require.True(t, ok)
	require.Equal(t, "v0.60.0", entry.NotifiedVersion)
	require.Equal(t, now, entry.NotifiedAt)

	// No second notice for the same release within noticeInterval.
	now = now.Add(time.Hour)
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, ExitGrace))
	require.Equal(t, 0, calls())

	// A newer release gets a notice right away.
	require.NoError(t, writeCache(c.CacheDir, cacheEntry{
		LatestVersion: "v0.61.0", CheckedAt: now,
		NotifiedVersion: entry.NotifiedVersion, NotifiedAt: entry.NotifiedAt,
	}))
	require.Equal(t, "v0.61.0", c.Start(ctx, "v0.50.0").Finish(ctx, ExitGrace))
	require.Equal(t, 0, calls())
}

func TestSession_noticeInterval(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	fetch, _ := countingFetch("0.60.0")
	c := sessionChecker(t, &now, fetch)
	require.NoError(t, writeCache(c.CacheDir, cacheEntry{LatestVersion: "v0.60.0", CheckedAt: now}))

	require.Equal(t, "v0.60.0", c.Start(ctx, "v0.50.0").Finish(ctx, ExitGrace))

	now = now.Add(noticeInterval - time.Minute)
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, ExitGrace))

	// After noticeInterval the cache is stale too, so this run looks up the
	// latest release again, and then repeats the notice.
	now = now.Add(time.Minute)
	require.Equal(t, "v0.60.0", c.Start(ctx, "v0.50.0").Finish(ctx, ExitGrace))
}

func TestSession_staleCache(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	fetch, calls := countingFetch("0.60.0")
	c := sessionChecker(t, &now, fetch)
	require.NoError(t, writeCache(c.CacheDir, cacheEntry{
		LatestVersion: "v0.55.0", CheckedAt: now.Add(-CheckInterval),
		NotifiedVersion: "v0.55.0", NotifiedAt: now.Add(-time.Hour),
	}))

	require.Equal(t, "v0.60.0", c.Start(ctx, "v0.50.0").Finish(ctx, time.Second))
	require.Equal(t, 1, calls())

	entry, ok := readCache(c.CacheDir)
	require.True(t, ok)
	require.Equal(t, now, entry.CheckedAt)
	require.Equal(t, "v0.60.0", entry.LatestVersion)
	require.Equal(t, "v0.60.0", entry.NotifiedVersion)
}

func TestSession_failedFetchLimit(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	c := sessionChecker(t, &now, func(ctx context.Context) (string, error) {
		calls.Add(1)
		return offlineFetch(ctx)
	})

	// A failed lookup counts, so a second command that day makes no request.
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, time.Second))
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, time.Second))
	require.Equal(t, int32(1), calls.Load())

	// An upgrade allows one more lookup that day.
	require.Empty(t, c.Start(ctx, "v0.51.0").Finish(ctx, time.Second))
	require.Empty(t, c.Start(ctx, "v0.51.0").Finish(ctx, time.Second))
	require.Equal(t, int32(2), calls.Load())

	now = now.Add(CheckInterval)
	require.Empty(t, c.Start(ctx, "v0.51.0").Finish(ctx, time.Second))
	require.Equal(t, int32(3), calls.Load())
}

func TestSession_noCacheDir(t *testing.T) {
	t.Parallel()

	// Without a cache, the limit can't be enforced, so there's no request.
	ctx := context.Background()
	fetch, calls := countingFetch("0.60.0")
	c := &Checker{Fetch: fetch}
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, time.Second))
	require.Equal(t, 0, calls())
}

func TestSession_unwritableCache(t *testing.T) {
	t.Parallel()
	tu.SkipWindows(t, "a read-only dir doesn't block writes on Windows")
	tu.SkipIf(t, os.Geteuid() == 0, "root can write to a read-only dir")

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	fetch, calls := countingFetch("0.60.0")
	c := sessionChecker(t, &now, fetch)
	require.NoError(t, writeCache(c.CacheDir, cacheEntry{LatestVersion: "v0.60.0", CheckedAt: now}))
	require.NoError(t, os.Chmod(c.CacheDir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(c.CacheDir, 0o700) })

	// The notice can't be recorded, so it would show after every command.
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, ExitGrace))

	// The same goes for the lookup, once it's due.
	now = now.Add(CheckInterval)
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, time.Second))
	require.Equal(t, 0, calls())

	require.NoError(t, os.Chmod(c.CacheDir, 0o700))
	require.Equal(t, "v0.60.0", c.Start(ctx, "v0.50.0").Finish(ctx, time.Second))
}

func TestSession_fetchKeepsNoticeState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	fetch, _ := countingFetch("0.60.0")
	c := sessionChecker(t, &now, fetch)
	notifiedAt := now.Add(-time.Hour)
	require.NoError(t, writeCache(c.CacheDir, cacheEntry{
		LatestVersion: "v0.60.0", CheckedAt: now.Add(-CheckInterval),
		NotifiedVersion: "v0.60.0", NotifiedAt: notifiedAt,
	}))

	// The lookup refreshes the cache, but the notice was shown an hour ago.
	require.Empty(t, c.Start(ctx, "v0.50.0").Finish(ctx, time.Second))

	entry, ok := readCache(c.CacheDir)
	require.True(t, ok)
	require.Equal(t, now, entry.CheckedAt)
	require.Equal(t, notifiedAt, entry.NotifiedAt)
}

func TestSession_noNotice(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	testCases := []struct {
		name    string
		entry   *cacheEntry
		version string
	}{
		{name: "no_cache", version: "v0.50.0"},
		{name: "same", entry: &cacheEntry{LatestVersion: "v0.50.0", CheckedAt: now}, version: "v0.50.0"},
		{name: "older", entry: &cacheEntry{LatestVersion: "v0.49.0", CheckedAt: now}, version: "v0.50.0"},
		{name: "prerelease", entry: &cacheEntry{LatestVersion: "v0.60.0-rc1", CheckedAt: now}, version: "v0.50.0"},
		{name: "dev_build", entry: &cacheEntry{LatestVersion: "v0.50.0", CheckedAt: now}, version: "v0.50.0-7-gabc1234"},
		{
			name:    "before_upgrade",
			entry:   &cacheEntry{LatestVersion: "v0.49.0", CheckedAt: now, CheckedBy: "v0.49.0"},
			version: "v0.50.0",
		},
		{
			name:    "formula_lags",
			entry:   &cacheEntry{LatestVersion: "v0.49.0", CheckedAt: now, CheckedBy: "v0.50.0"},
			version: "v0.50.0",
		},
		{
			name:    "too_old",
			entry:   &cacheEntry{LatestVersion: "v0.60.0", CheckedAt: now.Add(-maxCacheAge)},
			version: "v0.50.0",
		},
		{
			name:    "future",
			entry:   &cacheEntry{LatestVersion: "v0.60.0", CheckedAt: now.Add(time.Hour)},
			version: "v0.50.0",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := sessionChecker(t, &now, offlineFetch)
			if tc.entry != nil {
				require.NoError(t, writeCache(c.CacheDir, *tc.entry))
			}
			require.Empty(t, c.Start(ctx, tc.version).Finish(ctx, time.Second))
		})
	}
}

func TestSession_slowFetch(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	started := make(chan struct{})
	c := sessionChecker(t, &now, func(ctx context.Context) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	})

	s := c.Start(ctx, "v0.50.0")
	waitStarted(t, started)

	const grace = 50 * time.Millisecond
	begin := time.Now()
	require.Empty(t, s.Finish(ctx, grace))
	elapsed := time.Since(begin)
	require.GreaterOrEqual(t, elapsed, grace)
	require.Less(t, elapsed, grace+time.Second)
}

func TestSession_stop(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	started := make(chan struct{})
	c := sessionChecker(t, &now, func(ctx context.Context) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	})
	require.NoError(t, writeCache(c.CacheDir, cacheEntry{LatestVersion: "v0.60.0", CheckedAt: now.Add(-CheckInterval)}))

	// Stop ends the lookup without a notice, so the notice isn't recorded.
	s := c.Start(ctx, "v0.50.0")
	waitStarted(t, started)
	s.Stop()

	entry, ok := readCache(c.CacheDir)
	require.True(t, ok)
	require.Empty(t, entry.NotifiedVersion)
}

func TestSession_nil(t *testing.T) {
	t.Parallel()

	var c *Checker
	s := c.Start(context.Background(), "v0.50.0")
	require.Nil(t, s)
	require.Empty(t, s.Finish(context.Background(), ExitGrace))
	s.Stop()
}
