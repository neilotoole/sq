// Package updatecheck fetches and caches the latest sq release version.
package updatecheck

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
)

const (
	cacheFileName = "update-check.json"

	// CheckInterval is the minimum time between automatic lookups.
	CheckInterval = 24 * time.Hour

	// maxCacheAge is the age beyond which a cached result isn't reported.
	maxCacheAge = 7 * 24 * time.Hour

	// VersionTimeout bounds the lookup that "sq version" makes when the
	// cache is stale. It's short so that "sq version" returns quickly even
	// with slow or no connectivity. See also:
	// https://github.com/neilotoole/sq/issues/531
	VersionTimeout = 500 * time.Millisecond

	// ExplicitTimeout bounds the lookup made by "sq version --check".
	ExplicitTimeout = 3 * time.Second
)

// Mode controls whether a lookup may use the network.
type Mode int

const (
	// ModeCacheOnly never uses the network. It returns a cached result
	// younger than maxCacheAge, or the empty string.
	ModeCacheOnly Mode = iota

	// ModeCacheOrFetch returns a cached result younger than CheckInterval
	// without a request. Otherwise it fetches.
	ModeCacheOrFetch

	// ModeFetch always fetches.
	ModeFetch
)

// cacheEntry holds a cached latest-version lookup, and when sq last showed
// a notice about a new release.
type cacheEntry struct {
	CheckedAt     time.Time `json:"checked_at"`
	LatestVersion string    `json:"latest_version"`

	NotifiedAt      time.Time `json:"notified_at,omitzero"`
	NotifiedVersion string    `json:"notified_version,omitempty"`
}

// Checker looks up the latest sq release. A nil Checker reports no release,
// and makes no request.
type Checker struct {
	// Fetch returns the latest release version, with or without a "v"
	// prefix. If nil, the homebrew-core formula is fetched.
	Fetch func(ctx context.Context) (string, error)

	// Now returns the current time. If nil, time.Now is used.
	Now func() time.Time

	// CacheDir is the dir that holds the cache file. If empty, nothing is
	// cached.
	CacheDir string
}

// Latest returns the latest known sq release, as "vX.Y.Z", or the empty
// string if it isn't known. Arg mode determines whether Latest may make a
// request; a request waits up to timeout. When a request fails or times out,
// Latest falls back to a cached result younger than maxCacheAge. A
// successful request is cached.
func (c *Checker) Latest(ctx context.Context, mode Mode, timeout time.Duration) string {
	if c == nil {
		return ""
	}

	log := lg.FromContext(ctx)
	switch mode {
	case ModeCacheOnly:
		latest, _ := c.readCache(maxCacheAge)
		return latest
	case ModeCacheOrFetch:
		if latest, ok := c.readCache(CheckInterval); ok {
			log.Debug("Update check: using cached latest version", lga.Val, latest)
			return latest
		}
	case ModeFetch:
	default:
		return ""
	}

	fetch := c.Fetch
	if fetch == nil {
		fetch = fetchBrewVersion
	}
	return c.fetchWithWait(ctx, timeout, fetch)
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// readCache returns the cached latest version if the cache entry is younger
// than maxAge. An entry with a CheckedAt in the future (e.g. written before
// the clock was set back) is treated as stale, so that it can't stay fresh
// indefinitely.
func (c *Checker) readCache(maxAge time.Duration) (string, bool) {
	entry, ok := readCache(c.CacheDir)
	if !ok || entry.LatestVersion == "" {
		return "", false
	}
	if !isRecent(c.now(), entry.CheckedAt, maxAge) {
		return "", false
	}
	return entry.LatestVersion, true
}

func (c *Checker) fetchWithWait(
	ctx context.Context, timeout time.Duration, fetch func(context.Context) (string, error),
) string {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type fetchResult struct {
		err error
		raw string
	}

	resultCh := make(chan fetchResult, 1)
	go func() {
		raw, err := fetch(ctx)
		resultCh <- fetchResult{raw: raw, err: err}
	}()

	log := lg.FromContext(ctx)

	select {
	case <-ctx.Done():
		latest, ok := c.readCache(maxCacheAge)
		log.Debug("Update check did not complete in time",
			lga.Timeout, timeout, "cache_hit", ok, lga.Val, latest)
		return latest
	case result := <-resultCh:
		latest, err := result.raw, result.err
		if err == nil {
			latest, err = normalizeVersion(latest)
		}
		if err != nil {
			lg.WarnIfError(log, "Get brew version", err)
			cached, _ := c.readCache(maxCacheAge)
			return cached
		}
		if latest != "" && c.CacheDir != "" {
			// Keep the notice fields, so that a lookup doesn't repeat a notice.
			entry, _ := readCache(c.CacheDir)
			entry.LatestVersion, entry.CheckedAt = latest, c.now().UTC()
			lg.WarnIfError(log, "Write update check cache", writeCache(c.CacheDir, entry))
		}
		return latest
	}
}

// normalizeVersion returns a semver-valid version with a "v" prefix.
func normalizeVersion(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "v") {
		raw = "v" + raw
	}
	if !semver.IsValid(raw) {
		return "", errz.Errorf("invalid semver from brew formula: {%s}", raw)
	}
	return raw, nil
}

func cachePath(cacheDir string) string {
	return filepath.Join(cacheDir, cacheFileName)
}

func readCache(cacheDir string) (cacheEntry, bool) {
	if cacheDir == "" {
		return cacheEntry{}, false
	}

	b, err := os.ReadFile(cachePath(cacheDir))
	if err != nil {
		return cacheEntry{}, false
	}

	var c cacheEntry
	if err := json.Unmarshal(b, &c); err != nil {
		return cacheEntry{}, false
	}
	return c, true
}

func writeCache(cacheDir string, c cacheEntry) error {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return errz.Err(err)
	}

	b, err := json.Marshal(c)
	if err != nil {
		return errz.Err(err)
	}

	f, err := os.CreateTemp(cacheDir, cacheFileName+".*.tmp")
	if err != nil {
		return errz.Err(err)
	}
	tmp := f.Name()

	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return errz.Err(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return errz.Err(err)
	}
	if err := os.Rename(tmp, cachePath(cacheDir)); err != nil {
		_ = os.Remove(tmp)
		return errz.Err(err)
	}
	return nil
}

// fetchBrewVersion fetches the latest available sq version via
// the published homebrew-core formula. Previously this function fetched from
// the personal tap (neilotoole/homebrew-sq), but since sq was accepted into
// homebrew-core, we now check there as it's the canonical source for most users
// who install via "brew install sq".
func fetchBrewVersion(ctx context.Context) (string, error) {
	// Old URL (personal tap): https://raw.githubusercontent.com/neilotoole/homebrew-sq/master/sq.rb
	const u = `https://raw.githubusercontent.com/Homebrew/homebrew-core/HEAD/Formula/s/sq.rb`

	lg.FromContext(ctx).Debug("Fetching brew formula for version check", lga.URL, u)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return "", errz.Err(err)
	}

	resp, err := http.DefaultClient.Do(req) //nolint:bodyclose
	if err != nil {
		return "", errz.Wrap(err, "failed to check sq brew formula")
	}
	defer ioz.Close(ctx, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return "", errz.Errorf("failed to check sq brew formula: %d %s",
			resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", errz.Wrap(err, "failed to read sq brew formula body")
	}

	return versionFromBrewFormula(body)
}

// versionFromBrewFormula returns the brew version from f, which is a brew
// ruby formula. The version is returned without a "v" prefix, e.g. "0.1.2",
// not "v0.1.2".
//
// It supports two formula formats:
//   - Explicit version: `version "0.48.11"` (used by personal tap/GoReleaser)
//   - URL-based version: `url ".../tags/v0.48.11.tar.gz"` (used by homebrew-core)
//
// While scanning the formula (up to the "bottle" section), explicit version
// takes precedence over URL-based version. A version declared after the
// "bottle" section is not considered.
func versionFromBrewFormula(f []byte) (string, error) {
	var (
		val        string
		urlVersion string // URL-based version (fallback)
	)

	sc := bufio.NewScanner(bytes.NewReader(f))
	for sc.Scan() {
		val = strings.TrimSpace(sc.Text())

		// Check for explicit version line: version "0.48.11"
		// Explicit version always takes precedence, so return immediately.
		if strings.HasPrefix(val, `version "`) {
			val = val[9:]
			val = strings.TrimSuffix(val, `"`)
			if !semver.IsValid("v" + val) { // semver pkg requires "v" prefix
				return "", errz.Errorf("invalid brew formula: invalid semver {%s}", val)
			}
			return val, nil
		}

		// Check for URL-based version (homebrew-core format):
		// url "https://github.com/neilotoole/sq/archive/refs/tags/v0.48.11.tar.gz"
		// Don't return immediately; continue scanning for explicit version.
		if strings.HasPrefix(val, `url "`) && strings.Contains(val, "/tags/v") {
			// Extract version from URL pattern /tags/vX.Y.Z.tar.gz
			idx := strings.Index(val, "/tags/v")
			if idx != -1 {
				// Start after "/tags/v"
				verStart := idx + len("/tags/v")
				remainder := val[verStart:]
				// Find the end at .tar.gz or .zip
				if before, _, ok := strings.Cut(remainder, ".tar.gz"); ok {
					val = before
				} else if before, _, ok := strings.Cut(remainder, ".zip"); ok {
					val = before
				} else {
					// Unrecognized archive extension; skip and keep scanning.
					continue
				}
				if !semver.IsValid("v" + val) {
					return "", errz.Errorf("invalid brew formula: invalid semver in URL {%s}", val)
				}
				urlVersion = val
			}
		}

		if strings.HasPrefix(val, "bottle") {
			// Reached the bottle section; stop scanning.
			break
		}
	}

	if sc.Err() != nil {
		return "", errz.Wrap(sc.Err(), "invalid brew formula")
	}

	if urlVersion != "" {
		return urlVersion, nil
	}

	return "", errz.New("invalid brew formula")
}
