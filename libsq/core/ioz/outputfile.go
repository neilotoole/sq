package ioz

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// OutputFile is a file that a command writes its output to. The output goes to
// a temp file in the same dir, and [OutputFile.Commit] renames that over the
// destination, so that until then an existing file is unchanged, and can still
// be read. If the destination isn't a regular file, such as a named pipe or
// /dev/stdout, the output is written directly to it.
type OutputFile struct {
	// File is open for writing. Don't close it.
	File *os.File

	stopRemove func() bool

	// tmp and dst are empty if File is the destination itself.
	tmp string
	dst string
}

// NewOutputFile opens an OutputFile for path. The caller must call Commit or
// Discard. If ctx is done before that, the temp file is removed right away, in
// case the process exits without calling Discard. On Windows, which can't
// remove an open file, only Discard removes it.
//
// As with [os.Create], it's an error if path is an existing file that can't be
// written. The file's permissions are kept, and its owner and group if possible.
// If the group can't be kept, the permissions are reduced so that nobody gains
// access. The ACL is kept only on Linux, and other extended attributes are lost.
// The dir must be writable too.
func NewOutputFile(ctx context.Context, path string) (*OutputFile, error) {
	dst, ok := ReplaceablePath(path)
	if !ok {
		f, err := os.Create(path)
		if err != nil {
			return nil, errz.Err(err)
		}
		return &OutputFile{File: f}, nil
	}

	perm := os.FileMode(0o666) // As with os.Create, before umask.
	createPerm := perm
	var acl []byte
	existing, err := statWritable(dst)
	switch {
	case err == nil:
		perm = existing.Mode().Perm()
		// At first, the temp file can have the wrong group.
		createPerm = perm &^ 0o070
		acl = getACL(dst)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, errz.Err(err)
	}

	// Don't use os.CreateTemp: its 0600 permissions ignore umask.
	tmp := filepath.Join(filepath.Dir(dst), ".sq-output-"+strings.ToLower(rand.Text()))
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, createPerm)
	if err != nil {
		return nil, errz.Err(err)
	}
	o := &OutputFile{File: f, tmp: tmp, dst: dst, stopRemove: func() bool { return true }}

	if existing != nil {
		groupKept := keepOwner(tmp, existing)
		switch {
		case acl == nil && !groupKept:
			// Members of the new group were in "other", and those of the old
			// group now are. Allow only what both could do.
			both := perm >> 3 & perm & 0o007
			perm = perm&0o700 | both<<3 | both
			fallthrough
		case acl == nil:
			if !setACL(tmp, nil) {
				perm &^= 0o070
			}
		case !groupKept || !setACL(tmp, acl):
			// Without the ACL, the permissions don't show who had access. With
			// the wrong group, the ACL would give that group access.
			perm &= 0o700
		}
		// This also restores any permissions that umask removed.
		if err = chmodIfNeeded(tmp, perm); err != nil {
			o.Discard()
			return nil, errz.Err(err)
		}
	}
	// Do this last: if ctx is already done, the file is removed at once.
	o.stopRemove = context.AfterFunc(ctx, func() { _ = os.Remove(tmp) })
	return o, nil
}

// Path returns the path of the file that Commit replaces, or empty string if the
// output is written directly to its destination.
func (o *OutputFile) Path() string {
	return o.dst
}

// Commit closes the file, and moves it to its destination. If that fails, or ctx
// is done, the temp file is removed, and an existing destination is unchanged.
func (o *OutputFile) Commit(ctx context.Context) error {
	if o.tmp == "" {
		return errz.Err(o.File.Close())
	}
	defer o.Discard()

	if err := ctx.Err(); err != nil {
		return errz.Err(err)
	}
	if err := o.File.Close(); err != nil {
		return errz.Err(err)
	}
	return errz.Err(os.Rename(o.tmp, o.dst))
}

// Discard closes the file, and removes the temp file. It does nothing after
// Commit, or if o is nil.
func (o *OutputFile) Discard() {
	if o == nil {
		return
	}
	_ = o.File.Close()
	if o.tmp != "" {
		o.stopRemove()
		_ = os.Remove(o.tmp)
	}
}

// ReplaceablePath returns the file to replace in order to write a new file to
// path: path itself, or if it's a symlink, the file that it points to. The file
// need not exist. It returns false if path must be written directly, because
// it's something other than a regular file. That includes a path such as
// /dev/stdout, even if stdout is redirected to a regular file: whatever opened
// that file would still have the old one.
func ReplaceablePath(path string) (dst string, ok bool) {
	fi, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) || err == nil && !fi.Mode().IsRegular() {
		return "", false
	}

	// Unlike filepath.EvalSymlinks, follow links one at a time, to detect a link
	// to /dev/stdout, and to support a link to a file that doesn't exist.
	const maxLinks = 255
	for range maxLinks {
		// filepath.Dir would drop "link/.." without following the link.
		dir, base := filepath.Split(path)
		if dir == "" {
			dir = "."
		}
		if resolved, evalErr := filepath.EvalSymlinks(dir); evalErr == nil {
			dir = resolved
		}
		path = filepath.Join(dir, base)
		if isFDPath(path) {
			return "", false
		}

		fi, err = os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return path, true
		case err != nil:
			return "", false
		case fi.Mode()&os.ModeSymlink == 0:
			return path, true
		}

		target, err := os.Readlink(path)
		if err != nil {
			return "", false
		}
		switch {
		case filepath.IsAbs(target):
		case filepath.VolumeName(target) == "" && target != "" && os.IsPathSeparator(target[0]):
			// On Windows, a path such as \data\out.csv is on the link's volume.
			target = filepath.VolumeName(dir) + target
		default:
			target = dir + string(filepath.Separator) + target
		}
		path = target
	}
	return "", false
}

// isFDPath returns true if path can refer to an open file, such as /dev/fd/3.
func isFDPath(path string) bool {
	return strings.HasPrefix(path, "/proc/") ||
		// On Linux, /dev/shm has regular files.
		strings.HasPrefix(path, "/dev/") && !strings.HasPrefix(path, "/dev/shm/")
}

// chmodIfNeeded sets the permissions of the file at path, unless it has them
// already. Some mounts, such as a FAT drive that's owned by root, give every file
// the same permissions, and return an error from chmod.
func chmodIfNeeded(path string, perm os.FileMode) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Mode().Perm() == perm {
		return nil
	}
	return os.Chmod(path, perm)
}

// statWritable is like os.Stat, but returns an error if the file can't be opened
// for writing. It doesn't change the file.
func statWritable(path string) (os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}
