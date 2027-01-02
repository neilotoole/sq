// Package versioncheck fetches and caches the latest sq release version.
package versioncheck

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
	cacheFileName = "version-check.json"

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
	ExplicitTimeout = 5 * time.Second
)

// Mode controls whether a lookup may use the network.
type Mode int

const (
	// ModeCacheOnly never uses the network. It returns a cached result
	// younger than maxCacheAge, or the empty string.
	ModeCacheOnly Mode = iota

	// ModeCacheOrFetch returns a cached result younger than CheckInterval
	// without a request. Otherwise it fetches, unless it already tried to
	// within CheckInterval.
	ModeCacheOrFetch

	// ModeFetch always fetches, and returns an error if that fails.
	ModeFetch
)

// cacheEntry holds the latest successful lookup, the latest automatic
// attempt, successful or not, and the latest notice about a new release.
type cacheEntry struct {
	// CheckedAt is when LatestVersion was fetched.
	CheckedAt     time.Time `json:"checked_at"`
	LatestVersion string    `json:"latest_version"`

	// CheckedBy is the newest version of sq to have made a successful lookup.
	// If it's newer than LatestVersion, the Homebrew formula lags it. It's
	// empty if the entry was written by a version of sq without this field.
	CheckedBy string `json:"checked_by,omitempty"`

	// AttemptedAt is when an automatic lookup last started, and AttemptedBy is
	// the version of sq that started it.
	AttemptedAt time.Time `json:"attempted_at,omitzero"`
	AttemptedBy string    `json:"attempted_by,omitempty"`

	// NotifiedAt is when sq last showed a notice about a new release, and
	// NotifiedVersion is that release.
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
	// cached, and only ModeFetch makes a request.
	CacheDir string

	// BackgroundTimeout bounds the lookup that a Session makes while a command
	// runs. If zero, it's 5 seconds.
	BackgroundTimeout time.Duration
}

// Latest returns the latest known sq release, as "vX.Y.Z", or the empty
// string if it isn't known. Arg mode determines whether Latest may make a
// request; a request waits up to timeout. A successful request is cached.
//
// Arg current is the running version. If it's a release that's newer than the
// version a lookup found, because the Homebrew formula lags the release,
// Latest returns current. It ignores a version that was cached before an
// upgrade to current.
//
// ModeCacheOrFetch makes at most one request per CheckInterval, except that
// an upgrade allows one more. A failed request counts. The attempt is recorded
// before the request: if it can't be recorded, there's no request, because the
// limit couldn't be enforced. When a request fails or times out, Latest falls
// back to a cached result younger than maxCacheAge.
//
// The returned error is always nil, except for ModeFetch.
func (c *Checker) Latest(ctx context.Context, mode Mode, current string, timeout time.Duration) (string, error) {
	if c == nil {
		if mode == ModeFetch {
			return "", errz.New("version check isn't available")
		}
		return "", nil
	}

	log := lg.FromContext(ctx)
	entry, _ := readCache(c.CacheDir)

	switch mode {
	case ModeCacheOnly:
		return c.known(entry, current), nil
	case ModeCacheOrFetch:
		if !c.requestDue(entry, current) {
			latest := c.known(entry, current)
			log.Debug("Version check: no request needed", lga.Val, latest)
			return latest, nil
		}

		entry.AttemptedAt, entry.AttemptedBy = c.now().UTC(), current
		if err := writeCache(c.CacheDir, entry); err != nil {
			lg.WarnIfError(log, "Version check skipped: write version check cache", err)
			return c.known(entry, current), nil
		}
	case ModeFetch:
	default:
		return "", nil
	}

	latest, err := c.fetchWithWait(ctx, timeout)
	// Another sq process may have updated the cache during the fetch.
	entry, _ = readCache(c.CacheDir)
	if err != nil {
		if mode == ModeFetch {
			return "", errz.Wrap(err, "check for latest sq version")
		}
		lg.WarnIfError(log, "Version check", err)
		return c.known(entry, current), nil
	}

	entry.LatestVersion, entry.CheckedAt = latest, c.now().UTC()
	if semver.Compare(entry.CheckedBy, current) < 0 {
		entry.CheckedBy = current
	}
	if c.CacheDir != "" {
		lg.WarnIfError(log, "Write version check cache", writeCache(c.CacheDir, entry))
	}

	if !IsDevVersion(current) && semver.Compare(latest, current) < 0 {
		return current, nil
	}
	return latest, nil
}

// requestDue returns true if ModeCacheOrFetch would make a request for
// current, the running version: entry has no lookup within CheckInterval that
// still applies to current, and no attempt within CheckInterval by current or
// a newer version.
func (c *Checker) requestDue(entry cacheEntry, current string) bool {
	upToDate := c.isRecent(entry.CheckedAt, CheckInterval) &&
		(semver.Compare(entry.LatestVersion, current) >= 0 || semver.Compare(entry.CheckedBy, current) >= 0)
	attempted := c.isRecent(entry.AttemptedAt, CheckInterval) && semver.Compare(entry.AttemptedBy, current) >= 0
	return !upToDate && !attempted
}

// known returns the latest release according to entry, or the empty string if
// entry doesn't say, or is older than maxCacheAge.
func (c *Checker) known(entry cacheEntry, current string) string {
	switch {
	case entry.LatestVersion == "", !c.isRecent(entry.CheckedAt, maxCacheAge):
		return ""
	case IsDevVersion(current), semver.Compare(entry.LatestVersion, current) >= 0:
		return entry.LatestVersion
	case semver.Compare(entry.CheckedBy, current) >= 0:
		// The Homebrew formula lags current.
		return current
	default:
		// The lookup predates the upgrade to current.
		return ""
	}
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// isRecent returns true if t is less than maxAge ago. A time in the future
// (e.g. written before the clock was set back) isn't recent, so that it can't
// stay recent indefinitely.
func (c *Checker) isRecent(t time.Time, maxAge time.Duration) bool {
	age := c.now().Sub(t)
	return age >= 0 && age < maxAge
}

// fetchWithWait returns the fetched version, waiting up to timeout, even if
// the fetch ignores its context.
func (c *Checker) fetchWithWait(ctx context.Context, timeout time.Duration) (string, error) {
	fetch := c.Fetch
	if fetch == nil {
		fetch = fetchBrewVersion
	}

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

	select {
	case <-ctx.Done():
		return "", errz.Err(ctx.Err())
	case result := <-resultCh:
		if result.err != nil {
			return "", result.err
		}
		return normalizeVersion(result.raw)
	}
}

// normalizeVersion returns a semver-valid version with a "v" prefix.
func normalizeVersion(raw string) (string, error) {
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
	if cacheDir == "" {
		return errz.New("no cache dir")
	}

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
