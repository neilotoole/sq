package lockfile

import (
	"os"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
)

// SetAfterOpenHook sets a func that acquire calls after opening the lock file
// and before locking it, and returns a func that clears it.
func SetAfterOpenHook(fn func()) (restore func()) {
	afterOpenHook = fn
	return func() { afterOpenHook = nil }
}

// SetTryLockFn sets the func that acquire uses to take the OS lock, and
// returns a func that restores the default.
func SetTryLockFn(fn func(f *os.File) error) (restore func()) {
	tryLockFn = fn
	return func() { tryLockFn = oslock.TryLock }
}
