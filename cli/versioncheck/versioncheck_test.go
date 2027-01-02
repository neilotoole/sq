package versioncheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/testh/tu"
)

func TestVersionFromBrewFormula(t *testing.T) {
	f, err := os.ReadFile(filepath.Join("testdata", "sq-0.20.0.rb"))
	require.NoError(t, err)

	vers, err := versionFromBrewFormula(f)
	require.NoError(t, err)
	require.Equal(t, "0.20.0", vers)
}

func TestVersionFromBrewFormula_URLBased(t *testing.T) {
	testCases := []struct {
		name    string
		input   string
		wantVer string
		wantErr bool
	}{
		{
			name: "homebrew-core_tar.gz_format",
			input: `class Sq < Formula
  desc "swiss-army knife for data"
  homepage "https://sq.io"
  url "https://github.com/neilotoole/sq/archive/refs/tags/v0.48.3.tar.gz"
  sha256 "abc123"
  license "MIT"

  bottle do
`,
			wantVer: "0.48.3",
		},
		{
			name: "homebrew-core_zip_format",
			input: `class Sq < Formula
  url "https://github.com/neilotoole/sq/archive/refs/tags/v1.2.3.zip"
  sha256 "abc123"

  bottle do
`,
			wantVer: "1.2.3",
		},
		{
			name: "invalid_semver_in_URL",
			input: `class Sq < Formula
  url "https://github.com/neilotoole/sq/archive/refs/tags/vnotvalid.tar.gz"

  bottle do
`,
			wantErr: true,
		},
		{
			name: "explicit_version_before_url",
			input: `class Sq < Formula
  version "0.50.0"
  url "https://github.com/neilotoole/sq/archive/refs/tags/v0.48.3.tar.gz"

  bottle do
`,
			wantVer: "0.50.0",
		},
		{
			name: "explicit_version_after_url",
			input: `class Sq < Formula
  url "https://github.com/neilotoole/sq/archive/refs/tags/v0.48.3.tar.gz"
  version "0.50.0"

  bottle do
`,
			wantVer: "0.50.0",
		},
		{
			name: "unrecognized_extension_falls_through_to_explicit_version",
			input: `class Sq < Formula
  url "https://github.com/neilotoole/sq/archive/refs/tags/v1.0.0.tar.xz"
  version "0.48.11"

  bottle do
`,
			wantVer: "0.48.11",
		},
		{
			name: "no_version_found",
			input: `class Sq < Formula
  desc "swiss-army knife for data"

  bottle do
`,
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			vers, err := versionFromBrewFormula([]byte(tc.input))
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantVer, vers)
		})
	}
}

func TestFetchBrewVersion(t *testing.T) {
	tu.SkipNoNetwork(t)
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	latest, err := fetchBrewVersion(ctx)
	require.NoError(t, err)
	require.True(t, semver.IsValid("v"+latest))
}

func TestNormalizeVersion(t *testing.T) {
	t.Parallel()

	got, err := normalizeVersion("1.2.3")
	require.NoError(t, err)
	require.Equal(t, "v1.2.3", got)

	got, err = normalizeVersion("v1.2.3")
	require.NoError(t, err)
	require.Equal(t, "v1.2.3", got)

	for _, invalid := range []string{"", "not-a-version"} {
		_, err = normalizeVersion(invalid)
		require.Error(t, err)
	}
}

func TestReadCache_emptyDir(t *testing.T) {
	t.Parallel()

	_, ok := readCache("")
	require.False(t, ok)
}

func TestWriteCache_roundTrip(t *testing.T) {
	t.Parallel()

	cacheDir := tu.TempDir(t)
	require.NoError(t, writeCache(cacheDir, cacheEntry{
		LatestVersion: "v0.54.0",
		CheckedAt:     time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
	}))

	got, ok := readCache(cacheDir)
	require.True(t, ok)
	require.Equal(t, "v0.54.0", got.LatestVersion)
	require.Equal(t, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), got.CheckedAt)
}

// blockingFetch returns a fetch func that ignores ctx and blocks until the
// test ends, so that only the timeout branch of Checker.Latest can fire.
// A fetch that returned ctx.Err() on cancellation would race the timeout
// branch against the fetch-error branch.
func blockingFetch(t *testing.T) func(context.Context) (string, error) {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	return func(context.Context) (string, error) {
		<-release
		return "", errors.New("released")
	}
}

// countingFetch returns a fetch func that returns version, and a func that
// reports how many times it was called.
func countingFetch(version string) (fetch func(context.Context) (string, error), calls func() int) {
	var n atomic.Int32
	fetch = func(context.Context) (string, error) {
		n.Add(1)
		return version, nil
	}
	return fetch, func() int { return int(n.Load()) }
}

// testCurrent is the running version in tests.
const testCurrent = "v0.50.0"

func TestChecker_Latest(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	entry := func(age time.Duration) *cacheEntry {
		return &cacheEntry{LatestVersion: "v9.9.9", CheckedAt: now.Add(-age)}
	}
	fresh := entry(time.Hour)
	stale := entry(CheckInterval + time.Minute)
	old := entry(maxCacheAge + time.Minute)
	future := entry(-time.Hour)

	fetchOK := func(*testing.T) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return "0.60.0", nil }
	}
	fetchErr := func(*testing.T) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return "", errors.New("boom") }
	}
	fetchInvalid := func(*testing.T) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return "not-a-version", nil }
	}
	fetchFail := func(t *testing.T) func(context.Context) (string, error) {
		t.Helper()
		return func(context.Context) (string, error) {
			t.Error("unexpected fetch")
			return "", errors.New("unexpected fetch")
		}
	}

	testCases := []struct {
		name    string
		cache   *cacheEntry
		fetch   func(t *testing.T) func(context.Context) (string, error)
		mode    Mode
		timeout time.Duration
		want    string
		wantErr bool
	}{
		{name: "cache_only_fresh", mode: ModeCacheOnly, cache: fresh, fetch: fetchFail, want: "v9.9.9"},
		{name: "cache_only_stale", mode: ModeCacheOnly, cache: stale, fetch: fetchFail, want: "v9.9.9"},
		{name: "cache_only_old", mode: ModeCacheOnly, cache: old, fetch: fetchFail, want: ""},
		{name: "cache_only_future", mode: ModeCacheOnly, cache: future, fetch: fetchFail, want: ""},
		{name: "cache_only_none", mode: ModeCacheOnly, fetch: fetchFail, want: ""},

		{name: "cache_or_fetch_fresh", mode: ModeCacheOrFetch, cache: fresh, fetch: fetchFail, want: "v9.9.9"},
		{name: "cache_or_fetch_stale", mode: ModeCacheOrFetch, cache: stale, fetch: fetchOK, want: "v0.60.0"},
		{name: "cache_or_fetch_future", mode: ModeCacheOrFetch, cache: future, fetch: fetchOK, want: "v0.60.0"},
		{name: "cache_or_fetch_none", mode: ModeCacheOrFetch, fetch: fetchOK, want: "v0.60.0"},
		{name: "cache_or_fetch_error_stale", mode: ModeCacheOrFetch, cache: stale, fetch: fetchErr, want: "v9.9.9"},
		{name: "cache_or_fetch_error_old", mode: ModeCacheOrFetch, cache: old, fetch: fetchErr, want: ""},
		{
			name: "cache_or_fetch_timeout_stale", mode: ModeCacheOrFetch, cache: stale,
			fetch: blockingFetch, timeout: 10 * time.Millisecond, want: "v9.9.9",
		},
		{
			name: "cache_or_fetch_timeout_none", mode: ModeCacheOrFetch,
			fetch: blockingFetch, timeout: 10 * time.Millisecond, want: "",
		},

		{name: "fetch_fresh", mode: ModeFetch, cache: fresh, fetch: fetchOK, want: "v0.60.0"},
		{name: "fetch_error_fresh", mode: ModeFetch, cache: fresh, fetch: fetchErr, wantErr: true},
		{name: "fetch_error_none", mode: ModeFetch, fetch: fetchErr, wantErr: true},
		{name: "fetch_invalid_fresh", mode: ModeFetch, cache: fresh, fetch: fetchInvalid, wantErr: true},
		{name: "fetch_invalid_none", mode: ModeFetch, fetch: fetchInvalid, wantErr: true},
		{
			name: "fetch_timeout_fresh", mode: ModeFetch, cache: fresh,
			fetch: blockingFetch, timeout: 10 * time.Millisecond, wantErr: true,
		},
		{name: "unknown_mode", mode: Mode(99), cache: fresh, fetch: fetchFail, want: ""},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cacheDir := tu.TempDir(t)
			if tc.cache != nil {
				require.NoError(t, writeCache(cacheDir, *tc.cache))
			}

			timeout := tc.timeout
			if timeout == 0 {
				timeout = time.Second
			}

			c := &Checker{CacheDir: cacheDir, Fetch: tc.fetch(t), Now: func() time.Time { return now }}
			got, err := c.Latest(context.Background(), tc.mode, testCurrent, timeout)
			require.Equal(t, tc.wantErr, err != nil)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestChecker_Latest_throttle(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	recent := start.Add(-time.Hour)
	stale := start.Add(-CheckInterval - time.Hour)

	testCases := []struct {
		name      string
		cache     *cacheEntry
		fetchErr  error
		fetched   string
		want      string
		wantCalls int
	}{
		{name: "success", fetched: "0.60.0", want: "v0.60.0", wantCalls: 1},
		{name: "failure", fetchErr: errors.New("boom"), wantCalls: 1},
		{name: "invalid_version", fetched: "not-a-version", wantCalls: 1},
		{
			name:     "failure_stale_cache",
			cache:    &cacheEntry{LatestVersion: "v0.60.0", CheckedAt: stale},
			fetchErr: errors.New("boom"), want: "v0.60.0", wantCalls: 1,
		},
		{name: "homebrew_lags", fetched: "0.49.0", want: testCurrent, wantCalls: 1},
		{
			name: "after_upgrade",
			cache: &cacheEntry{
				LatestVersion: "v0.49.0", CheckedAt: recent, CheckedBy: "v0.49.0",
				AttemptedAt: recent, AttemptedBy: "v0.49.0",
			},
			fetched: "0.60.0", want: "v0.60.0", wantCalls: 1,
		},
		{
			name: "after_upgrade_failure",
			cache: &cacheEntry{
				LatestVersion: "v0.49.0", CheckedAt: recent, CheckedBy: "v0.49.0",
				AttemptedAt: recent, AttemptedBy: "v0.49.0",
			},
			fetchErr: errors.New("boom"), wantCalls: 1,
		},
		{
			name: "after_upgrade_to_cached_version",
			cache: &cacheEntry{
				LatestVersion: testCurrent, CheckedAt: recent, AttemptedAt: recent, AttemptedBy: "v0.49.0",
			},
			want: testCurrent,
		},
		{
			name:  "failed_attempt_by_newer_version",
			cache: &cacheEntry{AttemptedAt: recent, AttemptedBy: "v0.51.0"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cacheDir := tu.TempDir(t)
			if tc.cache != nil {
				require.NoError(t, writeCache(cacheDir, *tc.cache))
			}

			var calls int
			now := start
			c := &Checker{
				CacheDir: cacheDir,
				Now:      func() time.Time { return now },
				Fetch: func(context.Context) (string, error) {
					calls++
					return tc.fetched, tc.fetchErr
				},
			}

			// The second lookup has the same result, but makes no request.
			for range 2 {
				got, err := c.Latest(context.Background(), ModeCacheOrFetch, testCurrent, time.Minute)
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
				require.Equal(t, tc.wantCalls, calls)
			}

			// After CheckInterval, there's another request.
			now = now.Add(CheckInterval)
			_, err := c.Latest(context.Background(), ModeCacheOrFetch, testCurrent, time.Minute)
			require.NoError(t, err)
			require.Equal(t, tc.wantCalls+1, calls)
		})
	}
}

// TestChecker_Latest_homebrewLags_thenFailure verifies that the running
// release is still reported as the latest if a later lookup fails.
func TestChecker_Latest_homebrewLags_thenFailure(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	fetch, _ := countingFetch("0.49.0")
	c := &Checker{CacheDir: tu.TempDir(t), Fetch: fetch, Now: func() time.Time { return now }}
	latest := func(mode Mode) string {
		got, err := c.Latest(context.Background(), mode, testCurrent, time.Minute)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, testCurrent, latest(ModeCacheOrFetch))

	now = now.Add(CheckInterval)
	c.Fetch = func(context.Context) (string, error) { return "", errors.New("boom") }
	require.Equal(t, testCurrent, latest(ModeCacheOrFetch))
	require.Equal(t, testCurrent, latest(ModeCacheOnly))

	now = now.Add(maxCacheAge)
	require.Empty(t, latest(ModeCacheOnly))
}

// TestChecker_Latest_failedAttemptOnly verifies that a failed attempt doesn't
// make an older cached version, from before CheckedBy existed, look current.
func TestChecker_Latest_failedAttemptOnly(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cacheDir := tu.TempDir(t)
	require.NoError(t, writeCache(cacheDir, cacheEntry{
		LatestVersion: "v0.49.0", CheckedAt: now, AttemptedAt: now.Add(-time.Hour), AttemptedBy: testCurrent,
	}))
	c := &Checker{CacheDir: cacheDir, Now: func() time.Time { return now }}
	got, err := c.Latest(context.Background(), ModeCacheOnly, testCurrent, 0)
	require.NoError(t, err)
	require.Empty(t, got)
}

// TestChecker_Latest_twoVersions verifies that ModeFetch by an older version
// of sq doesn't allow a newer version another automatic request.
func TestChecker_Latest_twoVersions(t *testing.T) {
	t.Parallel()

	const older = "v0.49.0"
	fetch, calls := countingFetch(older)
	c := &Checker{CacheDir: tu.TempDir(t), Fetch: fetch}
	for i, step := range []struct {
		current   string
		mode      Mode
		wantCalls int
	}{
		{testCurrent, ModeCacheOrFetch, 1},
		{older, ModeFetch, 2},
		{testCurrent, ModeCacheOrFetch, 2},
		{older, ModeCacheOrFetch, 2},
	} {
		got, err := c.Latest(context.Background(), step.mode, step.current, time.Minute)
		require.NoError(t, err)
		require.Equal(t, step.current, got, "step %d", i)
		require.Equal(t, step.wantCalls, calls(), "step %d", i)
	}
}

// TestChecker_Latest_cacheUpdatedDuringFetch verifies that a failed lookup
// falls back to a result that another process cached in the meantime.
func TestChecker_Latest_cacheUpdatedDuringFetch(t *testing.T) {
	t.Parallel()

	ctx, cacheDir := context.Background(), tu.TempDir(t)
	otherFetch, _ := countingFetch("0.60.0")
	other := &Checker{CacheDir: cacheDir, Fetch: otherFetch}
	c := &Checker{CacheDir: cacheDir, Fetch: func(context.Context) (string, error) {
		if _, err := other.Latest(ctx, ModeFetch, testCurrent, time.Minute); err != nil {
			return "", err
		}
		return "", errors.New("boom")
	}}

	got, err := c.Latest(ctx, ModeCacheOrFetch, testCurrent, time.Minute)
	require.NoError(t, err)
	require.Equal(t, "v0.60.0", got)
}

// TestChecker_Latest_homebrewLags verifies that ModeFetch returns the running
// version if it's a release that's newer than the Homebrew formula.
func TestChecker_Latest_homebrewLags(t *testing.T) {
	t.Parallel()

	for current, want := range map[string]string{
		"v0.61.0":            "v0.61.0",
		"v0.61.0-7-gabc1234": "v0.60.0",
		"v0.0.0-dev":         "v0.60.0",
	} {
		fetch, _ := countingFetch("0.60.0")
		c := &Checker{Fetch: fetch, CacheDir: tu.TempDir(t)}
		got, err := c.Latest(context.Background(), ModeFetch, current, time.Minute)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestChecker_Latest_writesCache(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cacheDir := tu.TempDir(t)
	fetch, _ := countingFetch("0.60.0")
	c := &Checker{CacheDir: cacheDir, Fetch: fetch, Now: func() time.Time { return now }}

	_, err := c.Latest(context.Background(), ModeFetch, testCurrent, time.Minute)
	require.NoError(t, err)

	entry, ok := readCache(cacheDir)
	require.True(t, ok)
	require.Equal(t, cacheEntry{
		LatestVersion: "v0.60.0", CheckedAt: now, CheckedBy: testCurrent,
	}, entry)
}

// TestChecker_Latest_cacheNotWritable verifies that there's no automatic
// request if the attempt can't be recorded.
func TestChecker_Latest_cacheNotWritable(t *testing.T) {
	t.Parallel()

	file := filepath.Join(tu.TempDir(t), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	for _, cacheDir := range []string{"", file} {
		fetch, calls := countingFetch("0.60.0")
		c := &Checker{Fetch: fetch, CacheDir: cacheDir}

		got, err := c.Latest(context.Background(), ModeCacheOrFetch, testCurrent, time.Minute)
		require.NoError(t, err)
		require.Empty(t, got)
		require.Equal(t, 0, calls())

		got, err = c.Latest(context.Background(), ModeFetch, testCurrent, time.Minute)
		require.NoError(t, err)
		require.Equal(t, "v0.60.0", got)
		require.Equal(t, 1, calls())
	}
}

func TestChecker_Latest_nil(t *testing.T) {
	t.Parallel()

	var c *Checker
	got, err := c.Latest(context.Background(), ModeCacheOrFetch, testCurrent, time.Second)
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = c.Latest(context.Background(), ModeFetch, testCurrent, time.Second)
	require.Error(t, err)
}
