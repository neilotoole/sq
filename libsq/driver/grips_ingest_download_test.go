package driver_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

// The two versions of a remote source that the tests in this file serve.
// They differ in size: the ingest cache is checked against the download's
// size and modification time, not its content, and two writes in quick
// succession can leave the modification time unchanged.
const (
	dlBody1 = "a,b\n1,2\n"
	dlBody2 = "a,b\n1,2\n3,4\n"
)

// newSwitchingServer returns a server of a CSV document, whose body is the
// value of body, with the Cache-Control header in cacheControl, if that's
// not empty.
func newSwitchingServer(t *testing.T, body, cacheControl *atomic.Value) *httptest.Server {
	t.Helper()
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		if cc, _ := cacheControl.Load().(string); cc != "" {
			w.Header().Set("Cache-Control", cc)
		}
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	t.Cleanup(srvr.Close)
	return srvr
}

// ingestRemote opens src as a new sq process does, with the ingest cache
// and download caching enabled, and with the cache dir cacheDir. It returns
// the data the ingest read, which is empty if the ingest cache was valid.
// If during is non-nil, the ingest calls it after reading src.
func ingestRemote(t *testing.T, cacheDir string, src *source.Source, during func()) (data string) {
	t.Helper()
	ctx, fs, gs := newDownloadCacheIngester(t, cacheDir, true, nil)
	g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, true, func(ctx context.Context, _ driver.Grip) error {
		r, err := fs.NewReader(ctx, src, true)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(r)
		if errClose := r.Close(); err == nil {
			err = errClose
		}
		data = string(b)
		if err == nil && during != nil {
			during()
		}
		return err
	})
	require.NoError(t, err)
	require.NoError(t, g.Close())
	return data
}

// checksumsPublished returns true if src's ingest cache in cacheDir has a
// checksum file, which publishes the cache DB for reuse.
func checksumsPublished(t *testing.T, cacheDir string, src *source.Source) bool {
	t.Helper()
	_, fs, _ := newDownloadCacheIngester(t, cacheDir, true, nil)
	_, _, checksums, err := fs.CachePaths(src)
	require.NoError(t, err)
	return ioz.FileAccessible(checksums)
}

// requirePublishedChecksum requires that src's ingest cache in cacheDir is
// published with the checksum want, of src's download file.
func requirePublishedChecksum(t *testing.T, cacheDir string, src *source.Source, want checksum.Checksum) {
	t.Helper()
	_, fs, _ := newDownloadCacheIngester(t, cacheDir, true, nil)
	_, _, checksums, err := fs.CachePaths(src)
	require.NoError(t, err)
	sums, err := checksum.ReadFile(checksums)
	require.NoError(t, err)
	require.Equal(t, map[string]checksum.Checksum{downloadBodyPath(t, cacheDir, src): want}, sums)
}

// cacheValidOnDisk returns true if src's ingest cache in cacheDir is valid
// against the download on disk, as another sq process checks it while an
// ingest of src holds the cache lock.
func cacheValidOnDisk(t *testing.T, cacheDir string, src *source.Source) bool {
	t.Helper()
	ctx, fs, _ := newDownloadCacheIngester(t, cacheDir, true, nil)
	_, ok, err := fs.CachedBackingSourceOnDisk(ctx, src)
	require.NoError(t, err)
	return ok
}

// downloadBodyPath returns the path of src's download on disk.
func downloadBodyPath(t *testing.T, cacheDir string, src *source.Source) string {
	t.Helper()
	_, fs, _ := newDownloadCacheIngester(t, cacheDir, true, nil)
	srcCacheDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	return filepath.Join(srcCacheDir, "download", checksum.Sum([]byte(src.Location)), "main", "body")
}

// TestGrips_OpenIngest_remoteNoStore verifies that a remote source whose
// server answers with "Cache-Control: no-store" can be queried with the
// ingest cache enabled, although its download isn't kept on disk, and that
// its ingest isn't published for reuse: each query reads the response anew.
// That holds also when an earlier, cacheable, download of the source is on
// disk: the cache must not be checked against that download (#1774).
func TestGrips_OpenIngest_remoteNoStore(t *testing.T) {
	var body, cacheControl atomic.Value
	body.Store(dlBody1)
	srvr := newSwitchingServer(t, &body, &cacheControl)
	src := remoteSource(srvr.URL)

	t.Run("no_earlier_download", func(t *testing.T) {
		cacheDir := tu.TempDir(t, "cache")
		body.Store(dlBody1)
		cacheControl.Store("no-store")
		require.Equal(t, dlBody1, ingestRemote(t, cacheDir, src, nil))
		require.False(t, checksumsPublished(t, cacheDir, src))
		require.NoFileExists(t, downloadBodyPath(t, cacheDir, src), "the response isn't stored")

		body.Store(dlBody2)
		require.Equal(t, dlBody2, ingestRemote(t, cacheDir, src, nil))
		require.False(t, checksumsPublished(t, cacheDir, src))
	})

	t.Run("earlier_download", func(t *testing.T) {
		cacheDir := tu.TempDir(t, "cache")
		body.Store(dlBody1)
		cacheControl.Store("")
		require.Equal(t, dlBody1, ingestRemote(t, cacheDir, src, nil))
		require.True(t, checksumsPublished(t, cacheDir, src))
		require.True(t, cacheValidOnDisk(t, cacheDir, src))

		body.Store(dlBody2)
		cacheControl.Store("no-store")
		require.Equal(t, dlBody2, ingestRemote(t, cacheDir, src, nil))
		require.False(t, checksumsPublished(t, cacheDir, src))
		b, err := os.ReadFile(downloadBodyPath(t, cacheDir, src))
		require.NoError(t, err)
		require.Equal(t, dlBody1, string(b), "the earlier download stays on disk")
		require.False(t, cacheValidOnDisk(t, cacheDir, src),
			"the download on disk is the earlier one, not the one ingested")

		body.Store(dlBody1)
		require.Equal(t, dlBody1, ingestRemote(t, cacheDir, src, nil))
	})
}

// TestGrips_OpenIngest_remoteReplacedAfterStream verifies that if another
// process downloads a remote source again after an ingest has read the
// source's download stream, but before the ingest cache's checksum is
// written, the checksum is that of the download the ingest read. A download
// outside an ingest, such as for format detection, holds only the download
// lock, which the ingest releases when its download completes. Then the
// ingest cache must not be valid against the new download (#1774).
func TestGrips_OpenIngest_remoteReplacedAfterStream(t *testing.T) {
	var body, cacheControl atomic.Value
	body.Store(dlBody1)
	srvr := newSwitchingServer(t, &body, &cacheControl)
	src := remoteSource(srvr.URL)
	cacheDir := tu.TempDir(t, "cache")

	dlFile := downloadBodyPath(t, cacheDir, src)
	var want checksum.Checksum
	got := ingestRemote(t, cacheDir, src, func() {
		// The ingest's download is complete, and on disk.
		var err error
		want, err = checksum.ForFile(dlFile)
		require.NoError(t, err)

		body.Store(dlBody2)
		ctx2, fs2, _ := newDownloadCacheIngester(t, cacheDir, true, nil)
		_, ok, err := fs2.CachedBackingSourceFor(ctx2, src)
		require.NoError(t, err)
		require.False(t, ok)
		r, err := fs2.NewReader(ctx2, src, false)
		require.NoError(t, err)
		b, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		require.Equal(t, dlBody2, string(b))
	})
	require.Equal(t, dlBody1, got)

	b, err := os.ReadFile(dlFile)
	require.NoError(t, err)
	require.Equal(t, dlBody2, string(b), "the download on disk is the new one")
	requirePublishedChecksum(t, cacheDir, src, want)
	require.False(t, cacheValidOnDisk(t, cacheDir, src),
		"the ingest cache holds the earlier download")
}

// TestGrips_OpenIngest_remoteReplacedAfterOpen verifies that if a remote
// source's download on disk, fresh enough not to be downloaded again, is
// replaced after an ingest opened it, but before the ingest cache's checksum
// is written, the checksum is that of the download the ingest read (#1774).
func TestGrips_OpenIngest_remoteReplacedAfterOpen(t *testing.T) {
	var body, cacheControl atomic.Value
	body.Store(dlBody1)
	cacheControl.Store("max-age=3600")
	srvr := newSwitchingServer(t, &body, &cacheControl)
	src := remoteSource(srvr.URL)
	cacheDir := tu.TempDir(t, "cache")

	// Download src, without ingesting it.
	ctx0, fs0, _ := newDownloadCacheIngester(t, cacheDir, true, nil)
	r, err := fs0.NewReader(ctx0, src, false)
	require.NoError(t, err)
	_, err = io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.NoError(t, fs0.Close())

	dlFile := downloadBodyPath(t, cacheDir, src)
	want, err := checksum.ForFile(dlFile)
	require.NoError(t, err)
	got := ingestRemote(t, cacheDir, src, func() {
		// Another process puts a new download in place, as the downloader
		// does: by renaming it over the earlier one.
		tmp := filepath.Join(filepath.Dir(dlFile), "body.new")
		require.NoError(t, os.WriteFile(tmp, []byte(dlBody2), 0o600))
		require.NoError(t, os.Rename(tmp, dlFile))
	})
	require.Equal(t, dlBody1, got)
	requirePublishedChecksum(t, cacheDir, src, want)
	require.False(t, cacheValidOnDisk(t, cacheDir, src),
		"the ingest cache holds the earlier download")
}

// TestGrips_OpenIngest_remoteCacheHit verifies that the ingest cache of a
// remote source is reused while its download is unchanged, whether the
// download is fresh, or stale and revalidated with the server, which answers
// "304 Not Modified".
func TestGrips_OpenIngest_remoteCacheHit(t *testing.T) {
	const etag = `"v1"`
	for _, revalidate := range []bool{false, true} {
		t.Run(fmt.Sprintf("revalidate=%v", revalidate), func(t *testing.T) {
			var notModified atomic.Int32
			srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !revalidate {
					w.Header().Set("Cache-Control", "max-age=3600")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
					w.Header().Set("ETag", etag)
					if r.Header.Get("If-None-Match") == etag {
						notModified.Add(1)
						w.WriteHeader(http.StatusNotModified)
						return
					}
				}
				w.Header().Set("Content-Type", "text/csv")
				_, _ = w.Write([]byte(dlBody1))
			}))
			t.Cleanup(srvr.Close)
			src := remoteSource(srvr.URL)
			cacheDir := tu.TempDir(t, "cache")

			require.Equal(t, dlBody1, ingestRemote(t, cacheDir, src, nil))
			require.True(t, cacheValidOnDisk(t, cacheDir, src))
			require.Empty(t, ingestRemote(t, cacheDir, src, nil), "the ingest cache is reused")
			if revalidate {
				require.Equal(t, int32(1), notModified.Load(), "the download is revalidated")
			}
		})
	}
}

// readIngest returns an ingest func that reads src to the end, storing what
// it read in data, as the CSV driver does: its reader is the ingesting one,
// which seals a download stream. If fail is non-nil, the ingest then returns
// fail.
func readIngest(fs *files.Files, src *source.Source, data *string, fail error,
) func(context.Context, driver.Grip) error {
	return readIngestWith(fs, src, true, data, fail)
}

// readIngestWith is like readIngest, but its reader is the ingesting one
// only if ingesting is true. The JSON and XLSX drivers read with ingesting
// false, so a download stream isn't sealed by the ingest.
func readIngestWith(fs *files.Files, src *source.Source, ingesting bool, data *string, fail error,
) func(context.Context, driver.Grip) error {
	return func(ctx context.Context, _ driver.Grip) error {
		r, err := fs.NewReader(ctx, src, ingesting)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(r)
		if errClose := r.Close(); err == nil {
			err = errClose
		}
		*data = string(b)
		if err == nil {
			err = fail
		}
		return err
	}
}

// TestGrips_OpenIngest_remoteIngestTwiceInProcess verifies that a remote
// source whose ingest isn't cached can be ingested again in the same
// process, reading a fresh download: the first ingest sealed the download
// stream, which can't be read again. The ingest isn't cached for a response
// with "Cache-Control: no-store", or with download caching disabled
// (#2080).
func TestGrips_OpenIngest_remoteIngestTwiceInProcess(t *testing.T) {
	testCases := []struct {
		name         string
		dlCache      bool
		cacheControl string
	}{
		{name: "no_store", dlCache: true, cacheControl: "no-store"},
		{name: "download_cache_off", dlCache: false},
	}

	for _, tc := range testCases {
		for _, ingesting := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/ingesting=%v", tc.name, ingesting), func(t *testing.T) {
				var body, cacheControl atomic.Value
				body.Store(dlBody1)
				cacheControl.Store(tc.cacheControl)
				srvr := newSwitchingServer(t, &body, &cacheControl)
				src := remoteSource(srvr.URL)
				ctx, fs, gs := newDownloadCacheIngester(t, tu.TempDir(t, "cache"), tc.dlCache, nil)

				for _, want := range []string{dlBody1, dlBody2} {
					body.Store(want)
					var got string
					func() {
						defer func() {
							if r := recover(); r != nil {
								t.Fatalf("ingest panicked: %v", r)
							}
						}()
						g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, true, readIngestWith(fs, src, ingesting, &got, nil))
						require.NoError(t, err)
						require.NoError(t, g.Close())
					}()
					require.Equal(t, want, got)
				}
			})
		}
	}
}

// TestGrips_OpenIngest_remoteStaleReads verifies that the downloads read by
// an earlier ingest of a remote source in the same process don't keep a
// later ingest from being cached. The earlier ingest failed, or had the
// ingest cache disabled, so its record of the downloads read wasn't
// consumed, and the download has since been replaced (#2080).
func TestGrips_OpenIngest_remoteStaleReads(t *testing.T) {
	for _, failFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("failFirst=%v", failFirst), func(t *testing.T) {
			var body, cacheControl atomic.Value
			body.Store(dlBody1)
			cacheControl.Store("max-age=3600")
			srvr := newSwitchingServer(t, &body, &cacheControl)
			src := remoteSource(srvr.URL)
			cacheDir := tu.TempDir(t, "cache")

			// Another process downloads src, so that both ingests read the
			// download on disk, which is fresh.
			ctx0, fs0, _ := newDownloadCacheIngester(t, cacheDir, true, nil)
			r, err := fs0.NewReader(ctx0, src, false)
			require.NoError(t, err)
			_, err = io.ReadAll(r)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			require.NoError(t, fs0.Close())

			ctx, fs, gs := newDownloadCacheIngester(t, cacheDir, true, nil)

			var got string
			errIngest := errors.New("ingest failed")
			if failFirst {
				_, err = gs.OpenIngest(ctx, src, driver.ModeReadOnly, true, readIngest(fs, src, &got, errIngest))
				require.ErrorIs(t, err, errIngest)
			} else {
				g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, false, readIngest(fs, src, &got, nil))
				require.NoError(t, err)
				require.NoError(t, g.Close())
			}
			require.Equal(t, dlBody1, got)

			// Another process puts a new download in place.
			dlFile := downloadBodyPath(t, cacheDir, src)
			tmp := filepath.Join(filepath.Dir(dlFile), "body.new")
			require.NoError(t, os.WriteFile(tmp, []byte(dlBody2), 0o600))
			require.NoError(t, os.Rename(tmp, dlFile))
			want, err := checksum.ForFile(dlFile)
			require.NoError(t, err)

			g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, true, readIngest(fs, src, &got, nil))
			require.NoError(t, err)
			require.NoError(t, g.Close())
			require.Equal(t, dlBody2, got)
			requirePublishedChecksum(t, cacheDir, src, want)
		})
	}
}

// TestGrips_OpenIngest_remoteIngestTwiceNoStoreOlderDownload verifies that
// a second ingest, in the same process, of a remote source whose response
// wasn't stored reads a fresh response, not an older download that's still
// on disk, which the server hasn't confirmed as current. An ingest into the
// ingest cache checks the download's freshness before it reads it; an
// ingest with the ingest cache disabled doesn't, so it must not take the
// older download (#2080).
func TestGrips_OpenIngest_remoteIngestTwiceNoStoreOlderDownload(t *testing.T) {
	for _, allowCache := range []bool{true, false} {
		t.Run(fmt.Sprintf("allowCache=%v", allowCache), func(t *testing.T) {
			var body, cacheControl atomic.Value
			body.Store(dlBody1)
			srvr := newSwitchingServer(t, &body, &cacheControl)
			src := remoteSource(srvr.URL)
			cacheDir := tu.TempDir(t, "cache")

			// Another process leaves a cacheable download on disk.
			require.Equal(t, dlBody1, ingestRemote(t, cacheDir, src, nil))

			cacheControl.Store("no-store")
			ctx, fs, gs := newDownloadCacheIngester(t, cacheDir, true, nil)
			for _, want := range []string{dlBody2, "a,b\n5,6\n7,8\n9,10\n"} {
				body.Store(want)
				var got string
				g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, allowCache, readIngest(fs, src, &got, nil))
				require.NoError(t, err)
				require.NoError(t, g.Close())
				require.Equal(t, want, got)
			}
		})
	}
}

// TestGrips_OpenIngest_remoteIngestTwiceDownloadCleared verifies that a
// second ingest, in the same process, of a remote source downloads it again
// if the download that the first ingest put on disk has since been cleared,
// as by "sq cache clear" in another process (#2080).
func TestGrips_OpenIngest_remoteIngestTwiceDownloadCleared(t *testing.T) {
	var body, cacheControl atomic.Value
	body.Store(dlBody1)
	srvr := newSwitchingServer(t, &body, &cacheControl)
	src := remoteSource(srvr.URL)
	cacheDir := tu.TempDir(t, "cache")
	ctx, fs, gs := newDownloadCacheIngester(t, cacheDir, true, nil)

	var got string
	g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, false, readIngest(fs, src, &got, nil))
	require.NoError(t, err)
	require.NoError(t, g.Close())
	require.Equal(t, dlBody1, got)

	dlFile := downloadBodyPath(t, cacheDir, src)
	require.FileExists(t, dlFile)
	require.NoError(t, os.RemoveAll(filepath.Dir(filepath.Dir(dlFile))))

	body.Store(dlBody2)
	g, err = gs.OpenIngest(ctx, src, driver.ModeReadOnly, false, readIngest(fs, src, &got, nil))
	require.NoError(t, err)
	require.NoError(t, g.Close())
	require.Equal(t, dlBody2, got)
}

// TestGrips_OpenIngest_remoteFilesizeAfterFailedRetry verifies that the size
// of a remote source's download that wasn't stored is still known after a
// second ingest of the source, in the same process, fails to download it
// again: a grip on the first ingest may still be open. That grip holds the
// ingest cache's lock shared, so the second ingest is one with the ingest
// cache disabled (#2080).
func TestGrips_OpenIngest_remoteFilesizeAfterFailedRetry(t *testing.T) {
	var failing atomic.Bool
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(dlBody1))
	}))
	t.Cleanup(srvr.Close)
	src := remoteSource(srvr.URL)
	ctx, fs, gs := newDownloadCacheIngester(t, tu.TempDir(t, "cache"), true, nil)

	var got string
	g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, true, readIngest(fs, src, &got, nil))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, g.Close()) })
	require.Equal(t, dlBody1, got)

	failing.Store(true)
	_, err = gs.OpenIngest(ctx, src, driver.ModeReadOnly, false, readIngest(fs, src, &got, nil))
	require.Error(t, err)

	size, err := fs.Filesize(ctx, src)
	require.NoError(t, err)
	require.Equal(t, int64(len(dlBody1)), size)
}

// TestGrips_OpenIngest_remoteIngestTwiceRevalidates verifies that a second
// ingest, in the same process, of a remote source whose response was stored,
// but must be revalidated ("Cache-Control: no-cache"), checks the download
// with the server, as a new sq process does, rather than read the download
// on disk. The ingests don't use the ingest cache, whose own check would
// revalidate the download (#2080).
func TestGrips_OpenIngest_remoteIngestTwiceRevalidates(t *testing.T) {
	for _, ingesting := range []bool{true, false} {
		t.Run(fmt.Sprintf("ingesting=%v", ingesting), func(t *testing.T) {
			var body, cacheControl atomic.Value
			body.Store(dlBody1)
			cacheControl.Store("no-cache")
			srvr := newSwitchingServer(t, &body, &cacheControl)
			src := remoteSource(srvr.URL)
			ctx, fs, gs := newDownloadCacheIngester(t, tu.TempDir(t, "cache"), true, nil)

			for _, want := range []string{dlBody1, dlBody2} {
				body.Store(want)
				var got string
				g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, false, readIngestWith(fs, src, ingesting, &got, nil))
				require.NoError(t, err)
				require.NoError(t, g.Close())
				require.Equal(t, want, got)
			}
		})
	}
}

// TestGrips_OpenIngest_remoteAfterDetection verifies that a remote source
// whose type was detected in the same process, which downloads the source
// into the download dir of a source without a type, is downloaded into its
// own download dir and cached on its first ingest, and that a subsequent
// ingest revalidates and updates the cache (#2080, #1783).
func TestGrips_OpenIngest_remoteAfterDetection(t *testing.T) {
	var body, cacheControl atomic.Value
	body.Store(dlBody1)
	srvr := newSwitchingServer(t, &body, &cacheControl)
	src := remoteSource(srvr.URL)
	cacheDir := tu.TempDir(t, "cache")
	ctx, fs, gs := newDownloadCacheIngester(t, cacheDir, true, nil)
	fs.AddDriverDetectors(func(context.Context, files.NewReaderFunc) (drivertype.Type, float32, error) {
		return drivertype.CSV, 1, nil
	})

	typ, err := fs.DetectType(ctx, src.Handle, src.Location)
	require.NoError(t, err)
	require.Equal(t, drivertype.CSV, typ)

	// The first ingest downloads into src's own download dir rather than
	// reusing the type-less detection stream, so the ingest is cached right away.
	var got string
	g, err := gs.OpenIngest(ctx, src, driver.ModeReadOnly, true, readIngest(fs, src, &got, nil))
	require.NoError(t, err)
	require.NoError(t, g.Close())
	require.Equal(t, dlBody1, got)
	b, err := os.ReadFile(downloadBodyPath(t, cacheDir, src))
	require.NoError(t, err)
	require.Equal(t, dlBody1, string(b), "src is downloaded into its own download dir")
	require.True(t, checksumsPublished(t, cacheDir, src))

	body.Store(dlBody2)
	g, err = gs.OpenIngest(ctx, src, driver.ModeReadOnly, true, readIngest(fs, src, &got, nil))
	require.NoError(t, err)
	require.NoError(t, g.Close())
	require.Equal(t, dlBody2, got)
	b, err = os.ReadFile(downloadBodyPath(t, cacheDir, src))
	require.NoError(t, err)
	require.Equal(t, dlBody2, string(b), "src is downloaded into its own download dir")
	require.True(t, checksumsPublished(t, cacheDir, src))
}
