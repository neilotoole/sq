package driver_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// Envars that switch the test binary into a helper process that ingests a
// remote source. See TestMain and ingestHelper.
const (
	envIngestHelper   = "SQ_TEST_DRIVER_INGEST_HELPER"
	envIngestCacheDir = "SQ_TEST_DRIVER_INGEST_CACHE_DIR"
	envIngestURL      = "SQ_TEST_DRIVER_INGEST_URL"
)

func TestMain(m *testing.M) {
	if os.Getenv(envIngestHelper) != "" {
		os.Exit(ingestHelper())
	}
	os.Exit(m.Run())
}

// ingestHelper opens an ingest grip on the remote CSV source at the URL in
// envIngestURL, with the cache dir in envIngestCacheDir, as another sq
// process would. It prints "opened" and holds the grip until stdin is
// closed.
func ingestHelper() int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	tmpDir, err := os.MkdirTemp("", "sq-ingest-helper")
	if err != nil {
		return fail(err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	ctx, fs, gs, err := newRemoteIngester(os.Getenv(envIngestCacheDir), tmpDir)
	if err != nil {
		return fail(err)
	}
	src := remoteSource(os.Getenv(envIngestURL))
	g, err := gs.OpenIngest(ctx, src, true, readingIngestFn(fs, src))
	if err != nil {
		return fail(err)
	}
	if _, err = fmt.Fprintln(os.Stdout, "opened"); err != nil {
		return fail(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err = g.Close(); err != nil {
		return fail(err)
	}
	if err = gs.Close(); err != nil {
		return fail(err)
	}
	if err = fs.Close(); err != nil {
		return fail(err)
	}
	return 0
}

// newRemoteIngester returns Files and Grips, over a fake driver, for
// ingesting a remote source with the cache dir cacheDir, and a ctx with a
// cache lock timeout of 5s.
func newRemoteIngester(cacheDir, tmpDir string) (context.Context, *files.Files, *driver.Grips, error) {
	optReg := &options.Registry{}
	optReg.Add(files.OptCacheLockTimeout)
	ctx := options.NewContext(context.Background(), options.Options{files.OptCacheLockTimeout.Key(): "5s"})
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, optReg, noopLock, tmpDir, cacheDir)
	if err != nil {
		return nil, nil, nil, err
	}
	gs := driver.NewGrips(&fakeProvider{drvr: &fakeDriver{}}, fs, nil,
		driver.ScratchEngines{Ingest: newScratchEngine(nil)})
	return ctx, fs, gs, nil
}

// remoteSource returns a remote CSV source at url.
func remoteSource(url string) *source.Source {
	return &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, url)}
}

// readingIngestFn returns an ingest func that reads src to the end, as a
// real ingest does, so that a download of src completes.
func readingIngestFn(fs *files.Files, src *source.Source) func(context.Context, driver.Grip) error {
	return func(ctx context.Context, _ driver.Grip) error {
		r, err := fs.NewReader(ctx, src, true)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, r)
		if errClose := r.Close(); err == nil {
			err = errClose
		}
		return err
	}
}

// newScratchEngine returns a scratch engine whose sources create the
// cache DB file, as a real ingest does, so that a later OpenIngest finds the
// cache valid, and remove it on cleanup. If onCreate is non-nil, it's
// called with each cache DB path.
func newScratchEngine(onCreate func(name string)) driver.ScratchEngine {
	return testh.ScratchEngine{NewSourceFn: func(_ context.Context, name string) (*source.Source, func() error, error) {
		if onCreate != nil {
			onCreate(name)
		}
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			return nil, nil, err
		}
		scratch := &source.Source{
			Handle: "@scratch", Location: location.Parse(drivertype.SQLite, name),
		}
		return scratch, func() error { return os.Remove(name) }, nil
	}}
}

// ingestTester opens ingest grips over a fake driver. Its scratch sources
// create the cache DB file, as a real ingest does, so that a later
// OpenIngest finds the cache valid.
type ingestTester struct {
	ctx context.Context
	fs  *files.Files
	gs  *driver.Grips

	// src is a CSV file source.
	src *source.Source

	// dbPaths are the paths of the cache DBs created, in order.
	dbPaths []string

	// ingests is the number of times an ingest func ran.
	ingests int
}

func newIngestTester(t *testing.T) *ingestTester {
	t.Helper()
	it := &ingestTester{}

	optReg := &options.Registry{}
	optReg.Add(files.OptCacheLockTimeout)
	it.ctx = options.NewContext(context.Background(), options.Options{files.OptCacheLockTimeout.Key(): "25ms"})
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(it.ctx, optReg, noopLock, tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })
	it.fs = fs

	engine := newScratchEngine(func(name string) { it.dbPaths = append(it.dbPaths, name) })
	it.gs = driver.NewGrips(&fakeProvider{drvr: &fakeDriver{}}, fs, nil,
		driver.ScratchEngines{Ingest: engine})
	t.Cleanup(func() { require.NoError(t, it.gs.Close()) })

	csvPath := filepath.Join(tu.TempDir(t, "data"), "data.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("a,b\n1,2\n"), 0o600))
	it.src = &source.Source{Handle: "@csv", Location: location.Parse(drivertype.CSV, csvPath)}
	return it
}

// open opens an ingest grip on src, counting the ingests.
func (it *ingestTester) open(src *source.Source, allowCache bool) (driver.Grip, error) {
	return it.gs.OpenIngest(it.ctx, src, allowCache, func(context.Context, driver.Grip) error {
		it.ingests++
		return nil
	})
}

// leafLock returns the path of the cache lock of the source's cache dir.
func (it *ingestTester) leafLock(t *testing.T) string {
	t.Helper()
	dir, err := it.fs.CacheDirFor(it.src)
	require.NoError(t, err)
	return filepath.Join(dir, "pid.lock")
}

// makeStale changes the source file, so that its cache DB is no longer
// valid. The new content has a different length: a cache DB is checked
// against the source file's size and modification time, not its content,
// and two writes in quick succession can leave the modification time
// unchanged, on a filesystem with coarse timestamps.
func (it *ingestTester) makeStale(t *testing.T) {
	t.Helper()
	require.NoError(t, os.WriteFile(it.src.Location.Reveal(), []byte("a,b\n3,4\n5,6\n"), 0o600))
}

// TestGrips_OpenIngest_holdsReadLock verifies that a grip on the ingest
// cache DB holds the cache lock shared until it's closed, whether the source
// was just ingested or the cache was valid, so that another process can read
// the cache DB too, but can't clear or rewrite it while it's open (#1706).
func TestGrips_OpenIngest_holdsReadLock(t *testing.T) {
	it := newIngestTester(t)
	lockPath := it.leafLock(t)

	g1, err := it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 1, it.ingests)
	require.True(t, lockfiletest.Held(t, lockPath), "the grip holds the lock")
	require.False(t, lockfiletest.HeldExclusive(t, lockPath), "the lock is downgraded to shared")

	g2, err := it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 1, it.ingests, "the cache is valid")
	lockfiletest.HoldShared(t, lockPath)()

	require.NoError(t, g1.Close())
	require.True(t, lockfiletest.Held(t, lockPath), "the second grip still holds the lock")
	require.NoError(t, g2.Close())
	require.False(t, lockfiletest.Held(t, lockPath))
}

// TestGrips_OpenIngest_exclusiveWhileIngesting verifies that the cache lock
// is held exclusive while the source is ingested.
func TestGrips_OpenIngest_exclusiveWhileIngesting(t *testing.T) {
	it := newIngestTester(t)
	lockPath := it.leafLock(t)

	var heldExcl bool
	g, err := it.gs.OpenIngest(it.ctx, it.src, true, func(context.Context, driver.Grip) error {
		heldExcl = lockfiletest.HeldExclusive(t, lockPath)
		return nil
	})
	require.NoError(t, err)
	require.True(t, heldExcl)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_otherProcessIngesting verifies that OpenIngest waits
// for another process that holds the cache lock exclusive, as while it
// ingests the source, and fails if the lock isn't released in time.
func TestGrips_OpenIngest_otherProcessIngesting(t *testing.T) {
	it := newIngestTester(t)
	release := lockfiletest.Hold(t, it.leafLock(t))

	_, err := it.open(it.src, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
	require.Zero(t, it.ingests)

	release()
	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_otherProcessReading verifies that while another
// process reads the cache DB, holding the cache lock shared, OpenIngest
// reads a valid cache DB too, but doesn't rewrite a stale one: it waits for
// the reader, and fails if the reader doesn't finish in time.
func TestGrips_OpenIngest_otherProcessReading(t *testing.T) {
	it := newIngestTester(t)
	lockPath := it.leafLock(t)

	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.NoError(t, g.Close())
	require.Equal(t, 1, it.ingests)
	cacheDB := it.dbPaths[0]

	release := lockfiletest.HoldShared(t, lockPath)

	g, err = it.open(it.src, true)
	require.NoError(t, err, "a valid cache DB is read alongside the other reader")
	require.NoError(t, g.Close())
	require.Equal(t, 1, it.ingests)

	it.makeStale(t)
	_, err = it.open(it.src, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked by other process")
	require.Equal(t, 1, it.ingests)
	require.True(t, ioz.FileAccessible(cacheDB), "the other process's cache DB is left alone")

	release()
	g, err = it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 2, it.ingests)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_otherProcessIngestedWhileWaiting verifies that if
// OpenIngest finds no valid cache DB, and another process then ingests the
// source while OpenIngest waits for the exclusive lock, OpenIngest reads that
// process's cache DB, rather than ingest the source again, and doesn't wait
// for the other process to finish reading the cache DB too (#1706).
func TestGrips_OpenIngest_otherProcessIngestedWhileWaiting(t *testing.T) {
	it := newIngestTester(t)
	it.ctx = options.NewContext(it.ctx, options.Options{files.OptCacheLockTimeout.Key(): "5s"})
	leafDir, err := it.fs.CacheDirFor(it.src)
	require.NoError(t, err)

	// The other process holds the lock shared for the rest of the test, so
	// OpenIngest can't take it exclusive. At first there's no cache DB, so
	// OpenIngest waits for the exclusive lock. Then the cache DB appears, as
	// when the other process has ingested the source, and downgraded the
	// lock to go on reading the cache DB. (Writing the cache DB needs the
	// lock exclusive, which the other process would take in between; but
	// here, OpenIngest could take the lock exclusive in that gap too.)
	lockfiletest.HoldShared(t, filepath.Join(leafDir, "pid.lock"))
	type result struct {
		g   driver.Grip
		err error
	}
	done := make(chan result, 1)
	go func() {
		g, err := it.open(it.src, true)
		done <- result{g: g, err: err}
	}()
	time.Sleep(200 * time.Millisecond)

	// Write the checksums file atomically: OpenIngest may be reading it.
	require.NoError(t, os.WriteFile(files.CacheDBPath(leafDir), nil, 0o600))
	_, _, checksumsPath, err := it.fs.CachePaths(it.src)
	require.NoError(t, err)
	sum, err := checksum.ForFile(it.src.Location.Reveal())
	require.NoError(t, err)
	tmp := checksumsPath + ".tmp"
	require.NoError(t, checksum.WriteFile(tmp, sum, it.src.Location.Reveal()))
	require.NoError(t, os.Rename(tmp, checksumsPath))

	var res result
	select {
	case res = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("OpenIngest didn't return")
	}
	require.NoError(t, res.err)
	require.Zero(t, it.ingests, "the other process's cache DB is used")
	require.NoError(t, res.g.Close())
}

// TestGrips_OpenIngest_remoteTwoProcesses verifies that two processes that
// ingest the same remote source at once both succeed, and download it only
// once: the second waits for the first to download and ingest the source,
// and then reads its cache DB. Before #1706 was fixed, each could wait for a
// lock that the other held, until one timed out: the cache lock, held shared
// by one, and the download lock, held by the other.
func TestGrips_OpenIngest_remoteTwoProcesses(t *testing.T) {
	var requests atomic.Int32
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte("a,b\n1,2\n"))
	}))
	t.Cleanup(srvr.Close)
	cacheDir := tu.TempDir(t, "cache")

	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(),
		envIngestHelper+"=1",
		envIngestCacheDir+"="+cacheDir,
		envIngestURL+"="+srvr.URL,
	)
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
	helperOpened := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err == nil && strings.TrimSpace(line) != "opened" {
			err = fmt.Errorf("helper: unexpected output: %q", line)
		}
		helperOpened <- err
	}()

	ctx, fs, gs, err := newRemoteIngester(cacheDir, tu.TempDir(t, "temp"))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, gs.Close())
		require.NoError(t, fs.Close())
	})
	src := remoteSource(srvr.URL)
	g, err := gs.OpenIngest(ctx, src, true, readingIngestFn(fs, src))
	require.NoError(t, err)

	select {
	case err = <-helperOpened:
		require.NoError(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("helper didn't open the source")
	}

	// Both processes hold a grip on the cache DB, so the second read the
	// first's.
	require.Equal(t, int32(1), requests.Load(), "the source is downloaded once")
	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait())
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_remoteTwiceInProcess verifies that a second open of a
// remote source in the same process reads the cache DB that the first open
// ingested, whether the first grip is still open or already closed. It must
// not ingest the source again: while the first grip is open, that would need
// the lock exclusive, which the first grip holds shared. The download is
// fresh, so once the first grip is closed, the second open finds the cache
// DB valid without downloading the source again, as a new sq process would.
func TestGrips_OpenIngest_remoteTwiceInProcess(t *testing.T) {
	for _, closeFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("closeFirst=%v", closeFirst), func(t *testing.T) {
			var requests atomic.Int32
			srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.Header().Set("Cache-Control", "max-age=3600")
				w.Header().Set("Content-Type", "text/csv")
				_, _ = w.Write([]byte("a,b\n1,2\n"))
			}))
			t.Cleanup(srvr.Close)

			it := newIngestTester(t)
			src := remoteSource(srvr.URL)
			ingest := readingIngestFn(it.fs, src)
			var ingests int
			countingIngest := func(ctx context.Context, dest driver.Grip) error {
				ingests++
				return ingest(ctx, dest)
			}

			g1, err := it.gs.OpenIngest(it.ctx, src, true, countingIngest)
			require.NoError(t, err)
			if closeFirst {
				require.NoError(t, g1.Close())
			}
			g2, err := it.gs.OpenIngest(it.ctx, src, true, countingIngest)
			require.NoError(t, err)
			require.Equal(t, 1, ingests)
			require.Equal(t, int32(1), requests.Load(), "the fresh download isn't requested again")
			require.NoError(t, g2.Close())
			if !closeFirst {
				require.NoError(t, g1.Close())
			}
		})
	}
}

// TestGrips_OpenIngest_noCacheRemoteHoldsSourceLocks verifies that an ingest
// of a remote source with the cache disabled holds, for the whole ingest,
// the lock of the source's cache dir shared, and the source's download lock.
// The ingest reads the source's download, which is in that dir. The shared
// lock keeps another process from clearing it. The download lock keeps
// another such ingest, which also holds the cache lock only shared, from
// replacing the download while this one reads it. The locks are held whether
// the ingest reads the download from a stream, as the first ingest here
// does, or from the download on disk, as the second does.
func TestGrips_OpenIngest_noCacheRemoteHoldsSourceLocks(t *testing.T) {
	var requests atomic.Int32
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Cache-Control", "max-age=300")
		_, _ = w.Write([]byte("a,b\n1,2\n"))
	}))
	t.Cleanup(srvr.Close)
	cacheDir := tu.TempDir(t, "cache")

	// Each ingest has its own Files, as another sq process would.
	for i, readsFrom := range []string{"stream", "file"} {
		ctx, fs, gs, err := newRemoteIngester(cacheDir, tu.TempDir(t, "temp_"+readsFrom))
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, gs.Close())
			require.NoError(t, fs.Close())
		})
		src := remoteSource(srvr.URL)
		leafDir, err := fs.CacheDirFor(src)
		require.NoError(t, err)
		leafLock := filepath.Join(leafDir, "pid.lock")
		dlLock := filepath.Join(leafDir, "download", "pid.lock")

		var leafHeld, leafHeldExcl bool
		ingest := readingIngestFn(fs, src)
		g, err := gs.OpenIngest(ctx, src, false, func(ctx context.Context, dest driver.Grip) error {
			if err := ingest(ctx, dest); err != nil {
				return err
			}
			leafHeld = lockfiletest.Held(t, leafLock)
			leafHeldExcl = lockfiletest.HeldExclusive(t, leafLock)
			// The source has been read to the end, so a download of it has
			// completed, and has released its own hold on the download
			// lock. The ingest's hold remains.
			require.Never(t, func() bool { return !lockfiletest.HeldExclusive(t, dlLock) },
				150*time.Millisecond, 10*time.Millisecond, "the ingest holds the download lock")
			return nil
		})
		require.NoError(t, err, readsFrom)
		require.True(t, leafHeld, "the ingest holds the source's cache lock")
		require.False(t, leafHeldExcl, "the ingest holds the source's cache lock shared")
		require.False(t, lockfiletest.Held(t, leafLock), "the cache lock is released after the ingest")
		// The ingest has released its hold on the download lock. A
		// download's own hold is released by a goroutine, when the download
		// completes: allow for it to be late.
		require.Eventually(t, func() bool { return !lockfiletest.Held(t, dlLock) },
			5*time.Second, 10*time.Millisecond, "the download lock is released after the ingest")
		require.NoError(t, g.Close())
		require.Equal(t, int32(1), requests.Load(), "ingest %d reads from the %s", i, readsFrom)
	}
}

// TestGrips_OpenIngest_staleWhileOpenInProcess verifies that OpenIngest
// doesn't rewrite a stale cache DB that this process still has open.
func TestGrips_OpenIngest_staleWhileOpenInProcess(t *testing.T) {
	it := newIngestTester(t)

	g, err := it.open(it.src, true)
	require.NoError(t, err)

	it.makeStale(t)
	_, err = it.open(it.src, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locked shared by this process")
	require.Equal(t, 1, it.ingests)
	require.True(t, ioz.FileAccessible(it.dbPaths[0]))

	require.NoError(t, g.Close())
	g, err = it.open(it.src, true)
	require.NoError(t, err)
	require.Equal(t, 2, it.ingests)
	require.NoError(t, g.Close())
}

// TestGrips_OpenIngest_noCachePrivateDir verifies that an ingest with the
// cache disabled writes its cache DB into a private dir, which it holds
// locked until the grip is closed, and then removes, and that it leaves the
// source's ingest cache DB alone.
func TestGrips_OpenIngest_noCachePrivateDir(t *testing.T) {
	it := newIngestTester(t)

	g, err := it.open(it.src, true)
	require.NoError(t, err)
	require.NoError(t, g.Close())
	cacheDB := it.dbPaths[0]

	g, err = it.open(it.src, false)
	require.NoError(t, err)
	require.Equal(t, 2, it.ingests)
	privateDB := it.dbPaths[1]
	privateDir := filepath.Dir(privateDB)
	require.NotEqual(t, filepath.Dir(cacheDB), privateDir)
	rel, err := filepath.Rel(it.fs.CacheDir(), privateDir)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(rel, "private"+string(filepath.Separator)), privateDir)
	require.True(t, ioz.FileAccessible(cacheDB), "the ingest cache DB is left alone")
	require.True(t, lockfiletest.HeldExclusive(t, filepath.Join(privateDir, "pid.lock")))
	require.False(t, lockfiletest.Held(t, it.leafLock(t)))

	require.NoError(t, g.Close())
	require.False(t, ioz.FileAccessible(privateDB))
	require.False(t, ioz.DirExists(privateDir), "the private dir is removed")
	require.True(t, ioz.FileAccessible(cacheDB))
}

// TestGrips_OpenIngest_failedIngestReleasesLock verifies that a failed
// ingest releases the cache lock and removes the cache DB, with the cache
// enabled or not.
func TestGrips_OpenIngest_failedIngestReleasesLock(t *testing.T) {
	for _, allowCache := range []bool{true, false} {
		t.Run("allowCache="+map[bool]string{true: "true", false: "false"}[allowCache], func(t *testing.T) {
			it := newIngestTester(t)
			_, err := it.gs.OpenIngest(it.ctx, it.src, allowCache,
				func(context.Context, driver.Grip) error {
					return os.ErrInvalid
				})
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Len(t, it.dbPaths, 1)
			require.False(t, ioz.FileAccessible(it.dbPaths[0]))
			require.False(t, lockfiletest.Held(t, filepath.Join(filepath.Dir(it.dbPaths[0]), "pid.lock")))

			g, err := it.open(it.src, allowCache)
			require.NoError(t, err)
			require.NoError(t, g.Close())
		})
	}
}

// TestGrips_OpenIngest_downloadCacheOff verifies that with download caching
// disabled, an ingest of a remote source goes into a private dir, as with
// the ingest cache disabled. There's no download on disk then, to check the
// ingest cache against, or to compute the ingest cache's checksum from. So
// each sq process downloads and ingests the source again, whether or not an
// earlier process, with download caching enabled, left a download and an
// ingest cache behind.
func TestGrips_OpenIngest_downloadCacheOff(t *testing.T) {
	var body atomic.Value
	body.Store("a,b\n1,2\n")
	var requests atomic.Int32
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	t.Cleanup(srvr.Close)
	src := remoteSource(srvr.URL)
	cacheDir := tu.TempDir(t, "cache")

	// ingest opens src as a new sq process does, with download caching on or
	// off, and the ingest cache enabled. It returns the data that the ingest
	// read, and the path of the cache DB it ingested into: both are empty if
	// the ingest cache was valid, and src wasn't ingested.
	ingest := func(dlCache bool) (data, dbPath string) {
		t.Helper()
		ctx, fs, gs := newDownloadCacheIngester(t, cacheDir, dlCache, func(name string) { dbPath = name })
		g, err := gs.OpenIngest(ctx, src, true, func(ctx context.Context, _ driver.Grip) error {
			r, errReader := fs.NewReader(ctx, src, true)
			if errReader != nil {
				return errReader
			}
			b, errRead := io.ReadAll(r)
			data = string(b)
			if errClose := r.Close(); errRead == nil {
				errRead = errClose
			}
			return errRead
		})
		require.NoError(t, err)
		require.NoError(t, g.Close())
		return data, dbPath
	}

	isPrivate := func(dbPath string) bool {
		t.Helper()
		require.NotEmpty(t, dbPath, "src wasn't ingested")
		rel, err := filepath.Rel(cacheDir, filepath.Dir(dbPath))
		require.NoError(t, err)
		return strings.HasPrefix(rel, "private"+string(filepath.Separator))
	}
	requirePrivate := func(dbPath string) {
		t.Helper()
		require.True(t, isPrivate(dbPath), dbPath)
	}

	// Download caching is off from the start.
	data, dbPath := ingest(false)
	require.Equal(t, "a,b\n1,2\n", data)
	requirePrivate(dbPath)
	data, dbPath = ingest(false)
	require.Equal(t, "a,b\n1,2\n", data)
	requirePrivate(dbPath)
	require.Equal(t, int32(2), requests.Load())

	// A process with download caching on leaves a download and an ingest
	// cache behind. Then the source changes.
	data, cacheDB := ingest(true)
	require.Equal(t, "a,b\n1,2\n", data)
	require.False(t, isPrivate(cacheDB), cacheDB)
	cacheFiles := dirFiles(t, filepath.Dir(cacheDB))
	require.NotEmpty(t, cacheFiles)
	body.Store("a,b\n1,2\n3,4\n")

	data, dbPath = ingest(false)
	require.Equal(t, "a,b\n1,2\n3,4\n", data)
	requirePrivate(dbPath)
	require.Equal(t, int32(4), requests.Load())
	require.Equal(t, cacheFiles, dirFiles(t, filepath.Dir(cacheDB)),
		"the ingest cache DB and its checksum are left alone")
}

// dirFiles returns the name, modification time and content of each file in
// dir, not counting subdirs, or the cache lock file.
func dirFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var got []string
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == "pid.lock" {
			continue
		}
		info, err := entry.Info()
		require.NoError(t, err)
		b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		require.NoError(t, err)
		got = append(got, fmt.Sprintf("%s %s %q", entry.Name(), info.ModTime().Format(time.RFC3339Nano), b))
	}
	return got
}

// newDownloadCacheIngester returns a ctx, Files and Grips over cacheDir, as a
// new sq process has, with download caching on or off. Its cache DBs are
// reported to onCreate. The Files and Grips are closed when t ends.
func newDownloadCacheIngester(t *testing.T, cacheDir string, dlCache bool, onCreate func(name string),
) (context.Context, *files.Files, *driver.Grips) {
	t.Helper()
	optReg := &options.Registry{}
	optReg.Add(files.OptCacheLockTimeout)
	ctx := options.NewContext(context.Background(), options.Options{
		files.OptCacheLockTimeout.Key(): "5s",
		files.OptDownloadCache.Key():    dlCache,
	})
	noopLock := func(context.Context) (func(), error) { return func() {}, nil }
	fs, err := files.New(ctx, optReg, noopLock, tu.TempDir(t, "temp"), cacheDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fs.Close()) })
	gs := driver.NewGrips(&fakeProvider{drvr: &fakeDriver{}}, fs, nil,
		driver.ScratchEngines{Ingest: newScratchEngine(onCreate)})
	t.Cleanup(func() { require.NoError(t, gs.Close()) })
	return ctx, fs, gs
}

// TestGrips_OpenIngest_downloadCacheSourceOption verifies that a source's
// own download.cache option overrides the context's, both for whether the
// ingest goes into the ingest cache, and for whether the downloader keeps
// the download on disk. If the two disagreed, the ingest could go into the
// ingest cache while the download isn't kept on disk, and the ingest would
// then fail to compute the ingest cache's checksum.
func TestGrips_OpenIngest_downloadCacheSourceOption(t *testing.T) {
	testCases := []struct {
		name         string
		ctxOn, srcOn bool
	}{
		{name: "ctx_off_src_on", ctxOn: false, srcOn: true},
		{name: "ctx_on_src_off", ctxOn: true, srcOn: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/csv")
				_, _ = w.Write([]byte("a,b\n1,2\n"))
			}))
			t.Cleanup(srvr.Close)

			cacheDir := tu.TempDir(t, "cache")
			var dbPath string
			ctx, fs, gs := newDownloadCacheIngester(t, cacheDir, tc.ctxOn, func(name string) { dbPath = name })
			src := remoteSource(srvr.URL)
			src.Options = options.Options{files.OptDownloadCache.Key(): tc.srcOn}

			g, err := gs.OpenIngest(ctx, src, true, readingIngestFn(fs, src))
			require.NoError(t, err)
			require.NoError(t, g.Close())

			rel, err := filepath.Rel(cacheDir, filepath.Dir(dbPath))
			require.NoError(t, err)
			isPrivate := strings.HasPrefix(rel, "private"+string(filepath.Separator))
			require.Equal(t, !tc.srcOn, isPrivate, dbPath)

			srcCacheDir, err := fs.CacheDirFor(src)
			require.NoError(t, err)
			require.Equal(t, tc.srcOn, hasDownloadBody(t, srcCacheDir),
				"whether the download is kept on disk")
		})
	}
}

// hasDownloadBody returns true if there's a download body, kept on disk by
// the downloader, below srcCacheDir.
func hasDownloadBody(t *testing.T, srcCacheDir string) bool {
	t.Helper()
	var found bool
	err := filepath.WalkDir(filepath.Join(srcCacheDir, "download"), func(path string, d os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return filepath.SkipDir
		}
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Name() == "body" && filepath.Base(filepath.Dir(path)) == "main" {
			found = true
		}
		return nil
	})
	require.NoError(t, err)
	return found
}

// TestGrips_OpenIngest_downloadCacheOffLocalFile verifies that download
// caching being disabled doesn't affect a source that isn't remote: its
// ingest cache is still used.
func TestGrips_OpenIngest_downloadCacheOffLocalFile(t *testing.T) {
	it := newIngestTester(t)
	it.ctx = options.NewContext(it.ctx, options.Merge(options.FromContext(it.ctx),
		options.Options{files.OptDownloadCache.Key(): false}))

	for range 2 {
		g, err := it.open(it.src, true)
		require.NoError(t, err)
		require.NoError(t, g.Close())
	}
	require.Equal(t, 1, it.ingests)
	require.Len(t, it.dbPaths, 1)
	dir, err := it.fs.CacheDirFor(it.src)
	require.NoError(t, err)
	require.Equal(t, dir, filepath.Dir(it.dbPaths[0]))
}
