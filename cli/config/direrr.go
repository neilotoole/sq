package config

import (
	"errors"
	"io/fs"
	"os"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// WrapDirErr wraps err with msg. Arg err is from creating or writing a file in
// the config dir, such as sq.yml or the config lock file. It returns nil if err
// is nil.
//
// If err means that dir can't be created, or isn't writable, the returned error
// also gets a message for the user that says so (see errz.WithHuman). Without
// that, the user would see the path of a file that they may not know about, such
// as the lock file. The log still gets the full error.
//
// Commands that don't save config can take the config lock too, such as
// "sq cache clear". So, the message for the user doesn't mention saving.
func WrapDirErr(err error, dir, msg string) error {
	if err == nil {
		return nil
	}

	wrapped := errz.Wrap(err, msg)
	notWritable := "config directory isn't writable: " + dir
	readOnlyFS := isReadOnlyFS(err)
	if !readOnlyFS && !errors.Is(err, fs.ErrPermission) {
		return wrapped
	}

	pathErr, ok := errors.AsType[*fs.PathError](err)
	switch {
	case ok && pathErr.Op == "mkdir":
		return errz.WithHuman(wrapped, "can't create config directory: "+dir)
	case readOnlyFS:
		return errz.WithHuman(wrapped, notWritable)
	case !ok:
		return wrapped
	}

	if _, statErr := os.Lstat(pathErr.Path); statErr == nil {
		// The file exists, so the problem is with the file and not dir, as when
		// another user owns the file. Arg err has the file's path.
		return wrapped
	}

	return errz.WithHuman(wrapped, notWritable)
}
