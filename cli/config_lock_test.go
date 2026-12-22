package cli_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/options"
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
