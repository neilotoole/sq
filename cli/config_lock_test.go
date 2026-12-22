package cli_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// newNoWaitConfigLockContext returns a context whose config lock timeout is
// zero, so that a command fails at once, rather than waiting, when the config
// lock is busy.
func newNoWaitConfigLockContext(tb testing.TB) context.Context {
	tb.Helper()
	return options.NewContext(tb.Context(), options.Options{
		config.OptConfigLockTimeout.Key(): time.Duration(0),
	})
}

// holdConfigLockShared takes the config lock of tr's store shared, and
// returns a func that releases it. The lock is also released when the test
// finishes. No sq command takes the config lock shared: this is a test
// device. Another sq process would hold the lock exclusive, but within one
// process an exclusive hold is re-entrant, so it wouldn't block a command
// run by the test. A shared hold does: while the process holds the lock only
// shared, Lock is busy.
func holdConfigLockShared(tb testing.TB, tr *testrun.TestRun) (release func()) {
	tb.Helper()
	lock, err := tr.Run.ConfigStore.Lockfile()
	require.NoError(tb, err)
	require.NoError(tb, lock.RLock(tr.Context, 0))

	var once sync.Once
	release = func() {
		once.Do(func() { require.NoError(tb, lock.RUnlock()) })
	}
	tb.Cleanup(release)
	return release
}

// configLockWriter is a stdout for a test run that records, on each write,
// whether any file handle holds the config lock. Unlike the lockfile package,
// lockfiletest.Held sees holds by this process too.
type configLockWriter struct {
	tb       testing.TB
	lockPath string

	// wrote is true if any output was written.
	wrote bool

	// heldOnWrite is true if the config lock was held during any write.
	heldOnWrite bool
}

// newConfigLockWriter returns a configLockWriter for tr's config lock, and
// sets it as tr's stdout.
func newConfigLockWriter(tb testing.TB, tr *testrun.TestRun) *configLockWriter {
	tb.Helper()
	lock, err := tr.Run.ConfigStore.Lockfile()
	require.NoError(tb, err)
	w := &configLockWriter{tb: tb, lockPath: string(lock)}
	tr.Run.Stdout = termz.WithoutColor(w)
	return w
}

// Write implements io.Writer.
func (w *configLockWriter) Write(p []byte) (int, error) {
	w.wrote = true
	if lockfiletest.Held(w.tb, w.lockPath) {
		w.heldOnWrite = true
	}
	return len(p), nil
}
