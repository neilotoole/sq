package lockfile_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/internal/oslock"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/testh/tu"
)

// Envars that switch the test binary into a helper process. See TestMain.
const (
	envHelper     = "SQ_TEST_LOCKFILE_HELPER" // "hold" or "contend"
	envPath       = "SQ_TEST_LOCKFILE_PATH"
	envMarker     = "SQ_TEST_LOCKFILE_MARKER"
	envIterations = "SQ_TEST_LOCKFILE_ITERATIONS"
	envShared     = "SQ_TEST_LOCKFILE_SHARED" // "1" to use RLock, "downgrade" to downgrade
)

func TestMain(m *testing.M) {
	switch os.Getenv(envHelper) {
	case "":
		os.Exit(m.Run())
	case "hold":
		os.Exit(helperHold())
	case "contend":
		os.Exit(helperContend())
	default:
		fmt.Fprintf(os.Stderr, "unknown %s: %s\n", envHelper, os.Getenv(envHelper))
		os.Exit(2)
	}
}

// helperHold acquires the lock, shared if envShared is "1", prints
// "locked", and holds the lock until stdin is closed.
func helperHold() int {
	lf := lockfile.Lockfile(os.Getenv(envPath))
	lock, unlock := lf.Lock, lf.Unlock
	if os.Getenv(envShared) == "1" {
		lock, unlock = lf.RLock, lf.RUnlock
	}
	if err := lock(context.Background(), 0); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if _, err := fmt.Fprintln(os.Stdout, "locked"); err != nil {
		return 2
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := unlock(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}

// helperContend acquires and releases the lock repeatedly. While it holds
// the lock, it creates a marker file exclusively; if the marker already
// exists, another process holds the lock at the same time, and the helper
// fails with exit code 3.
//
// If envShared is "1", the helper takes the lock shared instead, and while
// it holds the lock, it creates a reader marker of its own, in the marker's
// dir; if the marker exists, a process holds the lock exclusive at the
// same time, and the helper fails with exit code 3. An exclusive holder
// fails the same way if it finds a reader marker.
func helperContend() int {
	lf := lockfile.Lockfile(os.Getenv(envPath))
	marker := os.Getenv(envMarker)
	n, err := strconv.Atoi(os.Getenv(envIterations))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	switch os.Getenv(envShared) {
	case "1":
		return helperContendShared(lf, marker, n)
	case "downgrade":
		return helperContendDowngrade(lf, marker, n)
	}

	for range n {
		if err = lf.Lock(context.Background(), time.Minute); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "two holders:", err)
			return 3
		}
		_ = f.Close()
		if readers := readerMarkers(marker); len(readers) > 0 {
			fmt.Fprintln(os.Stderr, "exclusive holder with shared holders:", readers)
			return 3
		}
		time.Sleep(time.Millisecond)
		if err = os.Remove(marker); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err = lf.Unlock(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	return 0
}

// readerMarkerPrefix is the name prefix of the marker files that shared
// holders create, in the marker's dir. See helperContend.
const readerMarkerPrefix = "reader."

// readerMarkers returns the names of the reader markers next to marker.
func readerMarkers(marker string) []string {
	entries, _ := os.ReadDir(filepath.Dir(marker))
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), readerMarkerPrefix) {
			names = append(names, e.Name())
		}
	}
	return names
}

// helperContendShared is helperContend for a shared holder.
func helperContendShared(lf lockfile.Lockfile, marker string, n int) int {
	readerMarker := filepath.Join(filepath.Dir(marker), readerMarkerPrefix+strconv.Itoa(os.Getpid()))
	for range n {
		if err := lf.RLock(context.Background(), time.Minute); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := os.WriteFile(readerMarker, nil, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if fileExists(marker) {
			fmt.Fprintln(os.Stderr, "shared holder with exclusive holder")
			return 3
		}
		time.Sleep(time.Millisecond)
		if err := os.Remove(readerMarker); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := lf.RUnlock(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	return 0
}

// helperContendDowngrade is helperContend for a holder that writes data
// while it holds the lock exclusive, and then downgrades the lock and reads
// the data back. The data file is the marker. If the data isn't what the
// helper wrote, another process wrote it in between, holding the lock
// exclusive while it was being downgraded, and the helper fails with exit
// code 3.
func helperContendDowngrade(lf lockfile.Lockfile, marker string, n int) int {
	for i := range n {
		if err := lf.Lock(context.Background(), time.Minute); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		want := fmt.Sprintf("%d.%d", os.Getpid(), i)
		if err := os.WriteFile(marker, []byte(want), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := lf.RLock(context.Background(), 0); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := lf.Unlock(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		time.Sleep(time.Millisecond)
		got, err := os.ReadFile(marker)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if string(got) != want {
			fmt.Fprintf(os.Stderr, "data written while the lock was downgraded: want %s, got %s\n", want, got)
			return 3
		}
		if err := lf.RUnlock(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	return 0
}

// holderProc is a helper process that holds a lock.
type holderProc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

// startHolder starts a helper process that acquires the lock at fp
// exclusive, and returns once the helper holds it.
func startHolder(t *testing.T, fp string) *holderProc {
	t.Helper()
	return startHolderMode(t, fp, false)
}

// startHolderMode is like startHolder, but acquires the lock shared if
// shared is true.
func startHolderMode(t *testing.T, fp string, shared bool) *holderProc {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), envHelper+"=hold", envPath+"="+fp)
	if shared {
		cmd.Env = append(cmd.Env, envShared+"=1")
	}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "locked", strings.TrimSpace(line))
	return &holderProc{cmd: cmd, stdin: stdin}
}

func newLockfile(t *testing.T) (lockfile.Lockfile, string) {
	t.Helper()
	fp := filepath.Join(tu.TempDir(t), "pid.lock")
	lf, err := lockfile.New(fp)
	require.NoError(t, err)
	return lf, fp
}

func TestNew(t *testing.T) {
	t.Run("absolute_ok", func(t *testing.T) {
		fp := filepath.Join(tu.TempDir(t), "pid.lock")
		lf, err := lockfile.New(fp)
		require.NoError(t, err)
		require.Equal(t, fp, lf.String())
	})

	t.Run("absolute_nonexistent_ok", func(t *testing.T) {
		// New must accept an absolute path that doesn't exist yet.
		fp := filepath.Join(tu.TempDir(t), "no_such_dir", "pid.lock")
		lf, err := lockfile.New(fp)
		require.NoError(t, err)
		require.Equal(t, fp, lf.String())
	})

	t.Run("relative_error", func(t *testing.T) {
		_, err := lockfile.New(filepath.Join("relative", "pid.lock"))
		require.Error(t, err)
	})
}

func TestLockfile_Lock_noTimeout(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.Unlock())
	require.False(t, lockfiletest.Held(t, fp))
}

func TestLockfile_Lock_createsParentDir(t *testing.T) {
	// The parent dir doesn't exist yet; Lock must create it.
	fp := filepath.Join(tu.TempDir(t), "sub", "nested", "pid.lock")
	lf, err := lockfile.New(fp)
	require.NoError(t, err)

	require.NoError(t, lf.Lock(context.Background(), 0))
	t.Cleanup(func() { _ = lf.Unlock() })
	require.True(t, fileExists(filepath.Dir(fp)), "parent dir should be created")
}

func TestLockfile_Lock_withTimeout_success(t *testing.T) {
	lf, _ := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), time.Second))
	require.NoError(t, lf.Unlock())
}

func TestLockfile_Lock_writesPID(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	t.Cleanup(func() { _ = lf.Unlock() })

	b, err := os.ReadFile(fp)
	require.NoError(t, err)
	require.Equal(t, strconv.Itoa(os.Getpid())+"\n", string(b))
}

func TestLockfile_Unlock_removesFile(t *testing.T) {
	// Callers rely on Unlock removing the file: for example, the ingest
	// cache clear removes a leaf dir once its pid.lock is gone.
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.True(t, fileExists(fp))
	require.NoError(t, lf.Unlock())
	require.False(t, fileExists(fp))
}

// TestLockfile_Lock_ignoresPIDInFile verifies that the file's content plays
// no part in locking. A leftover file naming a live process (for example, a
// PID reused after the holder crashed, or a file written by an older sq) is
// not treated as held.
func TestLockfile_Lock_ignoresPIDInFile(t *testing.T) {
	ppid := strconv.Itoa(os.Getppid())
	testCases := map[string]string{
		"lf":         ppid + "\n",
		"crlf":       ppid + "\r\n",
		"no_eol":     ppid,
		"max_digits": strings.Repeat("9", 20) + "\n",
	}
	for name, content := range testCases {
		t.Run(name, func(t *testing.T) {
			lf, fp := newLockfile(t)
			require.NoError(t, os.WriteFile(fp, []byte(content), 0o600))

			require.NoError(t, lf.Lock(context.Background(), 0))
			b, err := os.ReadFile(fp)
			require.NoError(t, err)
			require.Equal(t, strconv.Itoa(os.Getpid())+"\n", string(b), "a stale PID is overwritten")
			require.NoError(t, lf.Unlock())
		})
	}
}

// TestLockfile_Lock_otherContentKept verifies that Lock doesn't overwrite a
// lock file whose content isn't a PID, such as a file hard-linked at the
// lock path: writing the PID would destroy the other name's content.
func TestLockfile_Lock_otherContentKept(t *testing.T) {
	testCases := map[string]string{
		"text":            "precious\n",
		"padded_text":     strings.Repeat("\n", 40) + "precious\n",
		"negative_number": "-17\n",
		"signed_number":   "+5\n",
		"long_number":     strings.Repeat("0", 32) + "1\n",
		"21_digits":       strings.Repeat("1", 21) + "\n",
		"number_and_text": "42 precious\n",
		"bare_cr":         "42\r",
		"only_newline":    "\n",
		"newlines":        "\n\n",
		"spaces":          "  \n",
		"pid_two_lines":   "42\n\n",
		"leading_space":   " 42\n",
		"trailing_space":  "42 \n",
	}
	for name, content := range testCases {
		t.Run(name, func(t *testing.T) {
			dir := tu.TempDir(t)
			backup := filepath.Join(dir, "sq.yml.bak")
			require.NoError(t, os.WriteFile(backup, []byte(content), 0o600))
			fp := filepath.Join(dir, "config.pid.lock")
			require.NoError(t, os.Link(backup, fp))

			lf := lockfile.Lockfile(fp)
			require.NoError(t, lf.Lock(context.Background(), 0))
			require.True(t, lockfiletest.Held(t, fp))
			require.NoError(t, lf.Unlock())

			b, err := os.ReadFile(backup)
			require.NoError(t, err)
			require.Equal(t, content, string(b))
		})
	}
}

func TestLockfile_Lock_noTimeout_busy(t *testing.T) {
	lf, fp := newLockfile(t)
	lockfiletest.Hold(t, fp)

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err, "lock held elsewhere must fail")
	require.Contains(t, err.Error(), "locked by other process")
}

func TestLockfile_Lock_withTimeout_busy(t *testing.T) {
	lf, fp := newLockfile(t)
	lockfiletest.Hold(t, fp)

	// A busy lock under a timeout must retry and then fail with the "locked by
	// other process" error. No wall-clock assertion: timing is
	// scheduler-dependent.
	err := lf.Lock(context.Background(), 250*time.Millisecond)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
}

func TestLockfile_Lock_withTimeout_released(t *testing.T) {
	// The holder releases while Lock is retrying: Lock must then succeed.
	lf, fp := newLockfile(t)
	release := lockfiletest.Hold(t, fp)
	time.AfterFunc(150*time.Millisecond, release)

	require.NoError(t, lf.Lock(context.Background(), 10*time.Second))
	require.NoError(t, lf.Unlock())
}

func TestLockfile_Lock_contextCancelled(t *testing.T) {
	lf, fp := newLockfile(t)
	lockfiletest.Hold(t, fp)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := lf.Lock(ctx, time.Minute)
	require.ErrorIs(t, err, context.Canceled, "a canceled context must abort the retry loop")
}

func TestLockfile_Lock_requireDirFails(t *testing.T) {
	// A regular file sits where the lockfile's parent dir would need to be.
	blocker := filepath.Join(tu.TempDir(t), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))

	fp := filepath.Join(blocker, "pid.lock")
	lf, err := lockfile.New(fp)
	require.NoError(t, err)

	err = lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "parent dir")
}

func TestLockfile_Lock_withTimeout_acquireError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("requires non-root on a permission-enforcing filesystem")
	}
	// The parent dir exists but is not writable, so the lock file can't be
	// created. This is not a busy lock, so it fails without retrying, and
	// isn't reported as held by another process.
	dir := filepath.Join(tu.TempDir(t), "readonly")
	require.NoError(t, os.Mkdir(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // so TempDir cleanup can remove it

	lf, err := lockfile.New(filepath.Join(dir, "pid.lock"))
	require.NoError(t, err)

	err = lf.Lock(context.Background(), 200*time.Millisecond)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "locked by other process")
}

func TestLockfile_Unlock_notHeld(t *testing.T) {
	lf, _ := newLockfile(t)
	require.Error(t, lf.Unlock())
}

func TestLockfile_LockUnlockRelock(t *testing.T) {
	lf, _ := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())
	// After unlocking, the lock can be acquired again.
	require.NoError(t, lf.Lock(context.Background(), time.Second))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_reentrant verifies that the lock is re-entrant within a
// process: each Lock must be matched by an Unlock, and the lock is released
// by the last Unlock, not the first.
func TestLockfile_reentrant(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Lock(context.Background(), 0))

	require.NoError(t, lf.Unlock())
	require.True(t, lockfiletest.Held(t, fp), "inner Unlock must not release the lock")
	require.True(t, fileExists(fp))

	require.NoError(t, lf.Unlock())
	require.False(t, lockfiletest.Held(t, fp))
	require.Error(t, lf.Unlock(), "more Unlocks than Locks")
}

// TestLockfile_reentrant_distinctValues verifies that re-entry is keyed on
// the path, not on the Lockfile value.
func TestLockfile_reentrant_distinctValues(t *testing.T) {
	lf1, fp := newLockfile(t)
	lf2, err := lockfile.New(fp)
	require.NoError(t, err)

	require.NoError(t, lf1.Lock(context.Background(), 0))
	require.NoError(t, lf2.Lock(context.Background(), 0))
	require.NoError(t, lf1.Unlock())
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf2.Unlock())
	require.False(t, lockfiletest.Held(t, fp))
}

// TestLockfile_reentrant_uncleanPath verifies that re-entry is keyed on the
// cleaned path, so two spellings of one path are the same lock.
func TestLockfile_reentrant_uncleanPath(t *testing.T) {
	lf1, fp := newLockfile(t)
	sep := string(filepath.Separator)
	lf2 := lockfile.Lockfile(filepath.Dir(fp) + sep + "." + sep + filepath.Base(fp))
	require.NotEqual(t, lf1.String(), lf2.String())

	require.NoError(t, lf1.Lock(context.Background(), 0))
	require.NoError(t, lf2.Lock(context.Background(), 0), "same path, so re-entry")
	require.NoError(t, lf2.Unlock())
	require.NoError(t, lf1.Unlock())
	require.False(t, lockfiletest.Held(t, fp))
}

func TestLockfile_reentrant_concurrent(t *testing.T) {
	lf, fp := newLockfile(t)

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 50 {
				if err := lf.Lock(context.Background(), time.Second); err != nil {
					t.Error(err)
					return
				}
				if err := lf.Unlock(); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	require.False(t, lockfiletest.Held(t, fp))
	require.False(t, fileExists(fp))
}

// TestLockfile_otherProcess verifies that a lock held by another process
// excludes this one, until the other process releases it.
func TestLockfile_otherProcess(t *testing.T) {
	lf, fp := newLockfile(t)
	h := startHolder(t, fp)

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")

	require.NoError(t, h.stdin.Close()) // The helper unlocks and exits.
	require.NoError(t, h.cmd.Wait())

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_otherProcessKilled verifies that a lock held by a process
// that dies without unlocking is released by the OS, so the next Lock
// succeeds without waiting.
func TestLockfile_otherProcessKilled(t *testing.T) {
	lf, fp := newLockfile(t)
	h := startHolder(t, fp)

	require.NoError(t, h.cmd.Process.Kill())
	err := h.cmd.Wait()
	var exitErr *exec.ExitError
	require.True(t, errors.As(err, &exitErr), "helper should have been killed: %v", err)

	require.True(t, fileExists(fp), "a killed holder leaves its lock file behind")
	// The OS releases a dead process's locks, but on Windows possibly after a
	// short delay, so allow Lock a little time.
	require.NoError(t, lf.Lock(context.Background(), 5*time.Second))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_fileRemovedBeforeLocked covers the race where the
// holder releases the lock and removes the lock file after Lock opened the
// file but before it locked it. Lock then holds a lock on a removed file,
// which excludes no one, so it must detect that and start over.
func TestLockfile_Lock_fileRemovedBeforeLocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows, a file can't be removed while a handle to it is open")
	}
	lf, fp := newLockfile(t)
	release := lockfiletest.Hold(t, fp)

	var fired bool
	restore := lockfile.SetAfterOpenHook(func() {
		if fired {
			return
		}
		fired = true
		// The other holder releases, removing the file, as Unlock does.
		require.NoError(t, os.Remove(fp))
		release()
	})
	t.Cleanup(restore)

	require.NoError(t, lf.Lock(context.Background(), 0))
	t.Cleanup(func() { _ = lf.Unlock() })
	require.True(t, fired)
	require.True(t, fileExists(fp), "Lock must hold the lock on a file at the path")
	require.True(t, lockfiletest.Held(t, fp))
}

// TestLockfile_Unlock_fileReplaced covers the lock file's dir being moved
// aside while a lock in it is held, as an older sq version's sq cache clear
// did: another process then creates and locks a new lock file at the same
// path. The first holder's Unlock must not
// remove the new file, or a third process could lock yet another new file
// while the second still holds its lock.
func TestLockfile_Unlock_fileReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows, a dir can't be moved while a file in it is open")
	}
	root := tu.TempDir(t)
	dir := filepath.Join(root, "cache")
	fp := filepath.Join(dir, "pid.lock")
	lf, err := lockfile.New(fp)
	require.NoError(t, err)
	require.NoError(t, lf.Lock(context.Background(), 0))

	require.NoError(t, os.Rename(dir, filepath.Join(root, "moved")))
	lockfiletest.Hold(t, fp)

	require.NoError(t, lf.Unlock())
	require.True(t, fileExists(fp), "Unlock must not remove another holder's lock file")
	require.True(t, lockfiletest.Held(t, fp))
}

// TestLockfile_Unlock_fileRemoved verifies that Unlock succeeds if the lock
// file was removed while held.
func TestLockfile_Unlock_fileRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows, a file can't be removed while a handle to it is open")
	}
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, os.Remove(fp))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_unsupported verifies that a filesystem without file
// locking support fails Lock at once with ErrUnsupported, keeping the OS
// error, rather than retrying until the timeout.
func TestLockfile_Lock_unsupported(t *testing.T) {
	var calls int
	t.Cleanup(lockfile.SetTryLockFn(func(*os.File) error {
		calls++
		return syscall.ENOSYS
	}))

	lf, _ := newLockfile(t)
	err := lf.Lock(context.Background(), time.Minute)
	require.Error(t, err)
	require.ErrorIs(t, err, lockfile.ErrUnsupported)
	require.ErrorIs(t, err, syscall.ENOSYS)
	require.Equal(t, 1, calls, "an unsupported filesystem must not be retried")
	require.Equal(t,
		"acquire lock: "+lf.String()+": file locking not supported: "+syscall.ENOSYS.Error(),
		err.Error())
}

// TestLockfile_Lock_dirRemovedWhileWaiting covers a waiter whose lock dir
// is removed while it waits: sq cache clear @handle releases a cache leaf's
// lock, removing the lock file, and then removes the leaf dir. The waiter's
// next attempt must recreate the dir and take the lock.
func TestLockfile_Lock_dirRemovedWhileWaiting(t *testing.T) {
	lf, fp := newLockfile(t)
	var calls int
	t.Cleanup(lockfile.SetTryLockFn(func(f *os.File) error {
		calls++
		if calls > 1 {
			return oslock.TryLock(f)
		}
		// The first attempt finds the lock busy. Meanwhile the holder
		// releases it and removes the lock file and its dir.
		_ = f.Close()
		require.NoError(t, os.Remove(fp))
		require.NoError(t, os.Remove(filepath.Dir(fp)))
		return oslock.ErrBusy
	}))

	require.NoError(t, lf.Lock(context.Background(), 10*time.Second))
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_symlinkDotDot verifies that the lock is taken on the
// file that the cleaned path names. filepath.Clean resolves ".." lexically,
// but the OS resolves it after following symlinks, so a path through a
// symlink and ".." names a different file before and after cleaning. The
// process's holds are keyed by the cleaned path, so locking the other file
// would let another process lock the cleaned path's file while this process
// believes it holds it.
func TestLockfile_Lock_symlinkDotDot(t *testing.T) {
	root := tu.TempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "real", "sub"), 0o700))
	symlinkOrSkip(t, filepath.Join(root, "real", "sub"), filepath.Join(root, "link"))

	// Not filepath.Join, which would clean away the "..".
	sep := string(filepath.Separator)
	lf := lockfile.Lockfile(root + sep + "link" + sep + ".." + sep + "x.lock")
	require.NotEqual(t, filepath.Clean(lf.String()), lf.String())
	require.NoError(t, lf.Lock(context.Background(), 0))
	t.Cleanup(func() { _ = lf.Unlock() })
	require.True(t, lockfiletest.Held(t, filepath.Join(root, "x.lock")))
	require.False(t, fileExists(filepath.Join(root, "real", "x.lock")))
}

// TestLockfile_Lock_restartsExhausted verifies that when every attempt
// locks a file that has already been removed, Lock reports the lock as busy
// rather than looping forever.
func TestLockfile_Lock_restartsExhausted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows, a file can't be removed while a handle to it is open")
	}
	lf, fp := newLockfile(t)
	var opens int
	t.Cleanup(lockfile.SetAfterOpenHook(func() {
		opens++
		require.NoError(t, os.Remove(fp))
	}))

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
	require.Equal(t, lockfile.MaxAcquireRestarts, opens)
}

// TestLockfile_Lock_dirRemovedWhileCreated verifies that Lock starts over
// when creating the lock file's dir fails with ENOENT, which happens when a
// parent dir is removed while the dirs below it are being created, as sq
// cache clear and the cache sweep do to an empty dir.
func TestLockfile_Lock_dirRemovedWhileCreated(t *testing.T) {
	t.Run("recovers", func(t *testing.T) {
		var calls int
		t.Cleanup(lockfile.SetRequireDirFn(func(dir string) error {
			calls++
			if calls <= 2 {
				return &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrNotExist}
			}
			return os.MkdirAll(dir, 0o700)
		}))

		fp := filepath.Join(tu.TempDir(t), "a", "b", "pid.lock")
		lf := lockfile.Lockfile(fp)
		require.NoError(t, lf.Lock(context.Background(), 0))
		t.Cleanup(func() { _ = lf.Unlock() })
		require.Equal(t, 3, calls)
		require.True(t, lockfiletest.Held(t, fp))
	})

	t.Run("persistent", func(t *testing.T) {
		var calls int
		t.Cleanup(lockfile.SetRequireDirFn(func(dir string) error {
			calls++
			return &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrNotExist}
		}))

		lf := lockfile.Lockfile(filepath.Join(tu.TempDir(t), "a", "pid.lock"))
		err := lf.Lock(context.Background(), time.Minute)
		require.Error(t, err)
		require.ErrorIs(t, err, fs.ErrNotExist)
		require.Equal(t, lockfile.MaxAcquireRestarts, calls)
	})
}

// TestLockfile_Lock_otherErrorNotRetried verifies that an error that
// doesn't mean "busy" fails Lock at once, even with a timeout.
func TestLockfile_Lock_otherErrorNotRetried(t *testing.T) {
	var calls int
	t.Cleanup(lockfile.SetTryLockFn(func(*os.File) error {
		calls++
		return errors.New("lock failed")
	}))

	lf, _ := newLockfile(t)
	err := lf.Lock(context.Background(), time.Minute)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "locked by other process")
	require.Equal(t, 1, calls, "a non-busy error must not be retried")
}

// TestLockfile_Lock_symlink verifies that Lock refuses a lock file that is
// a symlink. Following it would write the PID into whatever it points to.
func TestLockfile_Lock_symlink(t *testing.T) {
	dir := tu.TempDir(t)
	target := filepath.Join(dir, "sq.yml.bak")
	require.NoError(t, os.WriteFile(target, []byte("precious\n"), 0o600))
	fp := filepath.Join(dir, "config.pid.lock")
	symlinkOrSkip(t, target, fp)

	lf := lockfile.Lockfile(fp)
	err := lf.Lock(context.Background(), time.Minute)
	require.Error(t, err)
	require.Contains(t, err.Error(), "lock file is a symlink")
	require.NotContains(t, err.Error(), "locked by other process")

	b, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "precious\n", string(b), "the symlink's target must be untouched")
	fi, err := os.Lstat(fp)
	require.NoError(t, err)
	require.NotZero(t, fi.Mode()&os.ModeSymlink, "the symlink must be left in place")
}

// TestLockfile_Lock_symlinkSwappedIn verifies that a symlink swapped in at
// the lock path after Lock opened it is caught by the check after locking,
// and not written through.
func TestLockfile_Lock_symlinkSwappedIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows, a file can't be removed while a handle to it is open")
	}
	dir := tu.TempDir(t)
	target := filepath.Join(dir, "sq.yml.bak")
	require.NoError(t, os.WriteFile(target, []byte("precious\n"), 0o600))
	fp := filepath.Join(dir, "config.pid.lock")

	var swapped bool
	t.Cleanup(lockfile.SetTryLockFn(func(f *os.File) error {
		if !swapped {
			// After Lock opened the lock file, it is replaced by a symlink
			// to the target.
			swapped = true
			require.NoError(t, os.Remove(fp))
			require.NoError(t, os.Symlink(target, fp))
		}
		return oslock.TryLock(f)
	}))
	var stats int
	t.Cleanup(lockfile.SetPathStatFn(func(path string) (os.FileInfo, error) {
		stats++
		return os.Lstat(path)
	}))

	lf := lockfile.Lockfile(fp)
	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "lock file is a symlink")
	// The check before opening, then the check after locking, which must
	// catch the symlink without a restart.
	require.Equal(t, 2, stats)
	b, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "precious\n", string(b))
}

// TestLockfile_Lock_notExistNotTransient verifies that a lock path whose
// dir can't be found, even after Lock recreates it, fails Lock at once with
// that error, rather than being reported as busy after the timeout.
func TestLockfile_Lock_notExistNotTransient(t *testing.T) {
	var calls int
	t.Cleanup(lockfile.SetOpenFn(func(path string) (*os.File, error) {
		calls++
		return nil, &os.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}))

	lf, _ := newLockfile(t)
	err := lf.Lock(context.Background(), time.Second)
	require.Error(t, err)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NotContains(t, err.Error(), "locked by other process")
	require.Equal(t, lockfile.MaxAcquireRestarts, calls, "one Lock attempt, not retried")
}

// TestLockfile_contention runs several processes that repeatedly take and
// release the same lock, and verifies that no two of them ever hold it at
// once. Each Unlock removes the lock file while others are waiting on it,
// which exercises the path where a waiter locks a file that has just been
// removed.
func TestLockfile_contention(t *testing.T) {
	testContention(t, "")
}

// TestLockfile_contention_shared is like TestLockfile_contention, but half
// the helpers take the lock shared. No shared holder may hold the lock at
// the same time as an exclusive one.
func TestLockfile_contention_shared(t *testing.T) {
	testContention(t, "1")
}

// TestLockfile_contention_downgrade is like TestLockfile_contention, but each
// helper writes data under the exclusive lock, downgrades the lock, and
// reads the data back: no other helper may take the lock exclusive while
// it's downgraded, and write the data in between.
func TestLockfile_contention_downgrade(t *testing.T) {
	testContention(t, "downgrade")
}

// testContention runs helper processes that take the lock at one path over
// and over, and fails if two of them ever hold it in conflicting modes. If
// mode is "1", half the helpers take the lock shared; if it's "downgrade",
// every helper downgrades the lock (see helperContendDowngrade).
func testContention(t *testing.T, mode string) {
	t.Helper()
	const procs, iterations = 4, 25
	dir := tu.TempDir(t)
	fp := filepath.Join(dir, "pid.lock")
	marker := filepath.Join(dir, "marker")

	cmds := make([]*exec.Cmd, procs)
	for i := range cmds {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(),
			envHelper+"=contend",
			envPath+"="+fp,
			envMarker+"="+marker,
			envIterations+"="+strconv.Itoa(iterations),
		)
		switch {
		case mode == "downgrade":
			cmd.Env = append(cmd.Env, envShared+"="+mode)
		case mode == "1" && i%2 == 1:
			cmd.Env = append(cmd.Env, envShared+"=1")
		}
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		require.NoError(t, cmd.Start())
		cmds[i] = cmd
		t.Cleanup(func() {
			// Stop a helper left running by a failed step. After a successful
			// Wait, Kill fails harmlessly.
			_ = cmd.Process.Kill()
		})
	}

	for i, cmd := range cmds {
		require.NoError(t, cmd.Wait(), "helper %d", i)
	}
}

// fileExists reports whether path exists. Local helper to avoid importing
// ioz just for a stat in tests.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// symlinkOrSkip creates a symlink at newname pointing to oldname, or skips
// the test if the OS won't allow it, as on Windows without the privilege to
// create symlinks.
func symlinkOrSkip(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("can't create a symlink: %v", err)
		}
		require.NoError(t, err)
	}
}

// TestLockfile_RLock_otherShared verifies that RLock succeeds while another
// process holds the lock shared, and that Lock doesn't.
func TestLockfile_RLock_otherShared(t *testing.T) {
	lf, fp := newLockfile(t)
	lockfiletest.HoldShared(t, fp)

	require.NoError(t, lf.RLock(context.Background(), 0))
	require.NoError(t, lf.RUnlock())

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
}

// TestLockfile_RLock_otherExclusive verifies that RLock fails while another
// process holds the lock exclusive.
func TestLockfile_RLock_otherExclusive(t *testing.T) {
	lf, fp := newLockfile(t)
	release := lockfiletest.Hold(t, fp)

	err := lf.RLock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")

	release()
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.NoError(t, lf.RUnlock())
}

// TestLockfile_RLock_withTimeout_released verifies that RLock waits for an
// exclusive holder to release the lock.
func TestLockfile_RLock_withTimeout_released(t *testing.T) {
	lf, fp := newLockfile(t)
	release := lockfiletest.Hold(t, fp)
	time.AfterFunc(100*time.Millisecond, release)

	require.NoError(t, lf.RLock(context.Background(), 5*time.Second))
	require.NoError(t, lf.RUnlock())
}

// TestLockfile_RLock_noPID verifies that RLock doesn't write a PID into the
// lock file: a shared lock can have several holders.
func TestLockfile_RLock_noPID(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.RLock(context.Background(), 0))
	t.Cleanup(func() { _ = lf.RUnlock() })

	b, err := os.ReadFile(fp)
	require.NoError(t, err)
	require.Empty(t, b)
}

// TestLockfile_RUnlock_removesFile verifies that the sole shared holder
// removes the lock file when it releases the lock.
func TestLockfile_RUnlock_removesFile(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.True(t, lockfiletest.Held(t, fp))
	require.False(t, lockfiletest.HeldExclusive(t, fp))
	require.NoError(t, lf.RUnlock())
	require.False(t, lockfiletest.Held(t, fp))
	require.False(t, fileExists(fp))
}

// TestLockfile_RUnlock_otherSharedKeepsFile verifies that a shared holder
// doesn't remove the lock file while another process holds the lock shared.
// If it did, a third process could create a new lock file at the path and
// lock it exclusive, while the other process still holds the old one.
func TestLockfile_RUnlock_otherSharedKeepsFile(t *testing.T) {
	lf, fp := newLockfile(t)
	release := lockfiletest.HoldShared(t, fp)

	require.NoError(t, lf.RLock(context.Background(), 0))
	require.NoError(t, lf.RUnlock())
	require.True(t, fileExists(fp))

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err, "the other process still holds the lock")
	require.Contains(t, err.Error(), "locked by other process")

	release()
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_RLock_reentrant verifies that RLock adds a hold when the
// process already holds the lock shared, and that the lock is released by
// the last RUnlock.
func TestLockfile_RLock_reentrant(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.NoError(t, lf.RLock(context.Background(), 0))

	require.NoError(t, lf.RUnlock())
	require.True(t, lockfiletest.Held(t, fp))
	require.NoError(t, lf.RUnlock())
	require.False(t, lockfiletest.Held(t, fp))
}

// TestLockfile_Lock_heldSharedByProcess verifies that Lock is busy while the
// process holds the lock only shared: Lock doesn't upgrade the lock.
func TestLockfile_Lock_heldSharedByProcess(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.RLock(context.Background(), 0))

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked shared by this process")

	err = lf.Lock(context.Background(), 100*time.Millisecond)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked shared by this process")
	require.False(t, lockfiletest.HeldExclusive(t, fp))

	require.NoError(t, lf.RUnlock())
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_Lock_waitsForProcessSharedHold verifies that Lock, waiting
// with a timeout, succeeds once the process's shared hold is released.
func TestLockfile_Lock_waitsForProcessSharedHold(t *testing.T) {
	lf, _ := newLockfile(t)
	require.NoError(t, lf.RLock(context.Background(), 0))
	time.AfterFunc(100*time.Millisecond, func() { _ = lf.RUnlock() })

	require.NoError(t, lf.Lock(context.Background(), 5*time.Second))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_downgrade verifies that when the process releases its last
// exclusive hold while it still holds the lock shared, the lock is
// downgraded to shared: another process can then take it shared, but not
// exclusive.
func TestLockfile_downgrade(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.True(t, lockfiletest.HeldExclusive(t, fp))

	require.NoError(t, lf.Unlock())
	require.True(t, lockfiletest.Held(t, fp))
	require.False(t, lockfiletest.HeldExclusive(t, fp))

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err, "Lock doesn't upgrade the downgraded lock")
	require.Contains(t, err.Error(), "locked shared by this process")

	release := lockfiletest.HoldShared(t, fp)
	release()

	require.NoError(t, lf.RUnlock())
	require.False(t, lockfiletest.Held(t, fp))
	require.False(t, fileExists(fp))
}

// TestLockfile_downgrade_nested verifies that the lock is downgraded only
// when the last exclusive hold is released.
func TestLockfile_downgrade_nested(t *testing.T) {
	lf, fp := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.NoError(t, lf.Lock(context.Background(), 0))

	require.NoError(t, lf.Unlock())
	require.True(t, lockfiletest.HeldExclusive(t, fp))
	require.NoError(t, lf.Unlock())
	require.False(t, lockfiletest.HeldExclusive(t, fp))
	require.NoError(t, lf.RUnlock())
	require.False(t, lockfiletest.Held(t, fp))
}

// TestLockfile_downgrade_fails verifies that if the downgrade fails, the
// lock stays exclusive, which still excludes every other process, and is
// released by the last RUnlock.
func TestLockfile_downgrade_fails(t *testing.T) {
	lf, fp := newLockfile(t)
	errDowngrade := errors.New("downgrade failed")
	t.Cleanup(lockfile.SetDowngradeFn(func(*os.File) error { return errDowngrade }))

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.ErrorIs(t, lf.Unlock(), errDowngrade)
	require.True(t, lockfiletest.HeldExclusive(t, fp))

	// The lock is still exclusive, so Lock adds a hold.
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.ErrorIs(t, lf.Unlock(), errDowngrade)

	require.NoError(t, lf.RUnlock())
	require.False(t, lockfiletest.Held(t, fp))
	require.False(t, fileExists(fp))
}

// TestLockfile_downgrade_lost verifies that when a failed downgrade loses the
// lock, as on older Linux kernels (see oslock.Downgrade), the process no
// longer holds the lock, doesn't remove the lock file, which may now be
// another process's, and can't take the lock again until its remaining holds
// are released.
func TestLockfile_downgrade_lost(t *testing.T) {
	lf, fp := newLockfile(t)
	t.Cleanup(lockfile.SetDowngradeFn(func(f *os.File) error {
		// The kernel released the lock part way through the conversion.
		require.NoError(t, oslock.Unlock(f))
		return fmt.Errorf("downgrade: %w", oslock.ErrLost)
	}))

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.ErrorIs(t, lf.Unlock(), oslock.ErrLost)
	require.False(t, lockfiletest.Held(t, fp), "the lock is lost")
	require.True(t, lf.HeldByProcess(), "the shared hold remains")

	// Another process takes the lock.
	release := lockfiletest.Hold(t, fp)

	err := lf.RLock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "lock lost")
	err = lf.Lock(context.Background(), time.Second)
	require.Error(t, err)
	require.NotErrorIs(t, err, lockfile.ErrBusy, "a lost lock isn't retried")

	require.NoError(t, lf.RUnlock())
	require.False(t, lf.HeldByProcess())
	require.True(t, fileExists(fp), "the other process's lock file is left in place")
	require.True(t, lockfiletest.HeldExclusive(t, fp))

	release()
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_downgrade_fileRemoved verifies that if the lock file is
// removed and replaced while the lock is downgraded, as when another process
// takes the lock in the middle of a non-atomic conversion (see
// oslock.Downgrade), the lock counts as lost, even though the conversion
// succeeded: the shared lock is on the removed file, and excludes no one.
func TestLockfile_downgrade_fileRemoved(t *testing.T) {
	if !oslock.RemoveWhileHeld {
		t.Skip("the lock file can't be removed while it's held")
	}
	lf, fp := newLockfile(t)
	t.Cleanup(lockfile.SetDowngradeFn(func(f *os.File) error {
		require.NoError(t, os.Remove(fp))
		require.NoError(t, os.WriteFile(fp, nil, 0o600))
		return oslock.Downgrade(f)
	}))

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.RLock(context.Background(), 0))
	require.ErrorIs(t, lf.Unlock(), oslock.ErrLost)

	err := lf.RLock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "lock lost")
	require.NoError(t, lf.RUnlock())
	require.True(t, fileExists(fp), "the new lock file is left in place")
	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_ErrBusy verifies that the error from Lock or RLock matches
// ErrBusy when the lock is busy, and not otherwise.
func TestLockfile_ErrBusy(t *testing.T) {
	lf, fp := newLockfile(t)

	release := lockfiletest.Hold(t, fp)
	err := lf.Lock(context.Background(), 0)
	require.ErrorIs(t, err, lockfile.ErrBusy)
	require.Equal(t, "locked by other process: "+fp, err.Error())
	err = lf.RLock(context.Background(), 0)
	require.ErrorIs(t, err, lockfile.ErrBusy)
	release()

	require.NoError(t, lf.RLock(context.Background(), 0))
	err = lf.Lock(context.Background(), 0)
	require.ErrorIs(t, err, lockfile.ErrBusy)
	require.Equal(t, "locked shared by this process: "+fp, err.Error())
	require.NoError(t, lf.RUnlock())

	t.Cleanup(lockfile.SetRequireDirFn(func(string) error { return os.ErrPermission }))
	err = lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.NotErrorIs(t, err, lockfile.ErrBusy)
}

// TestLockfile_HeldByProcess verifies that HeldByProcess reports a hold of
// this process, in either mode, but not one of another process.
func TestLockfile_HeldByProcess(t *testing.T) {
	lf, fp := newLockfile(t)
	require.False(t, lf.HeldByProcess())

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.True(t, lf.HeldByProcess())
	require.NoError(t, lf.Unlock())
	require.False(t, lf.HeldByProcess())

	require.NoError(t, lf.RLock(context.Background(), 0))
	require.True(t, lf.HeldByProcess())
	require.NoError(t, lf.RUnlock())

	lockfiletest.Hold(t, fp)
	require.False(t, lf.HeldByProcess())
}

// TestLockfile_Unlock_wrongMode verifies that Unlock and RUnlock each
// release only a hold of their own mode.
func TestLockfile_Unlock_wrongMode(t *testing.T) {
	lf, _ := newLockfile(t)
	require.NoError(t, lf.Lock(context.Background(), 0))
	err := lf.RUnlock()
	require.Error(t, err)
	require.Contains(t, err.Error(), "not held shared")
	require.NoError(t, lf.Unlock())

	require.NoError(t, lf.RLock(context.Background(), 0))
	err = lf.Unlock()
	require.Error(t, err)
	require.Contains(t, err.Error(), "not held exclusive")
	require.NoError(t, lf.RUnlock())
}

// TestLockfile_otherProcessShared verifies shared locking across processes:
// a process holding the lock shared lets this process take it shared, but
// not exclusive.
func TestLockfile_otherProcessShared(t *testing.T) {
	lf, fp := newLockfile(t)
	h := startHolderMode(t, fp, true)

	require.NoError(t, lf.RLock(context.Background(), 0))
	require.NoError(t, lf.RUnlock())
	require.True(t, fileExists(fp), "the other process still holds the lock")

	err := lf.Lock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")

	require.NoError(t, h.stdin.Close()) // The helper unlocks and exits.
	require.NoError(t, h.cmd.Wait())

	require.NoError(t, lf.Lock(context.Background(), 0))
	require.NoError(t, lf.Unlock())
}

// TestLockfile_otherProcessExclusive_RLock verifies that a process holding
// the lock exclusive keeps this process from taking it shared.
func TestLockfile_otherProcessExclusive_RLock(t *testing.T) {
	lf, fp := newLockfile(t)
	h := startHolder(t, fp)

	err := lf.RLock(context.Background(), 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")

	require.NoError(t, h.stdin.Close())
	require.NoError(t, h.cmd.Wait())

	require.NoError(t, lf.RLock(context.Background(), 0))
	require.NoError(t, lf.RUnlock())
}
