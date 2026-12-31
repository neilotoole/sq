package files

import (
	"context"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/neilotoole/streamcache"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/files/internal/downloader"
	"github.com/neilotoole/sq/libsq/source"
)

var (
	OptHTTPRequestTimeout = options.NewDuration(
		"http.request.timeout",
		nil,
		time.Second*10,
		"HTTP/S request initial response timeout duration",
		`How long to wait for initial response from a HTTP/S endpoint before timeout
occurs. Reading the body of the response, such as a large HTTP file download,
is not affected by this option. Example: 500ms or 3s.

Contrast with http.response.timeout.`,
		options.TagSource,
	)
	OptHTTPResponseTimeout = options.NewDuration(
		"http.response.timeout",
		nil,
		0,
		"HTTP/S request completion timeout duration",
		`How long to wait for the entire HTTP transaction to complete. This includes
reading the body of the response, such as a large HTTP file download. Typically
this is set to 0, indicating no timeout.

Contrast with http.request.timeout.`,
		options.TagSource,
	)
	OptHTTPSInsecureSkipVerify = options.NewBool(
		"https.insecure-skip-verify",
		nil,
		false,
		"Skip HTTPS TLS verification",
		"Skip HTTPS TLS verification. Useful when downloading against self-signed certs.",
		options.TagSource,
	)
	OptDownloadContinueOnError = downloader.OptContinueOnError
	OptDownloadCache           = downloader.OptCache
)

// maybeStartDownload returns the remote file for src, either as the path to an
// already-cached file (dlFile) or as a stream of an in-progress download
// (dlStream). Exactly one of the three results is set: dlFile is non-empty, or
// dlStream is non-nil, or err is non-nil.
//
// Resolution order:
//   - If src's download path is already recorded in Files.downloadedFiles, it
//     is returned.
//   - If a download stream for src is already registered in Files.streams, it
//     is returned. A stream stays registered when the download completes, so
//     a completed download is re-served from its stream here, until the
//     stream is sealed: then it's retired once it has ended (see
//     retireSealedStream), and the download is resolved afresh. The cache
//     checks (cachedBackingSourceForFile and cachedBackingSourceForRemoteFile)
//     treat src as still downloading until the stream completes, and the
//     download is on disk: see streamOnDisk.
//   - Otherwise a downloader is consulted, under the download lock (see
//     DownloadLockAcquire). If checkFresh is false and the file is already
//     cached on disk, that path is returned (but is not added to
//     downloadedFiles). Otherwise the downloader either returns an
//     already-cached file path (which is added to downloadedFiles) or starts a
//     new download, whose stream is added to Files.streams and returned. The
//     download lock is held until the download completes (see
//     unlockWhenFilled).
//
// The caller must hold fs.mu. maybeStartDownload releases fs.mu while it
// waits for the download lock, so that wait does not hold up other work in
// this process, and takes fs.mu again before it returns. The download lock
// is a process-level lock, so once it is held maybeStartDownload consults
// the download record again: another goroutine may have started the
// download while fs.mu was free.
//
// REVISIT: look into use of checkFresh?
func (fs *Files) maybeStartDownload(ctx context.Context, src *source.Source, checkFresh bool) (dlFile string,
	dlStream *streamcache.Stream, err error,
) {
	dlDir, _, err := fs.downloadPaths(src)
	if err != nil {
		return "", nil, err
	}

	if err = fs.retireSealedStream(dlDir, src.Handle); err != nil {
		return "", nil, err
	}
	if _, ok := fs.refetch[dlDir]; ok {
		// src's download stream was retired: check a download on disk with
		// the server, as a new sq process does.
		checkFresh = true
	}

	if file, stream, ok := fs.downloadOnRecordLocked(dlDir); ok {
		return file, stream, nil
	}

	unlock, err := fs.acquireDownloadLock(ctx, src)
	if err != nil {
		return "", nil, err
	}

	// Close can run while this wait holds no mutex. It closes stream
	// sources and sweeps the cache without clearing the download maps, so
	// a record found now may already be unusable.
	if fs.closedLocked() {
		unlock()
		return "", nil, errz.New("files closed")
	}

	// While fs.mu was free another goroutine may have sealed and retired
	// the stream. retireSealedStream is idempotent: once the stream is
	// gone from fs.streams, a second call returns nil.
	if err = fs.retireSealedStream(dlDir, src.Handle); err != nil {
		unlock()
		return "", nil, err
	}
	if _, ok := fs.refetch[dlDir]; ok {
		// src's download stream was retired: check a download on disk with
		// the server, as a new sq process does.
		checkFresh = true
	}

	// Another goroutine may have started or finished the download while
	// fs.mu was free. The download lock does not keep that out.
	if file, stream, ok := fs.downloadOnRecordLocked(dlDir); ok {
		unlock()
		return file, stream, nil
	}

	defer func() {
		if dlStream != nil {
			fs.unlockWhenFilled(dlStream, unlock)
			return
		}
		unlock()
	}()

	// The downloader reads its options, such as OptDownloadCache, from ctx
	// alone. Merge src's own options in, as the rest of Files reads them
	// (see CachedBackingSourceOnDisk), so that the downloader agrees with it
	// on whether the download is kept on disk.
	ctx = options.NewContext(ctx, options.Merge(options.FromContext(ctx), src.Options))

	dldr, err := fs.downloaderFor(ctx, src)
	if err != nil {
		return "", nil, err
	}

	if !checkFresh {
		// If we don't care about freshness, check if the download is
		// already on disk. If so, Downloader.CacheFile will return the
		// path to the cached file.
		dlFile, err = dldr.CacheFile(ctx)
		if err == nil && dlFile != "" {
			// The file is already on disk, so we can just return it.
			// REVISIT: Should we add dlFile to the downloadFiles map?
			return dlFile, nil, err
		}
	}

	// Cancel the request itself to unblock a read of the response body,
	// even if the download started during type detection.
	downloadCtx, cancel := context.WithCancel(ctx)
	dlFile, dlStream, err = dldr.Get(downloadCtx)
	if err == nil {
		delete(fs.refetch, dlDir)
		delete(fs.retiredSizes, dlDir)
	}
	switch {
	case err != nil:
		cancel()
		return "", nil, err
	case dlFile != "":
		cancel()
		// The file is already on disk, so we can just return it.
		fs.downloadedFiles[dlDir] = dlFile
		return dlFile, nil, nil
	default:
		// A new download stream was created. Append it to Files.streams,
		// and return the stream.
		fs.streams[dlDir] = dlStream
		fs.interruptRead[dlDir] = cancel
		fs.clnup.Add(cancel)
		return "", dlStream, nil
	}
}

// retireSealedStream retires the download stream registered for dlDir, if
// it's sealed, and has ended: no reader can be created for a sealed stream,
// so it can't be read again, such as by a second ingest of the source in
// this process. The next read of the source then gets the download as a new
// sq process does: the next download checks the freshness of a download on
// disk with the server (see Files.refetch), rather than read it from disk as
// it is. If the stream's download wasn't put on disk (see
// downloader.CacheChecksumOf), as for a response that wasn't stored, or a
// download that failed, the download on disk, if any, is an earlier one, and
// the stream's download size is kept, for Files.Filesize. A stream is sealed
// by its ingesting reader, or when an ingest ends (see Files.EndIngest). A
// stream that isn't sealed stays registered, so that its readers share the
// download. retireSealedStream returns an error naming handle if the stream
// is sealed, but hasn't ended: a reader is still reading it.
//
// The caller must hold fs.mu.
func (fs *Files) retireSealedStream(dlDir, handle string) error {
	stream, ok := fs.streams[dlDir]
	if !ok {
		return nil
	}
	if _, sealed := fs.sealedStreams[stream]; !sealed {
		return nil
	}

	// Check Filled first: a stream can be both filled and done, and a
	// select with both ready picks one at random.
	var filled bool
	select {
	case <-stream.Filled():
		filled = true
	default:
		select {
		case <-stream.Done():
		default:
			return errz.Errorf("download of %s is still being read", handle)
		}
	}

	delete(fs.streams, dlDir)
	delete(fs.sealedStreams, stream)
	if cancel := fs.interruptRead[dlDir]; cancel != nil {
		// The download's request has ended, or isn't read any more.
		cancel()
	}
	delete(fs.interruptRead, dlDir)

	fs.refetch[dlDir] = struct{}{}
	if _, _, onDisk := downloader.CacheChecksumOf(stream); onDisk {
		delete(fs.retiredSizes, dlDir)
		return nil
	}
	if filled {
		// Filled is closed, so Total returns at once.
		if size, err := stream.Total(context.Background()); err == nil {
			fs.retiredSizes[dlDir] = int64(size)
		}
	}
	return nil
}

// DownloadLockAcquire acquires the download lock of src, a remote source:
// the cache lock of the download dir in src's cache dir, exclusive, honoring
// [OptCacheLockTimeout]. It's held while the downloader reads or writes the
// download dir, and for as long as a download is in progress, so that
// clearing the cache doesn't delete a download in another sq process while
// it's written, and so that two sq processes don't write the same download
// at once. The download dir has a lock of its own, rather than sharing the
// lock of src's cache dir, because an ingest of src, which holds that lock
// exclusive, can start while the download is still in progress.
//
// An ingest that holds the lock of src's cache dir only shared, as an ingest
// with the ingest cache disabled does, holds the download lock for the whole
// ingest: see driver.Grips.OpenIngest. The lock is a process-level lock (see
// package lockfile), so the downloads that the holder itself starts aren't
// kept out. The caller must invoke the returned unlock func.
func (fs *Files) DownloadLockAcquire(ctx context.Context, src *source.Source) (unlock func(), err error) {
	cacheDir, err := fs.CacheDirFor(src)
	if err != nil {
		return nil, err
	}
	if downloadLockHook != nil {
		downloadLockHook()
	}
	return cacheDirLockAcquire(ctx, filepath.Join(cacheDir, downloadDirName), src.Handle+": download", false)
}

// downloadLockHook, if non-nil, is called by DownloadLockAcquire before it
// acquires the lock. Tests use it to act just as a caller goes to wait for
// the lock, and to check that a caller doesn't take the lock; it is always
// nil otherwise.
var downloadLockHook func()

// acquireDownloadLock waits for src's download lock without holding fs.mu.
// The caller must hold fs.mu. When this returns, fs.mu is held again, even
// if DownloadLockAcquire panics.
func (fs *Files) acquireDownloadLock(ctx context.Context, src *source.Source) (unlock func(), err error) {
	fs.mu.Unlock()
	defer fs.mu.Lock()
	return fs.DownloadLockAcquire(ctx, src)
}

// downloadOnRecordLocked returns the download record for dlDir (see
// Files.downloadPaths), if fs has one. The caller must hold fs.mu.
func (fs *Files) downloadOnRecordLocked(dlDir string) (dlFile string, dlStream *streamcache.Stream, ok bool) {
	if dlFile, ok = fs.downloadedFiles[dlDir]; ok {
		return dlFile, nil, true
	}
	if dlStream, ok = fs.streams[dlDir]; ok {
		return "", dlStream, true
	}
	return "", nil, false
}

// closedLocked reports whether Close has been invoked. The caller must hold
// fs.mu.
func (fs *Files) closedLocked() bool {
	select {
	case <-fs.closed:
		return true
	default:
		return false
	}
}

// unlockWhenFilled invokes unlock, which releases the download lock (see
// DownloadLockAcquire), once stream's download completes or fails, or its
// readers are all closed, which ends the download, or when fs is closed,
// whichever happens first. If the stream is done, its source is closed
// first (see closeDoneStreamSource), so that a partly read download's
// staging dir is removed before another process can take the lock and
// write its own download there.
func (fs *Files) unlockWhenFilled(stream *streamcache.Stream, unlock func()) {
	unlock = sync.OnceFunc(unlock)
	fs.downloadUnlocks = append(fs.downloadUnlocks, unlock)
	go func() {
		select {
		case <-stream.Filled():
		case <-stream.Done():
		case <-fs.closed:
		}
		closeDoneStreamSource(fs.log, stream)
		unlock()
	}()
}

// downloadPaths returns the paths for src's download cache dir and
// cache body file. It is not guaranteed that the returned paths exist.
func (fs *Files) downloadPaths(src *source.Source) (dlDir, dlFile string, err error) {
	var cacheDir string
	cacheDir, err = fs.CacheDirFor(src)
	if err != nil {
		return "", dlFile, err
	}

	// Note: we depend on internal knowledge of the downloader impl here,
	// which is not great. It might be better to implement a function
	// in pkg downloader.
	dlDir = filepath.Join(cacheDir, downloadDirName, checksum.Sum([]byte(src.Location.Reveal())))
	dlFile = filepath.Join(dlDir, "main", "body")
	return dlDir, dlFile, nil
}

// downloaderFor returns the downloader.Downloader for src, creating
// and caching it if necessary. Downloaders are cached by download dir, not
// by handle: a source's download dir depends on the rest of the source too
// (see Files.sourceHash), and type detection downloads a source without a
// type, under the same handle, into another dir.
func (fs *Files) downloaderFor(ctx context.Context, src *source.Source) (*downloader.Downloader, error) {
	dlDir, _, err := fs.downloadPaths(src)
	if err != nil {
		return nil, err
	}

	dl, ok := fs.downloaders[dlDir]
	if ok {
		return dl, nil
	}
	if err = ioz.RequireDir(dlDir); err != nil {
		return nil, err
	}

	c := fs.httpClientFor(ctx, src)
	if dl, err = downloader.New(src.Handle, c, src.Location.Reveal(), dlDir); err != nil {
		return nil, err
	}
	fs.downloaders[dlDir] = dl
	return dl, nil
}

func (fs *Files) httpClientFor(ctx context.Context, src *source.Source) *http.Client {
	o := options.Merge(options.FromContext(ctx), src.Options)
	return httpz.NewClient(
		httpz.DefaultUserAgent,
		httpz.OptRequestTimeout(OptHTTPRequestTimeout.Get(o)),
		httpz.OptResponseTimeout(OptHTTPResponseTimeout.Get(o)),
		httpz.OptInsecureSkipVerify(OptHTTPSInsecureSkipVerify.Get(o)),
	)
}
