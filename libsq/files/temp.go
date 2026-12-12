package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
)

// tempDirPrefix is the name prefix of the temp dir that each Files instance
// creates in the temp dir passed to New. See newTempDir.
const tempDirPrefix = "files_"

// tempLockName is the name of the lock file in a Files instance's temp dir.
// The instance holds the lock until Close removes the dir, so that
// sweepTempDirs, in another process, leaves the dir alone.
const tempLockName = "pid.lock"

// tempDirMinSweepAge is how old a temp dir must be for sweepTempDirs to
// remove it.
const tempDirMinSweepAge = time.Minute

// newTempDirAttempts is how many dirs newTempDir tries to lock, when a
// sweep in another process takes the lock of each one first, before it goes
// on with an unlocked dir.
const newTempDirAttempts = 3

// newTempDir creates a new, unique dir in parent for a Files instance, and
// takes its lock (see tempLockName). If the lock can't be taken, as on a
// filesystem without file locking, the dir is returned with an empty lock,
// and without a lock file: sweepTempDirs never removes a dir that has no lock
// file.
func newTempDir(ctx context.Context, parent string) (dir string, lock lockfile.Lockfile, err error) {
	log := lg.FromContext(ctx)
	if err = ioz.RequireDir(parent); err != nil {
		return "", "", err
	}

	mkdir := func() (string, error) {
		d, errMk := os.MkdirTemp(parent, fmt.Sprintf("%s%d_*", tempDirPrefix, os.Getpid()))
		return d, errz.Err(errMk)
	}

	for range newTempDirAttempts {
		if dir, err = mkdir(); err != nil {
			return "", "", err
		}

		lockPath := filepath.Join(dir, tempLockName)
		if lock, err = lockfile.New(lockPath); err == nil {
			err = lock.Lock(ctx, 0)
		}
		switch {
		case err == nil:
			return dir, lock, nil
		case errors.Is(err, lockfile.ErrBusy):
			// A sweep in another process took the lock after Lock created
			// the lock file, and before Lock locked it. That requires the
			// sweep's age check to fail, as when this process was suspended
			// for over a minute in between. The sweep is removing the dir:
			// leave it to the sweep, and create another.
			log.Warn("Temp dir is being swept: creating another", lga.Dir, dir, lga.Err, err)
			continue
		default:
			// A failed Lock can leave the lock file behind, unlocked. Remove
			// it, or else sweepTempDirs could remove the dir while it's in
			// use.
			log.Warn("Failed to lock temp dir: it won't be protected from sweeps", lga.Dir, dir, lga.Err, err)
			_ = os.Remove(lockPath)
			return dir, "", nil
		}
	}

	// Rather than fail over housekeeping, go on with a dir that has no lock
	// file, which no sweep removes.
	if dir, err = mkdir(); err != nil {
		return "", "", err
	}
	log.Warn("Failed to lock temp dir: it won't be protected from sweeps", lga.Dir, dir)
	return dir, "", nil
}

// removeTempDir removes fs's temp dir. It first empties the dir while still
// holding the dir's lock, then releases the lock, which removes the lock
// file, and then removes the dir. The lock file can't be removed while it's
// open on Windows, so the dir can't be removed in one go while locked.
func (fs *Files) removeTempDir() error {
	if fs.tempLock != "" {
		// An error here is reported by removeUnlockedDir, which tries again.
		_ = removeAllExcept(fs.tempDir, tempLockName)
		if err := fs.tempLock.Unlock(); err != nil {
			fs.log.Warn("Unlock files temp dir", lga.Dir, fs.tempDir, lga.Err, err)
		}
		fs.tempLock = ""
	}
	return errz.Wrap(removeUnlockedDir(fs.tempDir, true), "remove files temp dir")
}

// removeUnlockedDir removes dir, a temp dir whose lock has been released:
// with its contents if all is true, and only if it's empty otherwise. If the
// removal fails, as on Windows while another program has a file in dir open,
// it puts back an empty lock file, if dir still exists, so that a later
// sweepTempDirs tries again. Without the lock file, sweepTempDirs would
// never remove the dir.
func removeUnlockedDir(dir string, all bool) error {
	remove := os.Remove
	if all {
		remove = os.RemoveAll
	}
	err := remove(dir)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, errStat := os.Lstat(dir); errStat == nil {
		lockPath := filepath.Join(dir, tempLockName)
		if f, errCreate := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); errCreate == nil {
			_ = f.Close()
		}
	}
	return errz.Err(err)
}

// sweepTempDirs removes the temp dirs of other Files instances, in the
// parent of fs's temp dir, whose lock no process holds. An instance holds
// its dir's lock until Close removes the dir, so such a dir was left behind
// by a process that was killed, or crashed. For example, the shell kills sq
// with SIGPIPE in "sq '@a.t | join(@b.t, .id)' | head" when head exits.
//
// A dir with no lock file is left alone, as its owner may have failed to
// lock it (see newTempDir). So is a dir modified in the last
// tempDirMinSweepAge: an instance creates its dir before it locks it, and in
// between, the sweep could take the lock. In this process, as the lock is
// re-entrant, the instance would then go on to share the sweep's hold, and
// have its dir deleted. A dir whose lock this process holds is left alone.
func (fs *Files) sweepTempDirs(ctx context.Context) {
	parent := filepath.Dir(fs.tempDir)
	log := fs.log.With(lga.Dir, parent)

	entries, err := os.ReadDir(parent)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn("Sweep temp dirs", lga.Err, err)
		}
		return
	}

	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), tempDirPrefix) {
			continue
		}
		dir := filepath.Join(parent, entry.Name())
		if dir == fs.tempDir {
			continue
		}
		if info, errInfo := entry.Info(); errInfo != nil || time.Since(info.ModTime()) < tempDirMinSweepAge {
			continue
		}

		lockPath := filepath.Join(dir, tempLockName)
		if _, err = os.Lstat(lockPath); err != nil {
			continue
		}
		lock, err := lockfile.New(lockPath)
		if err != nil || lock.HeldByProcess() {
			continue
		}
		if err = lock.Lock(ctx, 0); err != nil {
			// Most likely, the dir's owner is still running.
			continue
		}

		// An error here is reported by removeUnlockedDir, which tries again.
		// Once the lock is released, the dir is removed only if it's empty:
		// if this sweep got in ahead of an owner that was suspended at
		// startup (see newTempDir), the owner may have locked it again
		// and gone on to use it.
		_ = removeAllExcept(dir, tempLockName)
		if err = lock.Unlock(); err != nil {
			log.Debug("Sweep temp dir: unlock", lga.Path, dir, lga.Err, err)
		}
		if err = removeUnlockedDir(dir, false); err != nil {
			log.Debug("Sweep temp dir: skipped", lga.Path, dir, lga.Err, err)
			continue
		}
		log.Info("Swept temp dir", lga.Path, dir)
	}
}

// removeAllExcept removes every entry of dir, except the one named keep.
func removeAllExcept(dir, keep string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errz.Err(err)
	}

	var errs error
	for _, entry := range entries {
		if entry.Name() == keep {
			continue
		}
		errs = errz.Append(errs, errz.Err(os.RemoveAll(filepath.Join(dir, entry.Name()))))
	}
	return errs
}
