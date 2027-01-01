package versioncheck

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

	// defaultBackgroundTimeout is the default for Checker.BackgroundTimeout.
	defaultBackgroundTimeout = 5 * time.Second

	// ExitGrace is how long a command waits at exit for a Session's lookup
	// that's still in flight. It's short, and applies at most once per
	// CheckInterval, when the cache is stale.
	ExitGrace = 250 * time.Millisecond
)

// Session is the version check for one sq command. Start it when the command
// starts, and call Finish when the command succeeds, or Stop when it fails.
// A nil Session does nothing.
type Session struct {
	checker *Checker
	cancel  context.CancelFunc
	done    chan struct{}
	version string
}

// Start returns a Session for a command run by sq version, the running
// version. If Latest would make a request with ModeCacheOrFetch, Start makes
// it in the background, under the same limit: at most one request per
// CheckInterval, failed or not. The caller decides beforehand whether a check
// is allowed, because Start may make a request.
func (c *Checker) Start(ctx context.Context, version string) *Session {
	if c == nil {
		return nil
	}

	s := &Session{checker: c, version: version}
	if entry, _ := readCache(c.CacheDir); !c.requestDue(entry, version) {
		return s
	}

	timeout := c.BackgroundTimeout
	if timeout == 0 {
		timeout = defaultBackgroundTimeout
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		// ModeCacheOrFetch logs a failed lookup, and never returns an error.
		_, _ = c.Latest(ctx, ModeCacheOrFetch, version, timeout)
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
			lg.FromContext(ctx).Debug("Version check: lookup still in flight at exit")
		}
		t.Stop()
		s.Stop()
	}

	return s.checker.takeNotice(ctx, s.version)
}

// takeNotice returns the latest known release if it's newer than version and
// sq hasn't shown a notice for it within noticeInterval, and records the
// notice in the cache. Otherwise, or if it can't record the notice, it returns
// the empty string: without the record, every command would show the notice.
func (c *Checker) takeNotice(ctx context.Context, version string) string {
	entry, ok := readCache(c.CacheDir)
	if !ok || IsDevVersion(version) {
		return ""
	}

	latest := c.known(entry, version)
	switch {
	case latest == "",
		semver.Compare(latest, version) <= 0,
		semver.Prerelease(latest) != "",
		entry.NotifiedVersion == latest && c.isRecent(entry.NotifiedAt, noticeInterval):
		return ""
	}

	entry.NotifiedAt, entry.NotifiedVersion = c.now().UTC(), latest
	if err := writeCache(c.CacheDir, entry); err != nil {
		lg.WarnIfError(lg.FromContext(ctx), "Version notice skipped: write version check cache", err)
		return ""
	}
	return latest
}
