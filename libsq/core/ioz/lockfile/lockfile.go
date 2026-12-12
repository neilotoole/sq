// Package lockfile implements a process-level reader/writer lock backed by a
// lock file.
//
// Lock takes the lock exclusive, and RLock takes it shared. Any number of
// processes can hold the lock shared at once, but while one process holds it
// exclusive, no other process holds it at all: Lock or RLock in another
// process fails or waits. It uses an OS file lock (flock on Unix, LockFileEx
// on Windows), which the kernel releases when the holder exits, so a crashed
// holder never leaves a stale lock behind.
//
// Within a process the lock is re-entrant: Lock or RLock on a path the
// process already holds adds a hold, from any goroutine. Each Lock must be
// matched by an Unlock, and each RLock by an RUnlock, and the lock is
// released when the process's last hold is. The lock doesn't exclude
// goroutines of one process from each other, with one exception: while the
// process holds the lock only shared, Lock is busy, just as if another
// process held it shared. Lock doesn't upgrade a shared lock to exclusive:
// on Linux, a failed upgrade loses the shared lock. The other way round, when
// the process releases its last exclusive hold while shared holds remain,
// the lock is downgraded to shared, atomically on Windows, and on Unix
// without any other process being able to take the lock in between.
// Holds are keyed by the cleaned path (filepath.Clean), so reaching the same
// file through a symlinked dir or a differently cased spelling is a
// different lock within the process, and waits on the first. (On Linux NFS
// mounts, where flock is emulated with per-process locks, it doesn't wait:
// avoid locking one file through two spellings.)
//
// The lock file is created by Lock or RLock, and removed when the process
// releases the lock, unless another process holds it shared. On Unix, it
// isn't removed if the file at the path is no longer the one that was
// locked. On Windows the removal is best-effort: it fails while another
// process has the file open, and that process can then lock it. Lock and
// RLock fail if the lock path is a symlink, rather than following it.
//
// Lock writes the holder's PID into the lock file, for diagnostics only: it
// plays no part in locking. It writes only into a file that is empty or
// already holds just a PID, and leaves any other content alone. RLock
// doesn't write it, as the lock can have several holders.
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

// Lock acquires the lock exclusive, retrying if necessary, until the timeout
// expires. If timeout is zero, Lock makes one attempt, without backoff: if
// another process holds the lock, Lock fails at once. An attempt can still
// start over a bounded number of times, such as after an open that failed
// while another process was removing the lock file. On success, nil is
// returned. An error is returned if the lock cannot be acquired for any reason.
func (l Lockfile) Lock(ctx context.Context, timeout time.Duration) error {
	return l.lock(ctx, timeout, false)
}

// RLock acquires the lock shared, retrying if necessary, until the timeout
// expires. A zero timeout works as for Lock. On success, nil is returned.
// An error is returned if the lock cannot be acquired for any reason.
func (l Lockfile) RLock(ctx context.Context, timeout time.Duration) error {
	return l.lock(ctx, timeout, true)
}

// lock implements Lock and RLock.
func (l Lockfile) lock(ctx context.Context, timeout time.Duration, shared bool) error {
	log := lg.FromContext(ctx).With(lga.Lock, l, lga.Timeout, timeout, "shared", shared)

	if err := requireDir(filepath.Dir(string(l))); err != nil {
		return errz.Wrapf(err, "failed to create parent dir of lockfile: %s", string(l))
	}

	if timeout == 0 {
		if err := l.tryLock(shared); err != nil {
			// A busy lock is expected of a single attempt, which callers
			// such as a retry loop of their own make over and over.
			level := slog.LevelWarn
			if errors.Is(err, oslock.ErrBusy) {
				level = slog.LevelDebug
			}
			log.Log(ctx, level, "Failed to acquire lock", lga.Err, err)
			return l.lockErr(err)
		}
		lg.Depth(log, slog.LevelDebug, 2, "Acquired lock")
		return nil
	}

	start, attempts := time.Now(), 0

	err := retry.Do(
		ctx, timeout,
		func() error {
			attempts++
			return l.tryLock(shared)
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
		return l.lockErr(err)
	}

	lg.Depth(log, slog.LevelDebug, 2, "Acquired lock")
	return nil
}

// ErrBusy is matched, with errors.Is, by the error from Lock or RLock when
// the lock is busy: another process holds it in a conflicting mode, or, for
// Lock, this process holds it only shared.
var ErrBusy = oslock.ErrBusy

// busyError is the error from Lock or RLock when the lock is busy. It
// matches ErrBusy.
type busyError struct {
	msg string
}

func (e *busyError) Error() string {
	return e.msg
}

func (*busyError) Unwrap() error {
	return ErrBusy
}

// lockErr returns the error for a failure of lock with err.
func (l Lockfile) lockErr(err error) error {
	var heldShared *heldSharedError
	switch {
	case errors.As(err, &heldShared):
		return errz.Err(&busyError{msg: "locked shared by this process: " + l.String()})
	case errors.Is(err, oslock.ErrBusy):
		return errz.Err(&busyError{msg: "locked by other process: " + l.String()})
	default:
		return errz.Wrapf(err, "acquire lock: %s", l)
	}
}

// Unlock releases a hold on the lock taken by Lock. If the process still
// holds the lock shared (see RLock), and this was its last exclusive hold,
// the lock is downgraded to shared. The lock itself is released, and the
// lock file removed, when the process's last hold is released. It is an
// error to call Unlock without a matching Lock.
func (l Lockfile) Unlock() error {
	return l.unlock(false)
}

// RUnlock releases a hold on the lock taken by RLock. The lock itself is
// released, and the lock file removed, when the process's last hold is
// released. It is an error to call RUnlock without a matching RLock.
func (l Lockfile) RUnlock() error {
	return l.unlock(true)
}

// unlock implements Unlock and RUnlock.
func (l Lockfile) unlock(shared bool) error {
	heldMu.Lock()
	defer heldMu.Unlock()

	mode := "exclusive"
	if shared {
		mode = "shared"
	}

	h := heldBy[l.key()]
	var n *int
	switch {
	case h == nil:
	case shared:
		n = &h.nShared
	default:
		n = &h.nExcl
	}
	if n == nil || *n == 0 {
		return errz.Errorf("unlock: lock not held %s by this process: %s", mode, l)
	}

	*n--
	switch {
	case h.nExcl > 0:
		return nil
	case h.nShared > 0:
		if !h.excl {
			return nil
		}
		// The process's last exclusive hold is gone, but shared holds
		// remain: downgrade the lock. If that fails on Windows, the lock
		// stays exclusive, which still excludes every process that the
		// shared lock would, and a later Unlock tries again. On Unix, a
		// failed downgrade may have released the lock (see
		// oslock.Downgrade), and another process may hold it now. Then f is
		// closed, but the lock file is left in place, as it may be the
		// other process's, and the remaining holds hold nothing (see
		// held.f).
		err := downgradeFn(h.f)
		if err == nil && oslock.RemoveWhileHeld && !isFileAt(h.f, l.key()) {
			// The conversion may have let another process take the lock in
			// between (see oslock.Downgrade), and remove the lock file
			// before releasing it. Then f's shared lock is on the removed
			// file, and excludes no one.
			err = errz.Wrap(oslock.ErrLost, "lock file removed during downgrade")
		}
		if err != nil {
			if errors.Is(err, oslock.ErrLost) {
				_ = h.f.Close()
				h.f, h.excl = nil, false
			}
			return errz.Wrapf(err, "unlock: downgrade lock to shared: %s", l)
		}
		h.excl = false
		return nil
	default:
		delete(heldBy, l.key())
		if h.f == nil {
			// The lock was lost: there's nothing to release.
			return nil
		}
		return release(l.key(), h.f, h.excl)
	}
}

// key returns the key of l in heldBy, which is also the path that is
// opened and removed. It must be both: filepath.Clean resolves ".."
// lexically, while the OS resolves it after following symlinks, so the raw
// path can name a different file than the key.
func (l Lockfile) key() string {
	return filepath.Clean(string(l))
}

// HeldByProcess reports whether this process holds the lock, shared or
// exclusive.
func (l Lockfile) HeldByProcess() bool {
	heldMu.Lock()
	defer heldMu.Unlock()
	return heldBy[l.key()] != nil
}

// String returns the Lockfile's absolute path.
func (l Lockfile) String() string {
	return string(l)
}

// LockFunc is a function that encapsulates locking and unlocking.
type LockFunc func(ctx context.Context) (unlock func(), err error)

// held is a lock held by this process.
type held struct {
	// f is the open lock file, which holds the OS lock. It's nil if a
	// failed downgrade lost the lock (see unlock): the process's remaining
	// holds then hold nothing, and the process can't take the lock again
	// until they're released.
	f *os.File

	// nExcl is the number of Lock calls not yet matched by Unlock.
	nExcl int

	// nShared is the number of RLock calls not yet matched by RUnlock.
	nShared int

	// excl is true if the OS lock on f is exclusive, and false if it's
	// shared.
	excl bool
}

// errLost is returned by tryLock while the process's holds on a lost lock
// remain: see held.f.
var errLost = errors.New("lock lost by a failed downgrade, and not yet released by this process")

// heldSharedError is returned by tryLock when Lock is called while this
// process holds the lock only shared. It matches oslock.ErrBusy, so Lock
// retries until the process's shared holds are released or the timeout
// expires.
type heldSharedError struct{}

func (*heldSharedError) Error() string {
	return "lock held shared by this process"
}

func (*heldSharedError) Unwrap() error {
	return oslock.ErrBusy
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

// tryLock makes one attempt to acquire the lock, shared or exclusive,
// returning an error that matches oslock.ErrBusy if another process holds
// it, or if this process holds it only shared and shared is false.
func (l Lockfile) tryLock(shared bool) error {
	heldMu.Lock()
	defer heldMu.Unlock()

	if h := heldBy[l.key()]; h != nil {
		switch {
		case h.f == nil:
			return errz.Err(errLost)
		case shared:
			h.nShared++
		case h.excl:
			h.nExcl++
		default:
			return errz.Err(&heldSharedError{})
		}
		return nil
	}

	f, err := acquire(l.key(), shared)
	if err != nil {
		return err
	}
	h := &held{f: f, excl: !shared}
	if shared {
		h.nShared = 1
	} else {
		h.nExcl = 1
	}
	heldBy[l.key()] = h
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

// tryLockFn, tryRLockFn and downgradeFn take the OS lock on an open lock
// file exclusive, take it shared, and downgrade it from exclusive to shared.
// Tests replace them to simulate filesystem behavior.
var (
	tryLockFn   = oslock.TryLock
	tryRLockFn  = oslock.TryRLock
	downgradeFn = oslock.Downgrade
)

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
// OS lock on it, shared or exclusive, without blocking. It returns an error
// that matches oslock.ErrBusy if another process holds the lock in a mode
// that conflicts.
func acquire(path string, shared bool) (*os.File, error) {
	lockFn := tryLockFn
	if shared {
		lockFn = tryRLockFn
	}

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

		if err = lockFn(f); err != nil {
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
			if !shared {
				writePID(f)
			}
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

// isFileAt reports whether path names the file that f has open.
func isFileAt(f *os.File, path string) bool {
	fiLocked, err := fileStatFn(f)
	if err != nil {
		return false
	}
	fiPath, err := pathStatFn(path)
	return err == nil && os.SameFile(fiLocked, fiPath)
}

// release releases the OS lock held via f, exclusive if excl is true and
// shared otherwise, closes f, and removes the lock file at path, unless
// another process holds the lock shared.
func release(path string, f *os.File, excl bool) error {
	if oslock.RemoveWhileHeld {
		if !excl {
			// Another process may hold the lock shared too, and removing the
			// file would let a third process create a new file at path and
			// lock it exclusive. So convert to exclusive first: that succeeds
			// only if no other process holds the lock. If it fails, leave the
			// file for the other holders: closing f releases the lock (a
			// failed conversion may already have, on Linux).
			if err := tryLockFn(f); err != nil {
				return errz.Err(f.Close())
			}
		}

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
