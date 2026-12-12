package lockfile

import (
	"os"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
)

// SetAfterOpenHook sets a func that acquire calls after opening the lock file
// and before locking it, and returns a func that clears it.
func SetAfterOpenHook(fn func()) (restore func()) {
	afterOpenHook = fn
	return func() { afterOpenHook = nil }
}

// SetTryLockFn sets the func that takes the OS lock exclusive, and returns a
// func that restores the default. acquire uses it for Lock, and release
// uses it to find out if a shared holder is the only holder.
func SetTryLockFn(fn func(f *os.File) error) (restore func()) {
	tryLockFn = fn
	return func() { tryLockFn = oslock.TryLock }
}

// SetDowngradeFn sets the func that downgrades the OS lock from exclusive to
// shared, and returns a func that restores the default.
func SetDowngradeFn(fn func(f *os.File) error) (restore func()) {
	downgradeFn = fn
	return func() { downgradeFn = oslock.Downgrade }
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

// DefaultOpen is the default func that acquire uses to open the lock file.
var DefaultOpen = openLockFile

// SetOpenFn sets the func that acquire uses to open the lock file, and
// returns a func that restores the default.
func SetOpenFn(fn func(path string) (*os.File, error)) (restore func()) {
	openFn = fn
	return func() { openFn = openLockFile }
}

// SetRequireDirFn sets the func that Lock and acquire use to create the lock
// file's dir, and returns a func that restores the default.
func SetRequireDirFn(fn func(dir string) error) (restore func()) {
	requireDirFn = fn
	return func() { requireDirFn = ioz.RequireDir }
}
