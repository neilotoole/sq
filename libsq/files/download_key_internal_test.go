package files

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func newInternalFilesWithCache(t *testing.T, optReg *options.Registry, cacheDir string) *Files {
	t.Helper()
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	lockFn := func(context.Context) (unlock func(), err error) {
		return func() {}, nil
	}
	fs, err := New(ctx, optReg, lockfile.LockFunc(lockFn), tu.TempDir(t), cacheDir)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	return fs
}

func addTestCSVDetector(fs *Files) {
	fs.AddDriverDetectors(func(ctx context.Context, open NewReaderFunc) (drivertype.Type, float32, error) {
		r, err := open(ctx)
		if err != nil {
			return drivertype.None, 0, err
		}
		_, err = io.ReadAll(r)
		if closeErr := r.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return drivertype.None, 0, err
		}
		return drivertype.CSV, 1, nil
	})
}

// TestDownloadState_detectTypeCachedDoesNotStaleTypedCache verifies that when
// format detection hits a cached download for a type-less source, a subsequent
// cache check and read for the typed source with the same handle still
// revalidates against the server and reads the typed source's own download
// (#1783).
func TestDownloadState_detectTypeCachedDoesNotStaleTypedCache(t *testing.T) {
	var body, cacheControl atomic.Value
	body.Store(onDiskBody)
	cacheControl.Store("no-cache")
	var reqCount atomic.Int32

	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reqCount.Add(1)
		w.Header().Set("Content-Type", "text/csv")
		if cc, _ := cacheControl.Load().(string); cc != "" {
			w.Header().Set("Cache-Control", cc)
		}
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	t.Cleanup(srvr.Close)

	cacheDir := tu.TempDir(t, "cache")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	loc := srvr.URL + "/data"
	typedSrc := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, loc)}

	// Instance 1: populate typedSrc's download and ingest cache with v1
	// (no-cache so future checks must revalidate), and populate the type-less
	// detection download with v1 cached as fresh (max-age=300).
	fs1 := newInternalFilesWithCache(t, nil, cacheDir)
	addTestCSVDetector(fs1)

	r, err := fs1.NewReader(ctx, typedSrc, true)
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, onDiskBody, string(got))

	_, cacheDB, _, err := fs1.CachePaths(typedSrc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cacheDB, []byte("cached-v1"), 0o600))
	require.NoError(t, fs1.WriteIngestChecksum(ctx, typedSrc, nil))

	cacheControl.Store("max-age=300")
	typ, err := fs1.DetectType(ctx, typedSrc.Handle, typedSrc.Location.Reveal())
	require.NoError(t, err)
	require.Equal(t, drivertype.CSV, typ)
	require.NoError(t, fs1.Close())

	// Server now serves v2.
	body.Store(streamBody)
	cacheControl.Store("no-cache")
	reqsBefore := reqCount.Load()

	// Instance 2: DetectType hits the type-less cached download on disk
	// (populating downloadedFiles for the type-less source).
	fs2 := newInternalFilesWithCache(t, nil, cacheDir)
	addTestCSVDetector(fs2)
	typ, err = fs2.DetectType(ctx, typedSrc.Handle, typedSrc.Location.Reveal())
	require.NoError(t, err)
	require.Equal(t, drivertype.CSV, typ)
	require.Equal(t, reqsBefore, reqCount.Load(), "type-less DetectType served from disk cache")

	// CachedBackingSourceFor for typedSrc must not reuse the type-less
	// downloadedFiles entry; it must revalidate with the server and miss the
	// stale v1 ingest cache.
	_, ok, err := fs2.CachedBackingSourceFor(ctx, typedSrc)
	require.NoError(t, err)
	require.False(t, ok, "stale ingest cache must not be accepted after server changed to v2")
	require.Equal(t, reqsBefore+1, reqCount.Load(), "typedSrc must contact server")

	// NewReader for typedSrc must read v2 and allow WriteIngestChecksum to
	// publish the checksum for typedSrc's own download file.
	r2, err := fs2.NewReader(ctx, typedSrc, true)
	require.NoError(t, err)
	got2, err := io.ReadAll(r2)
	require.NoError(t, err)
	require.NoError(t, r2.Close())
	require.Equal(t, streamBody, string(got2))

	_, _, checksumsPath, err := fs2.CachePaths(typedSrc)
	require.NoError(t, err)
	require.NoError(t, os.Remove(checksumsPath))
	require.NoError(t, fs2.WriteIngestChecksum(ctx, typedSrc, nil))
	require.True(t, ioz.FileAccessible(checksumsPath), "ingest checksum published for typedSrc")
}

// TestDownloadState_detectTypeStreamDoesNotHijackTypedIngest verifies that a
// download stream started by DetectType (type-less source) is not reused by
// NewReader for the typed source with the same handle, so the typed source
// downloads into its own download dir and publishes its ingest cache on the
// first ingest (#1783).
func TestDownloadState_detectTypeStreamDoesNotHijackTypedIngest(t *testing.T) {
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(streamBody))
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	addTestCSVDetector(fs)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	typedSrc := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+"/data")}

	typ, err := fs.DetectType(ctx, typedSrc.Handle, typedSrc.Location.Reveal())
	require.NoError(t, err)
	require.Equal(t, drivertype.CSV, typ)

	r, err := fs.NewReader(ctx, typedSrc, true)
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, streamBody, string(got))

	_, typedDLFile, err := fs.downloadPaths(typedSrc)
	require.NoError(t, err)
	require.FileExists(t, typedDLFile, "typedSrc must download into its own download dir")

	require.NoError(t, fs.WriteIngestChecksum(ctx, typedSrc, nil))
	_, _, checksumsPath, err := fs.CachePaths(typedSrc)
	require.NoError(t, err)
	require.True(t, ioz.FileAccessible(checksumsPath), "ingest checksum must be published on first ingest")
}

// TestDownloadState_sameHandleDifferentLocationsIsolated verifies that two
// remote sources sharing a handle but pointing to different locations do not
// share streams, downloadedFiles, downloadReads, refetch flags, or retired
// sizes (#1783).
func TestDownloadState_sameHandleDifferentLocationsIsolated(t *testing.T) {
	const (
		bodyA = "a,b\n1,2\n"
		bodyB = "a,b\n1,2\n3,4\n5,6\n"
	)

	var failA atomic.Bool
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		switch r.URL.Path {
		case "/a":
			if failA.Load() {
				http.Error(w, "temporary error", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(bodyA))
		case "/b":
			w.Header().Set("Cache-Control", "max-age=300")
			_, _ = w.Write([]byte(bodyB))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	srcA := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+"/a")}
	srcB := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+"/b")}

	// Start reading srcB without sealing, then read and seal srcA.
	rB, err := fs.NewReader(ctx, srcB, false)
	require.NoError(t, err)

	rA, err := fs.NewReader(ctx, srcA, true)
	require.NoError(t, err)
	gotA, err := io.ReadAll(rA)
	require.NoError(t, err)
	require.NoError(t, rA.Close())
	require.Equal(t, bodyA, string(gotA))

	// EndIngest and ClearDownloadReads for srcA must not seal srcB's stream or
	// drop srcB's downloadReads.
	fs.EndIngest(ctx, srcA)
	fs.ClearDownloadReads(srcA)

	// Retire srcA's sealed no-store stream and fail the subsequent refetch so
	// refetch and retiredSizes remain populated for srcA.
	failA.Store(true)
	_, err = fs.NewReader(ctx, srcA, true)
	require.Error(t, err)

	// Finish reading srcB and verify its content, size, and ingest cache.
	gotB, err := io.ReadAll(rB)
	require.NoError(t, err)
	require.NoError(t, rB.Close())
	require.Equal(t, bodyB, string(gotB))

	sizeB, err := fs.Filesize(ctx, srcB)
	require.NoError(t, err)
	require.Equal(t, int64(len(bodyB)), sizeB)

	sizeA, err := fs.Filesize(ctx, srcA)
	require.NoError(t, err)
	require.Equal(t, int64(len(bodyA)), sizeA)

	_, cacheDBB, checksumsB, err := fs.CachePaths(srcB)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cacheDBB, []byte("cached-b"), 0o600))
	require.NoError(t, fs.WriteIngestChecksum(ctx, srcB, nil))
	require.True(t, ioz.FileAccessible(checksumsB))

	// srcA's pending refetch must not invalidate srcB's on-disk cache check.
	_, ok, err := fs.CachedBackingSourceOnDisk(ctx, srcB)
	require.NoError(t, err)
	require.True(t, ok)
}

// TestDownloadState_sameHandleDifferentOptionsIsolated verifies that two
// remote sources sharing handle, type, and location but differing in an
// ingest-mutating option (different sourceHash) have isolated download state
// (#1783).
func TestDownloadState_sameHandleDifferentOptionsIsolated(t *testing.T) {
	var calls atomic.Int32
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(onDiskBody))
			return
		}
		_, _ = w.Write([]byte(streamBody))
	}))
	t.Cleanup(srvr.Close)

	optMut := options.NewBool(
		"test.download.mutate", nil, false, "mutate", "mutate help",
		options.TagIngestMutate,
	)
	optReg := &options.Registry{}
	optReg.Add(optMut)

	fs := newInternalFilesWithCache(t, optReg, tu.TempDir(t, "cache"))
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	srcA := &source.Source{
		Handle:   "@remote",
		Location: location.Parse(drivertype.CSV, srvr.URL+"/data"),
		Options:  options.Options{optMut.Key(): false},
	}
	srcB := &source.Source{
		Handle:   "@remote",
		Location: location.Parse(drivertype.CSV, srvr.URL+"/data"),
		Options:  options.Options{optMut.Key(): true},
	}

	rA, err := fs.NewReader(ctx, srcA, false)
	require.NoError(t, err)
	gotA, err := io.ReadAll(rA)
	require.NoError(t, err)
	require.NoError(t, rA.Close())
	require.Equal(t, onDiskBody, string(gotA))

	rB, err := fs.NewReader(ctx, srcB, false)
	require.NoError(t, err)
	gotB, err := io.ReadAll(rB)
	require.NoError(t, err)
	require.NoError(t, rB.Close())
	require.Equal(t, streamBody, string(gotB))

	sizeA, err := fs.Filesize(ctx, srcA)
	require.NoError(t, err)
	require.Equal(t, int64(len(onDiskBody)), sizeA)

	sizeB, err := fs.Filesize(ctx, srcB)
	require.NoError(t, err)
	require.Equal(t, int64(len(streamBody)), sizeB)
}

// TestDownloadState_remoteStdinHandle verifies that a remote source that has
// the reserved stdin handle, as a hand-edited config can give it, can be read,
// and its size found: its download dir, which keys its download state, is the
// same each time (#1783).
func TestDownloadState_remoteStdinHandle(t *testing.T) {
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(streamBody))
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	src := &source.Source{Handle: source.StdinHandle, Location: location.Parse(drivertype.CSV, srvr.URL)}

	r, err := fs.NewReader(ctx, src, true)
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, streamBody, string(got))

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(streamBody)), size)
}

// TestDownloadState_retiredSizesIsolated verifies that the sizes kept for the
// retired downloads of two remote sources that share a handle aren't mixed up,
// while a download of each is pending (#1783).
func TestDownloadState_retiredSizesIsolated(t *testing.T) {
	bodies := map[string]string{"/a": "a,b\n1,2\n", "/b": "a,b\n1,2\n3,4\n5,6\n"}
	var fail atomic.Bool
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "temporary error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(bodies[r.URL.Path]))
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	srcs := map[string]*source.Source{}
	for path, body := range bodies {
		srcs[path] = &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+path)}
		r, err := fs.NewReader(ctx, srcs[path], true)
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		require.Equal(t, body, string(got))
	}

	// The next read of each source retires its stream, and then fails, so that
	// its next download stays pending.
	fail.Store(true)
	for _, src := range srcs {
		_, err := fs.NewReader(ctx, src, true)
		require.Error(t, err)
	}

	for path, body := range bodies {
		size, err := fs.Filesize(ctx, srcs[path])
		require.NoError(t, err)
		require.Equal(t, int64(len(body)), size, path)
	}
}

// TestDownloadState_interruptIsolated verifies that interrupting a read of one
// remote source doesn't cancel the download of another that shares its handle
// (#1783).
func TestDownloadState_interruptIsolated(t *testing.T) {
	// Each response sends its first line, and then waits for release.
	release := make(chan struct{})
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte("a,b\n"))
		_ = http.NewResponseController(w).Flush()
		select {
		case <-release:
			_, _ = w.Write([]byte("1,2\n"))
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			// Fail, rather than hang, if the wrong download is canceled.
		}
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	srcA := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+"/a")}
	srcB := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, srvr.URL+"/b")}

	// A reader gets the func that interrupts its download as it's created, so
	// create the second reader of srcA after the download of srcB starts.
	rA1, err := fs.NewReader(ctx, srcA, false)
	require.NoError(t, err)
	rB, err := fs.NewReader(ctx, srcB, true)
	require.NoError(t, err)
	rA2, err := fs.NewReader(ctx, srcA, true)
	require.NoError(t, err)

	interruptA, closeA2 := IngestReaderCleanup(ctx, rA2)
	interruptA()
	_, err = io.ReadAll(rA2)
	require.ErrorIs(t, err, context.Canceled)
	closeA2()
	_ = rA1.Close()

	close(release)
	got, err := io.ReadAll(rB)
	require.NoError(t, err)
	require.NoError(t, rB.Close())
	require.Equal(t, "a,b\n1,2\n", string(got))
}
