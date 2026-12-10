// Package lockfile implements a process-level lock backed by a lock file.
//
// The lock is exclusive across processes: while one process holds it, Lock
// in another process fails or waits. It uses an OS file lock (flock on Unix,
// LockFileEx on Windows), which the kernel releases when the holder exits,
// so a crashed holder never leaves a stale lock behind.
//
// Within a process the lock is re-entrant: Lock on a path the process
// already holds succeeds at once, from any goroutine, and adds a hold. Each
// Lock must be matched by an Unlock, and the lock is released by the last
// Unlock. The lock doesn't exclude goroutines of one process from each other.
// Holds are keyed by the cleaned path (filepath.Clean), so reaching the same
// file through a symlinked dir or a differently cased spelling is a
// different lock within the process, and waits on the first. (On Linux NFS
// mounts, where flock is emulated with per-process locks, it doesn't wait:
// avoid locking one file through two spellings.)
//
// The lock file is created by Lock and removed by the last Unlock. On Unix,
// it isn't removed if the file at the path is no longer the one that was
// locked. On Windows the removal is best-effort: it fails while another
// process has the file open, and that process can then lock it. Lock fails
// if the lock path is a symlink, rather than following it.
//
// Lock writes the holder's PID into the lock file, for diagnostics only: it
// plays no part in locking. It writes only into a file that is empty or
// already holds just a PID, and leaves any other content alone.
//
// On a filesystem without file locking support, such as an NFS mount
// without lock support, Lock fails with ErrUnsupported.
package lockfile

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/retry"
)

// ErrUnsupported is returned by Lockfile.Lock when the filesystem holding
// the lock file doesn't support file locking, as on an NFS mount without lock
// support. The error also wraps the OS error.
var ErrUnsupported = errors.New("file locking not supported")

// unsupportedError is returned when the filesystem doesn't support file
// locking. It matches both ErrUnsupported and the OS error with errors.Is.
// Lock adds the path when it wraps the error.
type unsupportedError struct {
	err error
}

func (e *unsupportedError) Error() string {
	return ErrUnsupported.Error() + ": " + e.err.Error()
}

func (e *unsupportedError) Unwrap() []error {
	return []error{ErrUnsupported, e.err}
}

// Lockfile is the absolute path of a lock file. See the package docs for
// the locking semantics.
type Lockfile string

// New returns a new Lockfile instance. Arg fp must be
// an absolute path (but it's legal for the path to not exist).
func New(fp string) (Lockfile, error) {
	if !filepath.IsAbs(fp) {
		return "", errz.Errorf("lockfile path must be absolute: %s", fp)
	}
	return Lockfile(fp), nil
}

// Lock attempts to acquire the lock, retrying if necessary, until the timeout
// expires. If timeout is zero, Lock makes one attempt, without backoff: if
// another process holds the lock, Lock fails at once. An attempt can still
// start over a bounded number of times, such as after an open that failed
// while another process was removing the lock file. On success, nil is
// returned. An error is returned if the lock cannot be acquired for any reason.
func (l Lockfile) Lock(ctx context.Context, timeout time.Duration) error {
	log := lg.FromContext(ctx).With(lga.Lock, l, lga.Timeout, timeout)

	if err := requireDir(filepath.Dir(string(l))); err != nil {
		return errz.Wrapf(err, "failed to create parent dir of lockfile: %s", string(l))
	}

	if timeout == 0 {
		if err := l.tryLock(); err != nil {
			log.Warn("Failed to acquire lock", lga.Err, err)
			if errors.Is(err, oslock.ErrBusy) {
				return errz.Errorf("locked by other process: %s", l)
			}
			return errz.Wrapf(err, "acquire lock: %s", l)
		}
		lg.Depth(log, slog.LevelDebug, 1, "Acquired lock")
		return nil
	}

	start, attempts := time.Now(), 0

	err := retry.Do(
		ctx, timeout,
		func() error {
			attempts++
			return l.tryLock()
		},
		func(err error) bool { return errors.Is(err, oslock.ErrBusy) },
	)
	if err != nil {
		log.Error(
			"Failed to acquire lock",
			lga.Attempts, attempts,
			lga.Elapsed, time.Since(start),
			lga.Err, err,
		)

		if errors.Is(err, oslock.ErrBusy) {
			return errz.Errorf("locked by other process: %s", l)
		}

		return errz.Wrapf(err, "acquire lock: %s", l)
	}

	lg.Depth(log, slog.LevelDebug, 1, "Acquired lock")
	return nil
}

// Unlock releases a hold on the lock taken by Lock. The lock itself is
// released, and the lock file removed, when the process's last hold is
// released. It is an error to call Unlock without a matching Lock.
func (l Lockfile) Unlock() error {
	heldMu.Lock()
	defer heldMu.Unlock()

	h := heldBy[l.key()]
	if h == nil {
		return errz.Errorf("unlock: lock not held by this process: %s", l)
	}
	if h.n--; h.n > 0 {
		return nil
	}
	delete(heldBy, l.key())
	return release(l.key(), h.f)
}

// key returns the key of l in heldBy, which is also the path that is
// opened and removed. It must be both: filepath.Clean resolves ".."
// lexically, while the OS resolves it after following symlinks, so the raw
// path can name a different file than the key.
func (l Lockfile) key() string {
	return filepath.Clean(string(l))
}

// String returns the Lockfile's absolute path.
func (l Lockfile) String() string {
	return string(l)
}

// LockFunc is a function that encapsulates locking and unlocking.
type LockFunc func(ctx context.Context) (unlock func(), err error)

// held is a lock held by this process.
type held struct {
	// f is the open lock file, which holds the OS lock.
	f *os.File

	// n is the number of Lock calls not yet matched by Unlock.
	n int
}

var (
	// heldMu guards heldBy.
	heldMu sync.Mutex

	// heldBy holds the locks held by this process, keyed by path. There is
	// at most one open lock file per path, which is what makes the lock
	// re-entrant. It also matters on Linux NFS mounts, where flock is
	// emulated with per-process fcntl locks: there, closing any handle on
	// the file would release the process's lock.
	heldBy = map[string]*held{}
)

// tryLock makes one attempt to acquire the lock, returning an error that
// matches oslock.ErrBusy if another process holds it.
func (l Lockfile) tryLock() error {
	heldMu.Lock()
	defer heldMu.Unlock()

	if h := heldBy[l.key()]; h != nil {
		h.n++
		return nil
	}

	f, err := acquire(l.key())
	if err != nil {
		return err
	}
	heldBy[l.key()] = &held{f: f, n: 1}
	return nil
}

// maxAcquireRestarts bounds how many times acquire starts over: after
// locking a file that another process had already removed, after an open
// that failed while another process was removing the file, after finding
// the lock file's dir removed, or after a stale NFS file handle. If any
// pass found the lock file replaced or being removed, other processes are
// taking and releasing the lock, so acquire reports it as busy and Lock
// retries; a condition that persists then surfaces on a later attempt.
// Otherwise the condition isn't going away, and acquire returns it.
const maxAcquireRestarts = 10

// afterOpenHook, if non-nil, is called by acquire between opening the lock
// file and locking it. Tests use it to force a race; it is always nil
// otherwise.
var afterOpenHook func()

// tryLockFn takes the OS lock on an open lock file. Tests replace it to
// simulate filesystem behavior.
var tryLockFn = oslock.TryLock

// openFn opens the lock file. Tests replace it to simulate filesystem
// behavior.
var openFn = openLockFile

// openLockFile opens the lock file at path, creating it if needed. On Unix
// it doesn't follow a symlink at path, so a symlink that appears after
// acquire's check is never followed, and its target never created.
func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|oslock.NoFollow, 0o600)
}

// fileStatFn and pathStatFn stat the locked file and the lock path. Tests
// replace them to simulate filesystem behavior. The lock path is stat'ed
// without following a symlink.
var (
	fileStatFn = (*os.File).Stat
	pathStatFn = os.Lstat
)

// requireDirFn creates a dir and its parents. Tests replace it to simulate
// filesystem behavior.
var requireDirFn = ioz.RequireDir

// requireDir creates dir and its parents if they don't exist. If a parent is
// removed while the dirs below it are being created, as sq cache clear and
// the cache sweep do to an empty dir, creating the dir fails with ENOENT:
// requireDir then starts over, up to maxAcquireRestarts times.
func requireDir(dir string) error {
	var err error
	for range maxAcquireRestarts {
		if err = requireDirFn(dir); err == nil || !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return err
}

// errSymlink is returned by acquire when the lock path is a symlink. Lock
// never follows one: it would write the PID into whatever the symlink points
// to.
var errSymlink = errors.New("lock file is a symlink")

// acquire opens the lock file at path, creating it if needed, and takes the
// OS lock on it without blocking. It returns an error that matches
// oslock.ErrBusy if another process holds the lock.
func acquire(path string) (*os.File, error) {
	// restartErr is why the last pass started over. replaced records
	// whether any pass found the lock file replaced or being removed,
	// meaning other processes are taking and releasing the lock.
	var (
		restartErr error
		replaced   bool
	)
	for range maxAcquireRestarts {
		if fi, err := pathStatFn(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return nil, errz.Err(errSymlink)
		}

		f, err := openFn(path)
		if err != nil {
			switch {
			case oslock.IsSymlinkOpen(err):
				// The error can also mean a symlink loop in a parent dir.
				// Report a symlinked lock file only if that's what it is.
				if fi, errStat := pathStatFn(path); errStat == nil && fi.Mode()&os.ModeSymlink != 0 {
					return nil, errz.Err(errSymlink)
				}
				return nil, errz.Err(err)
			case oslock.IsBusyOpen(err):
				return nil, errz.Err(oslock.ErrBusy)
			case oslock.IsRemovedOpen(path, err):
				// A releasing holder is removing the lock file, which
				// takes moments. Start over rather than report the lock
				// as busy: on Windows, IsRemovedOpen may have created the
				// file, and the next pass most likely locks it, rather
				// than leave it behind unowned when Lock, with a zero
				// timeout, gives up.
				replaced = true
				restartErr = oslock.ErrBusy
				continue
			case errors.Is(err, os.ErrNotExist):
				// The lock file's dir was removed after Lock created it,
				// as sq cache clear does to a cache leaf after releasing
				// its lock. Recreate it and start over.
				if errDir := requireDir(filepath.Dir(path)); errDir != nil {
					return nil, errz.Err(errDir)
				}
				restartErr = err
				continue
			case oslock.IsStale(err):
				restartErr = err
				continue
			default:
				return nil, errz.Err(err)
			}
		}

		if afterOpenHook != nil {
			afterOpenHook()
		}

		if err = tryLockFn(f); err != nil {
			_ = f.Close()
			if oslock.IsStale(err) {
				// On NFS, another host removed the file after we opened it.
				restartErr = err
				continue
			}
			if oslock.IsUnsupported(err) {
				return nil, errz.Err(&unsupportedError{err: err})
			}
			return nil, errz.Err(err)
		}

		// The previous holder removes the lock file when it releases the
		// lock. If it did so after we opened the file, we now hold the lock
		// on a removed file, while a third process can create a new file at
		// path and lock that. So, check that path still names the file we
		// locked, and start over if it doesn't.
		var fiLocked, fiPath os.FileInfo
		if fiLocked, err = fileStatFn(f); err != nil {
			closeLocked(f)
			if oslock.IsStale(err) {
				restartErr = err
				continue
			}
			return nil, errz.Err(err)
		}
		fiPath, err = pathStatFn(path)
		switch {
		case err == nil && os.SameFile(fiLocked, fiPath):
			writePID(f)
			return f, nil
		case err == nil && fiPath.Mode()&os.ModeSymlink != 0:
			// A symlink replaced the lock file after it was opened.
			closeLocked(f)
			return nil, errz.Err(errSymlink)
		case err == nil || errors.Is(err, os.ErrNotExist):
			// The lock file was replaced or removed: another process
			// released the lock.
			closeLocked(f)
			replaced = true
			restartErr = oslock.ErrBusy
		case oslock.IsStale(err):
			closeLocked(f)
			restartErr = err
		default:
			closeLocked(f)
			return nil, errz.Err(err)
		}
	}

	if replaced {
		return nil, errz.Err(oslock.ErrBusy)
	}
	return nil, errz.Err(restartErr)
}

// closeLocked releases the OS lock taken on f, and closes it. Closing alone
// also releases the lock, but Windows documents that it may do so after a
// delay.
func closeLocked(f *os.File) {
	_ = oslock.Unlock(f)
	_ = f.Close()
}

// writePID writes the current process's PID to f, for diagnostics only.
// Errors are ignored, as the content plays no part in locking.
//
// It overwrites only a file that is empty or holds just a PID, as a lock
// file written by sq does. Anything else, such as a file hard-linked at the
// lock path, is left untouched: the lock works the same, and the other
// file's content survives.
func writePID(f *os.File) {
	buf := make([]byte, 32)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return
	}
	if !isPIDContent(buf[:n]) {
		return
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
}

// isPIDContent reports whether b is the content of a lock file written by
// sq: empty, or a PID (1 to 20 ASCII digits) optionally followed by "\n" or
// "\r\n". Content longer than that, as from a partial read of a larger file,
// isn't.
func isPIDContent(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	s := string(b)
	switch {
	case strings.HasSuffix(s, "\r\n"):
		s = s[:len(s)-2]
	case strings.HasSuffix(s, "\n"):
		s = s[:len(s)-1]
	}
	if s == "" || len(s) > 20 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// release releases the OS lock held via f, closes f, and removes the lock
// file at path.
func release(path string, f *os.File) error {
	if oslock.RemoveWhileHeld {
		// Remove the file before releasing the lock, so that no other
		// process can lock the file between the release and the removal.
		// A process already waiting on the removed file restarts; see
		// acquire.
		//
		// Remove it only if path still names the file we locked. If our
		// file was moved or removed while held, for example by an older sq
		// version's sq cache clear moving the cache dir aside, another
		// process may have created and locked a new file at path, which we
		// must not remove.
		var errRm error
		fiLocked, errLocked := f.Stat()
		fiPath, errPath := os.Lstat(path)
		if errLocked == nil && errPath == nil && os.SameFile(fiLocked, fiPath) {
			errRm = os.Remove(path)
		}
		return errz.Append(errz.Err(errRm), errz.Err(f.Close()))
	}

	// The file can't be removed while any handle to it is open, so close
	// our handle first. If another process has opened the file since, the
	// removal fails, the file stays, and that process can lock it. Unlock
	// explicitly before closing: closing also releases the lock, but
	// Windows documents that it may do so after a delay.
	errUnlock := oslock.Unlock(f)
	if err := f.Close(); err != nil {
		return errz.Append(errUnlock, errz.Err(err))
	}
	_ = os.Remove(path)
	return errUnlock
}
