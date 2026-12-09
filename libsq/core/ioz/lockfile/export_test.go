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

// MaxAcquireRestarts is maxAcquireRestarts.
const MaxAcquireRestarts = maxAcquireRestarts

// SetFileStatFn sets the func that acquire uses to stat the locked file,
// and returns a func that restores the default.
func SetFileStatFn(fn func(f *os.File) (os.FileInfo, error)) (restore func()) {
	fileStatFn = fn
	return func() { fileStatFn = (*os.File).Stat }
}

// SetPathStatFn sets the func that acquire uses to stat the lock path, and
// returns a func that restores the default.
func SetPathStatFn(fn func(path string) (os.FileInfo, error)) (restore func()) {
	pathStatFn = fn
	return func() { pathStatFn = os.Lstat }
}
