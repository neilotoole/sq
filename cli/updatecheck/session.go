package updatecheck

import (
	"context"
	"time"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/lg"
)

const (
	// noticeInterval is the minimum time between notices about the same
	// release. A newer release gets a notice right away.
	noticeInterval = 24 * time.Hour

	// backgroundTimeout bounds the lookup that a Session makes while a
	// command runs.
	backgroundTimeout = 5 * time.Second

	// ExitGrace is how long a command waits at exit for a Session's lookup
	// that's still in flight. It's short, and applies at most once per
	// CheckInterval, when the cache is stale.
	ExitGrace = 250 * time.Millisecond
)

// Session is the update check for one sq command. Start it when the command
// starts, and call Finish when the command succeeds, or Stop when it fails.
// A nil Session does nothing.
type Session struct {
	checker *Checker
	cancel  context.CancelFunc
	done    chan struct{}
	version string
}

// Start returns a Session for a command run by sq version, the running
// version. If the cached result is older than CheckInterval, Start looks up
// the latest release in the background. The caller decides beforehand
// whether a check is allowed, because Start may make a request.
func (c *Checker) Start(ctx context.Context, version string) *Session {
	if c == nil {
		return nil
	}

	s := &Session{checker: c, version: version}
	if _, fresh := c.readCache(CheckInterval); fresh {
		return s
	}

	fetch := c.Fetch
	if fetch == nil {
		fetch = fetchBrewVersion
	}

	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		c.fetchWithWait(ctx, backgroundTimeout, fetch)
	}()
	return s
}

// Stop cancels the Session's lookup, if any, and waits for it to end.
func (s *Session) Stop() {
	if s == nil || s.done == nil {
		return
	}
	s.cancel()
	<-s.done
}

// Finish waits up to grace for the Session's lookup, then stops it. It
// returns the latest release if sq should tell the user about it, or the
// empty string. A release gets a notice at most once per noticeInterval.
// Finish records the notice, so the caller must show it.
func (s *Session) Finish(ctx context.Context, grace time.Duration) string {
	if s == nil {
		return ""
	}

	if s.done != nil {
		t := time.NewTimer(grace)
		select {
		case <-s.done:
		case <-t.C:
			lg.FromContext(ctx).Debug("Update check: lookup still in flight at exit")
		}
		t.Stop()
		s.Stop()
	}

	return s.checker.takeNotice(ctx, s.version)
}

// takeNotice returns the cached latest release if it's newer than version
// and sq hasn't shown a notice for it within noticeInterval, and records
// the notice in the cache. Otherwise it returns the empty string.
func (c *Checker) takeNotice(ctx context.Context, version string) string {
	entry, ok := readCache(c.CacheDir)
	if !ok {
		return ""
	}

	now := c.now()
	latest := entry.LatestVersion
	switch {
	case latest == "",
		!isRecent(now, entry.CheckedAt, maxCacheAge),
		semver.Compare(latest, version) <= 0,
		semver.Prerelease(latest) != "",
		entry.NotifiedVersion == latest && isRecent(now, entry.NotifiedAt, noticeInterval):
		return ""
	}

	entry.NotifiedAt, entry.NotifiedVersion = now.UTC(), latest
	lg.WarnIfError(lg.FromContext(ctx), "Write update check cache", writeCache(c.CacheDir, entry))
	return latest
}

// isRecent reports whether t is no later than now, and less than maxAge
// before it. A time in the future, such as one written before the clock was
// set back, isn't recent, so that it can't stay recent indefinitely.
func isRecent(now, t time.Time, maxAge time.Duration) bool {
	age := now.Sub(t)
	return age >= 0 && age < maxAge
}
