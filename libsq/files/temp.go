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

// newTempDir creates a new, unique dir in parent for a Files instance, and
// takes its lock (see tempLockName). If the lock can't be taken, as on a
// filesystem without file locking, the dir is returned with an empty lock,
// and without a lock file: sweepTempDirs never removes a dir that has no lock
// file.
func newTempDir(ctx context.Context, parent string) (dir string, lock lockfile.Lockfile, err error) {
	if err = ioz.RequireDir(parent); err != nil {
		return "", "", err
	}

	if dir, err = os.MkdirTemp(parent, fmt.Sprintf("%s%d_*", tempDirPrefix, os.Getpid())); err != nil {
		return "", "", errz.Err(err)
	}

	lockPath := filepath.Join(dir, tempLockName)
	if lock, err = lockfile.New(lockPath); err == nil {
		err = lock.Lock(ctx, 0)
	}
	if err != nil {
		// A failed Lock can leave the lock file behind, unlocked. Remove it,
		// or else sweepTempDirs could remove the dir while it's in use.
		lg.FromContext(ctx).Warn("Failed to lock temp dir: it won't be protected from sweeps",
			lga.Dir, dir, lga.Err, err)
		_ = os.Remove(lockPath)
		return dir, "", nil
	}

	return dir, lock, nil
}

// removeTempDir removes fs's temp dir. It first empties the dir while still
// holding the dir's lock, then releases the lock, which removes the lock
// file, and then removes the dir. The lock file can't be removed while it's
// open on Windows, so the dir can't be removed in one go while locked.
func (fs *Files) removeTempDir() error {
	var err error
	if fs.tempLock != "" {
		err = removeAllExcept(fs.tempDir, tempLockName)
		err = errz.Append(err, fs.tempLock.Unlock())
		fs.tempLock = ""
	}
	return errz.Append(err, errz.Wrap(os.RemoveAll(fs.tempDir), "remove files temp dir"))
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

		err = removeAllExcept(dir, tempLockName)
		err = errz.Append(err, lock.Unlock())
		if err == nil {
			err = errz.Err(os.Remove(dir))
		}
		if err != nil {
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
