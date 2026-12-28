package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
)

// WrapLockErr wraps err, which is returned by an attempt to acquire lock, the
// config lock (see Store.Lockfile). It returns nil if err is nil.
//
// The lock file is in the config directory, and is created before config is
// saved. So, if that directory isn't writable, creating the lock file is what
// fails. The user didn't ask for a lock file: for them, the problem is that
// config can't be saved, so that's what the returned error says.
func WrapLockErr(err error, lock lockfile.Lockfile) error {
	if err == nil {
		return nil
	}

	const msg = "acquire config lock"
	if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.EROFS) {
		return errz.Wrap(err, msg)
	}

	if _, statErr := os.Lstat(lock.String()); statErr == nil {
		// The problem is with the lock file itself, such as one that's owned by
		// another user. Arg err has the path of the lock file.
		return errz.Wrap(err, msg)
	}

	dir := filepath.Dir(lock.String())
	reason := "directory isn't writable: "
	if _, statErr := os.Stat(dir); errors.Is(statErr, fs.ErrNotExist) {
		reason = "can't create directory: "
	}

	return errz.Err(&saveError{msg: "can't save config: " + reason + dir, cause: err})
}

// saveError is returned when config can't be saved. Its message leaves out the
// cause, which is available via errors.Is and errors.As.
type saveError struct {
	cause error
	msg   string
}

// Error implements error.
func (e *saveError) Error() string { return e.msg }

// Unwrap returns the underlying cause.
func (e *saveError) Unwrap() error { return e.cause }
