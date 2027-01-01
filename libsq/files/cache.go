package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neilotoole/streamcache"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/usertemp"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/retry"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/files/internal/downloader"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// OptCacheLockTimeout is the time allowed to acquire a cache lock.
//
// See also: driver.OptIngestCache.
var OptCacheLockTimeout = options.NewDuration(
	"cache.lock.timeout",
	nil,
	time.Second*5,
	"Wait timeout to acquire cache lock",
	`Wait timeout to acquire cache lock. During this period, retry will occur
if the lock is already held by another process. If zero, no retry occurs.`,
)

// CacheDir returns the cache dir. It is not guaranteed that the
// returned dir exists.
func (fs *Files) CacheDir() string {
	return fs.cacheDir
}

// TempDir returns the temp dir. It is not guaranteed that the
// returned dir exists.
func (fs *Files) TempDir() string {
	return fs.tempDir
}

// CacheDirFor gets the cache dir for src. It is not guaranteed that the
// returned dir exists or is accessible.
//
// For stdin, each call returns a new, unique dir, because stdin is different
// input every time. A caller that uses the dir more than once, such as to
// lock the dir and then write into it, must call CacheDirFor once and pass
// the dir along. An ingest of stdin uses PrivateCacheDir instead.
func (fs *Files) CacheDirFor(src *source.Source) (dir string, err error) {
	handle := src.Handle
	if err = source.ValidHandle(handle); err != nil {
		return "", errz.Wrapf(err, "cache dir: invalid handle: %s", handle)
	}

	// A hand-edited config can give a remote source the stdin handle. It isn't
	// stdin: its download state is keyed by its dir, which must stay the same.
	if handle == source.StdinHandle && src.Location.Kind() != location.KindHTTP {
		handle += "_" + stringz.UniqN(32)
	}

	return filepath.Join(fs.sourceHandleDir(handle), fs.sourceHash(src)), nil
}

// sourceHandleDir returns the parent dir of all of handle's cache dirs:
// CacheDirFor returns sourceHandleDir(handle)/<location-hash>. This is
// the single encoding of the handle-to-path layout; keep CacheDirFor and
// CacheClearSourceAll in sync by changing only this function.
func (fs *Files) sourceHandleDir(handle string) string {
	return filepath.Join(
		fs.cacheDir,
		"sources",
		filepath.Join(strings.Split(strings.TrimPrefix(handle, "@"), "/")...),
	)
}

// WriteIngestChecksum is invoked (after successful ingestion) to write the
// checksum of the source document file vs the ingest DB. Thus, if the source
// document changes, the checksum will no longer match, and the ingest DB
// will be considered invalid.
//
// For a remote source, the checksum is that of the download that the ingest
// read (see Files.downloadReads), which may no longer be the download on
// disk: another download of the source, outside an ingest, holds only the
// download lock, and can replace the download once the ingest's download
// completes. If the ingest didn't read a single download that's on disk, as
// the source's download file, no checksum is written, and the ingest DB isn't
// reused: the response may not have been stored, as with "Cache-Control:
// no-store", or the download read may have changed during the ingest.
func (fs *Files) WriteIngestChecksum(ctx context.Context, src, backingSrc *source.Source) (err error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	log := lg.FromContext(ctx)

	var ingestFilePath string
	var sum checksum.Checksum
	if src.Location.Kind() == location.KindHTTP {
		var dlDir string
		if dlDir, ingestFilePath, err = fs.downloadPaths(src); err != nil {
			return err
		}
		var ok bool
		if sum, ok, err = fs.ingestedDownloadChecksum(dlDir, ingestFilePath); err != nil {
			return err
		}
		if !ok {
			log.Info("Ingest cache not published: the ingest didn't read a single download on disk",
				lga.Src, src, lga.Dest, backingSrc)
			return nil
		}
	} else {
		if ingestFilePath, err = fs.filepath(src); err != nil {
			return err
		}
		if sum, err = checksum.ForFile(ingestFilePath); err != nil {
			log.Warn("Failed to compute checksum for source file; caching not in effect",
				lga.Src, src, lga.Dest, backingSrc, lga.Path, ingestFilePath, lga.Err, err)
			return err
		}
	}

	var srcCacheDir, checksumsPath string
	if srcCacheDir, _, checksumsPath, err = fs.CachePaths(src); err != nil {
		return err
	}

	// checksum.WriteFile doesn't create parent dirs, so ensure the cache leaf
	// dir exists; otherwise the write fails when this is the first thing to
	// touch the leaf.
	if err = ioz.RequireDir(srcCacheDir); err != nil {
		return errz.Wrap(err, "write ingest checksum")
	}

	if err = checksum.WriteFile(checksumsPath, sum, ingestFilePath); err != nil {
		log.Warn("Failed to write checksum; file caching not in effect",
			lga.Src, src, lga.Dest, backingSrc, lga.Path, ingestFilePath, lga.Err, err)
	}
	return err
}

// ingestedDownloadChecksum returns the checksum of the download in dlDir that
// its readers read (see Files.downloadReads), and consumes the record of the
// downloads read. A download error that a reader of any stream read has already
// received is returned first, whatever else was read. It returns false if no
// download was read; or if more than one was; or if the download read isn't on
// disk as dlFile.
//
// It doesn't wait for a download stream. The ingest is over, and a stream
// that it read to the end has put its download in place: the stream does
// that before its readers receive io.EOF (see downloader.CacheChecksumOf).
// A stream that hasn't is one that doesn't write its download to the cache,
// as for a response that wasn't stored; or one that the ingest read only
// partway, which may never end. Neither download is on disk.
func (fs *Files) ingestedDownloadChecksum(dlDir, dlFile string) (
	sum checksum.Checksum, ok bool, err error,
) {
	reads := fs.downloadReads[dlDir]
	delete(fs.downloadReads, dlDir)

	// A download error that a reader has already received fails the ingest,
	// whatever else the record holds.
	for _, read := range reads {
		if read.stream != nil {
			if err = downloadStreamErr(read.stream); err != nil {
				return "", false, err
			}
		}
	}

	for _, read := range reads {
		path, readSum := read.path, read.sum
		if read.stream != nil {
			if path, readSum, ok = downloader.CacheChecksumOf(read.stream); !ok {
				return "", false, nil
			}
		}
		if path != dlFile || (sum != "" && readSum != sum) {
			return "", false, nil
		}
		sum = readSum
	}
	return sum, sum != "", nil
}

// downloadStreamErr returns the error that stream, a download stream,
// received from its download, if any, other than io.EOF. It doesn't wait
// for the download. The stream records its download's error as it closes
// the channel returned by Stream.Filled, so until then there's none. Once
// it's closed, Stream.Total returns the error at once. Stream.Err isn't
// used: it can wait for a reader of the stream that is closing the
// response body.
func downloadStreamErr(stream *streamcache.Stream) error {
	select {
	case <-stream.Filled():
	default:
		return nil
	}
	if _, err := stream.Total(context.Background()); err != nil {
		return errz.Wrap(err, "ingest download")
	}
	return nil
}

// CachedBackingSourceFor returns the underlying backing source for src, if
// it exists. If it does not exist, ok returns false.
func (fs *Files) CachedBackingSourceFor(ctx context.Context, src *source.Source) (backingSrc *source.Source,
	ok bool, err error,
) {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	switch src.Location.Kind() {
	case location.KindFile:
		return fs.cachedBackingSourceForFile(ctx, src)
	case location.KindHTTP:
		return fs.cachedBackingSourceForRemoteFile(ctx, src)
	default:
		return nil, false, errz.Errorf("caching not applicable for source: %s", src.Handle)
	}
}

// CachedBackingSourceOnDisk is like CachedBackingSourceFor, except that for a
// remote source, it checks the cache against the source's download already
// on disk, without contacting the server, or starting a download. So it
// doesn't take the download lock (see DownloadLockAcquire). A remote source
// has no cached backing source if it hasn't been downloaded; or if this
// process has started a download of it that is in progress, or failed, or
// isn't written to disk (see streamOnDisk); or if another process replaces
// the download while it's checked; or if download caching is disabled
// ([OptDownloadCache]): then the download on disk may be stale, and nothing
// would refresh it.
func (fs *Files) CachedBackingSourceOnDisk(ctx context.Context, src *source.Source) (backingSrc *source.Source,
	ok bool, err error,
) {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	switch src.Location.Kind() {
	case location.KindFile:
		return fs.cachedBackingSourceForFile(ctx, src)
	case location.KindHTTP:
		if !OptDownloadCache.Get(options.Merge(options.FromContext(ctx), src.Options)) {
			return nil, false, nil
		}
		dlDir, dlFile, err := fs.downloadPaths(src)
		if err != nil {
			return nil, false, err
		}
		if _, ok = fs.refetch[dlDir]; ok {
			// This process retired a download of src that may not be the
			// one on disk, and hasn't downloaded src since: see
			// retireSealedStream.
			return nil, false, nil
		}
		if !ioz.FileAccessible(dlFile) {
			return nil, false, nil
		}
		if onDiskCheckHook != nil {
			onDiskCheckHook()
		}
		backingSrc, ok, err = fs.cachedBackingSourceForFile(ctx, src)
		if errors.Is(err, os.ErrNotExist) {
			// A download in another process, which holds only the download
			// lock, replaced the download after it was found above.
			return nil, false, nil
		}
		return backingSrc, ok, err
	default:
		return nil, false, errz.Errorf("caching not applicable for source: %s", src.Handle)
	}
}

// streamOnDisk reports whether stream is the stream of a completed download
// that is on disk at dlFile: the stream writes the download to that file in
// the download cache (see downloader.CacheFileOf), and its source was read
// to the end. The downloader puts the download in place before the stream
// sees io.EOF.
//
// It's false for a nil stream; for a download in progress, or failed; and
// for a download that isn't written to disk, such as that of a response with
// "Cache-Control: no-store": then a download on disk is an earlier one. It's
// also false for a download written to another file.
func streamOnDisk(stream *streamcache.Stream, dlFile string) bool {
	if stream == nil {
		return false
	}
	if fp, ok := downloader.CacheFileOf(stream); !ok || fp != dlFile {
		return false
	}
	select {
	case <-stream.Filled():
		// Filled is closed, so Total returns at once, without taking the
		// stream's lock, which a reader closing the response body holds.
		// It returns no error if the download was read to io.EOF.
		_, err := stream.Total(context.Background())
		return err == nil
	default:
		return false
	}
}

// onDiskCheckHook, if non-nil, is called by CachedBackingSourceOnDisk after
// it finds a remote source's download on disk, and before it checks the
// cache against it. Tests use it to force a race; it is always nil
// otherwise.
var onDiskCheckHook func()

// cachedBackingSourceForFile returns the underlying cached backing
// source for src, if it exists.
func (fs *Files) cachedBackingSourceForFile(ctx context.Context, src *source.Source) (*source.Source, bool, error) {
	var srcFilepath string
	var err error
	if src.Location.Kind() == location.KindHTTP {
		var dlDir string
		if dlDir, srcFilepath, err = fs.downloadPaths(src); err != nil {
			return nil, false, err
		}
		if _, dlFileExists := fs.downloadedFiles[dlDir]; !dlFileExists {
			// It's NOT the case that the file has just been downloaded.
			// So, we check if there's an active download happening. A
			// download's stream stays registered after the download completes,
			// until it's retired (see retireSealedStream); once it has
			// completed, and the download is on disk, as src's download file,
			// it's checked below like any other.
			if dlStream, ok := fs.streams[dlDir]; ok && !streamOnDisk(dlStream, srcFilepath) {
				lg.FromContext(ctx).Debug("Source has download stream, so backing cache DB not valid", lga.Src, src)
				return nil, false, nil
			}
		}
	} else if srcFilepath, err = fs.filepath(src); err != nil {
		return nil, false, err
	}

	_, cacheDBPath, checksumsPath, err := fs.CachePaths(src)
	if err != nil {
		return nil, false, err
	}

	if !ioz.FileAccessible(checksumsPath) {
		return nil, false, nil
	}

	mChecksums, err := checksum.ReadFile(checksumsPath)
	if err != nil {
		return nil, false, err
	}

	cachedChecksum, ok := mChecksums[srcFilepath]
	if !ok {
		return nil, false, nil
	}

	srcChecksum, err := checksum.ForFile(srcFilepath)
	if err != nil {
		return nil, false, err
	}

	if srcChecksum != cachedChecksum {
		return nil, false, nil
	}

	// The checksums match, so we can use the cached DB,
	// if it exists.
	if !ioz.FileAccessible(cacheDBPath) {
		return nil, false, nil
	}

	backingSrc := &source.Source{
		Handle: src.Handle + "_cached",
		// The path isn't a template, even if it looks like it has a placeholder.
		Location: location.ParseLiteral(drivertype.SQLite, "sqlite3://"+cacheDBPath),
	}

	lg.FromContext(ctx).Debug("Found cached backing source DB", lga.Src, src, "backing_src", backingSrc)
	return backingSrc, true, nil
}

// cachedBackingSourceForRemoteFile returns the underlying cached backing
// source for src, if it exists.
func (fs *Files) cachedBackingSourceForRemoteFile(ctx context.Context, src *source.Source) (*source.Source,
	bool, error,
) {
	log := lg.FromContext(ctx)

	downloadedFile, dlStream, err := fs.maybeStartDownload(ctx, src, true)
	if err != nil {
		return nil, false, err
	}

	if downloadedFile != "" {
		log.Debug("Found cached download file", lga.Src, src, lga.Path, downloadedFile)
		return fs.cachedBackingSourceForFile(ctx, src)
	}

	_, dlFile, err := fs.downloadPaths(src)
	if err != nil {
		return nil, false, err
	}
	if !streamOnDisk(dlStream, dlFile) {
		log.Debug("No cached download file", lga.Src, src)
		return nil, false, nil
	}

	// The stream is that of a download of src that this process has already
	// completed, and that hasn't been retired: it isn't sealed (see
	// retireSealedStream). The download is on disk, so check the cache
	// against it, rather than ingest src again.
	log.Debug("Found completed download", lga.Src, src, lga.Path, dlFile)
	return fs.cachedBackingSourceForFile(ctx, src)
}

// Ingest cache file names, used by CachePaths. The names carry the ingest
// cache version: bump it whenever ingest output changes (for example, a
// column that used to be detected as one kind is now detected as another,
// or values are now stored differently), so that caches built by an older
// sq are ignored and the source is ingested afresh. A cache written by an
// older version is left in place until the source is next ingested, which
// clears the source's cache dir.
//
// The version is deliberately not part of the cache dir (see CacheDirFor):
// that dir also holds downloaded HTTP sources, which don't need downloading
// again when ingest output changes.
//
// Version history:
//
//   - v1 (unversioned names "cache.sqlite.db" and "checksums.txt").
//   - v2: UUID columns detected as kind.UUID, with values lowercased, and
//     stored in columns declared "UUID TEXT COLLATE NOCASE" (#1483). Also
//     columns widened for a value after the sample, and the other ingest
//     fixes of #1481, which merged before v2 was released.
//   - v3 widens columns before inserting the first value that doesn't fit,
//     preserving numeric-looking text such as "0002" (#1486). Also the
//     header row detection changes of PRs #1779 and #2081 (issues #1760
//     and #2078), and the TSV delimiter fix of PR #2104 (a null
//     driver.csv.delim reads as tab, not comma), which merged before v3
//     was released.
//   - v4 stores numbers that would lose digits as text (#1517).
//   - v5 fixes the ingest of JSON and JSONL objects (#2296): values no longer
//     go to the wrong columns when field names join to the same text (such as
//     "ab" and "c", or "a" and "bc"), null isn't replaced with a generated
//     number in a column named "", and there's no cached database without a
//     table for a file of empty objects. Also the detection of a header row
//     when every column is text (#2458), and reading the value of an XLSX
//     number or date cell instead of the text that Excel displays (PR #2316),
//     which merged before v5 was released.
//   - v6 stores booleans as 1 and 0, not as text such as "true" (#2552). That
//     changes CSV, TSV and XLSX, and strings such as "yes" in JSON, JSONA and
//     JSONL.
//   - v7 keeps the fractional seconds of a time, such as "13:14:15.5". For a
//     time cell in XLSX, that's milliseconds, where v6 rounded to seconds.
const (
	cacheDBName        = "cache.v7.sqlite.db"
	cacheChecksumsName = "checksums.v7.txt"
)

// CacheDBPath returns the path of the cache DB in cacheDir, a dir returned
// by CacheDirFor.
func CacheDBPath(cacheDir string) string {
	return filepath.Join(cacheDir, cacheDBName)
}

// CachePaths returns the paths to the cache files for src.
// There is no guarantee that these files exist, or are accessible.
// It's just the paths.
func (fs *Files) CachePaths(src *source.Source) (srcCacheDir, cacheDB, checksums string, err error) {
	if srcCacheDir, err = fs.CacheDirFor(src); err != nil {
		return "", "", "", err
	}

	checksums = filepath.Join(srcCacheDir, cacheChecksumsName)
	cacheDB = filepath.Join(srcCacheDir, cacheDBName)
	return srcCacheDir, cacheDB, checksums, nil
}

// sourceHash generates a hash for src. The hash is based on the
// member fields of src, with special handling for src.Options.
// Only the opts that affect data ingestion (options.TagIngestMutate)
// are incorporated in the hash. The generated hash is used to
// determine the cache dir for src. Thus, if a source is mutated
// (e.g. the remote http location changes), a new cache dir results.
func (fs *Files) sourceHash(src *source.Source) string {
	if src == nil {
		return ""
	}

	buf := bytes.Buffer{}
	buf.WriteString(src.Handle)
	buf.WriteString(string(src.Type()))
	buf.WriteString(src.Location.Reveal())
	buf.WriteString(src.Catalog)
	buf.WriteString(src.Schema)

	mUsedKeys := make(map[string]any)
	if src.Options != nil {
		keys := src.Options.Keys()
		for _, k := range keys {
			opt := fs.optRegistry.Get(k)
			switch {
			case opt == nil,
				!opt.IsSet(src.Options),
				!opt.HasTag(options.TagIngestMutate):
				continue
			default:
			}

			buf.WriteString(k)
			v := src.Options[k]
			fmt.Fprintf(&buf, "%v", v)
			mUsedKeys[k] = v
		}
	}

	sum := checksum.Sum(buf.Bytes())
	return sum
}

// cacheLockName is the name of the lock file in a cache dir. See
// CacheLockAcquireDir and cacheClearer.clearDir.
const cacheLockName = "pid.lock"

// downloadDirName is the name of the dir, in a source's cache dir, that
// holds the source's downloads. It has its own cache lock: see
// DownloadLockAcquire.
const downloadDirName = "download"

// privateDirName is the name of the dir, in the cache dir, that holds the
// dirs returned by PrivateCacheDir.
const privateDirName = "private"

// PrivateCacheDir returns a new, unique dir for an ingest whose cache DB no
// other ingest may use: one of stdin, or with the ingest cache disabled. The
// dir is below the cache dir, so that clearing the cache takes its lock (see
// CacheLockAcquireDir), but not below the dirs of the cache's sources. It is
// not guaranteed that the returned dir exists.
func (fs *Files) PrivateCacheDir() string {
	return filepath.Join(fs.cacheDir, privateDirName, stringz.UniqN(32))
}

// CacheLockAcquire acquires the cache lock for src. The caller must invoke
// the returned unlock func.
//
// For stdin, use CacheLockAcquireDir instead: see CacheDirFor.
func (fs *Files) CacheLockAcquire(ctx context.Context, src *source.Source) (unlock func(), err error) {
	cacheDir, err := fs.CacheDirFor(src)
	if err != nil {
		return nil, errz.Wrapf(err, "cache lock for %s", src.Handle)
	}

	return fs.CacheLockAcquireDir(ctx, cacheDir, src.Handle)
}

// CacheLockAcquireDir acquires the cache lock for cacheDir, a dir returned by
// CacheDirFor or PrivateCacheDir, exclusive, honoring [OptCacheLockTimeout].
// The exclusive lock is needed to write or clear the cache DB in cacheDir.
// Arg label, typically the source handle, is used for the progress waiter
// and error messages. The caller must invoke the returned unlock func.
//
// The lock is a process-level lock (see package lockfile), so it doesn't
// exclude other goroutines of this process, except that it can't be
// acquired while this process holds it only shared (see
// CacheRLockAcquireDir).
func (fs *Files) CacheLockAcquireDir(ctx context.Context, cacheDir, label string) (unlock func(), err error) {
	return cacheDirLockAcquire(ctx, cacheDir, label, false)
}

// CacheRLockAcquireDir is like CacheLockAcquireDir, but acquires the lock
// shared, which is enough to read the cache DB in cacheDir: it keeps
// another process from writing or clearing the cache DB, but not from
// reading it. If this process holds the lock exclusive, the lock is
// downgraded to shared once the exclusive hold is released.
func (fs *Files) CacheRLockAcquireDir(ctx context.Context, cacheDir, label string) (unlock func(), err error) {
	return cacheDirLockAcquire(ctx, cacheDir, label, true)
}

// CacheLockAcquireIngest acquires the cache lock of cacheDir, a dir returned
// by CacheDirFor, for an ingest into it, honoring [OptCacheLockTimeout]. Arg
// label, typically the source handle, is used for the progress waiter and
// error messages.
//
// The ingest needs the lock exclusive to write the cache DB, but it needs
// only to read the cache DB if it's valid. So while another process holds
// the lock, CacheLockAcquireIngest takes the lock shared whenever it can,
// and calls valid with the shared lock held, to check the cache DB. If valid
// reports true, CacheLockAcquireIngest returns with the lock held shared,
// and excl false. That way, an ingest that waits for another process to
// ingest the source goes on to read that process's cache DB alongside it,
// rather than wait for it to finish reading too. Otherwise,
// CacheLockAcquireIngest returns with the lock held exclusive, and excl
// true, and the caller must check the cache DB again before ingesting.
//
// If readFirst is true, each attempt tries the lock shared first, and then
// exclusive; otherwise exclusive first, and then shared. The caller must
// invoke the returned unlock func, which releases the lock in the mode it's
// held. When the lock is held exclusive, and this process also holds it
// shared, unlock downgrades the lock to shared, and returns an error if that
// fails: see lockfile.Lockfile.Unlock.
func (fs *Files) CacheLockAcquireIngest(ctx context.Context, cacheDir, label string, readFirst bool,
	valid func() (bool, error),
) (unlock func() error, excl bool, err error) {
	lock, err := lockfile.New(filepath.Join(cacheDir, cacheLockName))
	if err != nil {
		return nil, false, errz.Wrapf(err, "cache lock for %s", label)
	}

	timeout := OptCacheLockTimeout.Get(options.FromContext(ctx))
	log := lg.FromContext(ctx).With(lga.Timeout, timeout, lga.Lock, lock)
	log.Debug("Acquiring cache lock for ingest")

	bar := progress.FromContext(ctx).NewTimeoutWaiter(label+": acquire lock", time.Now().Add(timeout))
	defer bar.Stop()

	// tryRead takes the lock shared, if no other process holds it
	// exclusive, and keeps it if valid reports true.
	tryRead := func() (ok bool, err error) {
		if err = lock.RLock(ctx, 0); err != nil {
			if errors.Is(err, lockfile.ErrBusy) {
				return false, nil
			}
			return false, err
		}
		if ok, err = valid(); err != nil || !ok {
			if errUnlock := lock.RUnlock(); errUnlock != nil {
				log.Warn("Failed to release cache lock", lga.Err, errUnlock)
			}
			return false, err
		}
		return true, nil
	}

	// attempt makes one attempt to acquire the lock. It returns the error
	// of the exclusive attempt if the lock is busy, so that the error for a
	// timeout reports why the lock couldn't be acquired exclusive.
	attempt := func() error {
		if readFirst {
			if ok, errRead := tryRead(); errRead != nil || ok {
				return errRead
			}
		}
		errLock := lock.Lock(ctx, 0)
		if errLock == nil {
			excl = true
			return nil
		}
		if readFirst || !errors.Is(errLock, lockfile.ErrBusy) {
			return errLock
		}
		if ok, errRead := tryRead(); errRead != nil || ok {
			return errRead
		}
		return errLock
	}

	if timeout == 0 {
		err = attempt()
	} else {
		err = retry.Do(ctx, timeout, attempt, func(err error) bool { return errors.Is(err, lockfile.ErrBusy) })
	}
	if err != nil {
		return nil, false, errz.Wrap(err, label+": acquire cache lock")
	}

	unlockFn := lock.RUnlock
	if excl {
		unlockFn = lock.Unlock
	}
	return func() error {
		return errz.Wrap(unlockFn(), label+": release cache lock")
	}, excl, nil
}

// cacheDirLockAcquire acquires the cache lock for dir, shared or exclusive,
// honoring [OptCacheLockTimeout].
func cacheDirLockAcquire(ctx context.Context, dir, label string, shared bool) (unlock func(), err error) {
	lock, err := lockfile.New(filepath.Join(dir, cacheLockName))
	if err != nil {
		return nil, errz.Wrapf(err, "cache lock for %s", label)
	}

	return lockAcquireTimeout(ctx, lock, label, OptCacheLockTimeout.Get(options.FromContext(ctx)), shared)
}

// lockAcquireTimeout acquires lock, shared or exclusive, waiting up to
// lockTimeout, and displaying a progress waiter labeled with label. The
// caller must invoke the returned unlock func.
func lockAcquireTimeout(ctx context.Context, lock lockfile.Lockfile, label string,
	lockTimeout time.Duration, shared bool,
) (unlock func(), err error) {
	log := lg.FromContext(ctx).With(lga.Timeout, lockTimeout, lga.Lock, lock, "shared", shared)
	log.Debug("Acquiring cache lock")

	bar := progress.FromContext(ctx).NewTimeoutWaiter(
		label+": acquire lock",
		time.Now().Add(lockTimeout),
	)

	lockFn, unlockFn := lock.Lock, lock.Unlock
	if shared {
		lockFn, unlockFn = lock.RLock, lock.RUnlock
	}

	err = lockFn(ctx, lockTimeout)
	bar.Stop()
	if err != nil {
		return nil, errz.Wrap(err, label+": acquire cache lock")
	}

	return func() {
		if err := unlockFn(); err != nil {
			log.Warn("Failed to release cache lock", lga.Err, err)
		}
	}, nil
}

// CacheClearAll clears the entire cache dir. The cache lock of each dir in
// the cache is acquired before that dir is cleared, so an ingest, a read of
// a cache DB, or a download in another sq process is not disrupted: the
// clear waits for it, up to [OptCacheLockTimeout] for the clear as a whole.
// A dir whose lock can't be acquired in time is left as it is, the rest of
// the cache is still cleared, and an error is returned. The lock is a
// process-level lock, so it does not keep out an ingest in this process.
// Note that this operation is distinct from Files.doCacheSweep.
func (fs *Files) CacheClearAll(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return errz.Err(cause)
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()

	// The context may have been canceled while waiting for fs.mu.
	if cause := context.Cause(ctx); cause != nil {
		return errz.Err(cause)
	}

	return fs.doCacheClearAll(ctx)
}

// CacheClearDir clears the ingest cache in cacheDir, a dir returned by
// CacheDirFor or PrivateCacheDir. If clearDownloads is true, the download dir
// is also cleared, under its own lock. Arg handle is used for logging and
// error messages. It is used by ingest, which holds cacheDir's lock
// exclusive (see CacheLockAcquireDir). An error is returned if cacheDir is
// not a dir below the cache dir.
func (fs *Files) CacheClearDir(ctx context.Context, cacheDir, handle string, clearDownloads bool) error {
	// filepath.Rel returns "." for the cache dir itself. The check for ""
	// is defensive: Rel isn't expected to return it with a nil error.
	rel, err := filepath.Rel(fs.cacheDir, cacheDir)
	if err != nil || rel == "" || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errz.Errorf("%s: clear cache: not a dir below the cache dir: %s", handle, cacheDir)
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()

	if !ioz.DirExists(cacheDir) {
		return nil
	}

	if err = fs.clearCacheDirContents(ctx, cacheDir, clearDownloads, handle); err != nil {
		return err
	}

	lg.FromContext(ctx).
		With("clear_downloads", clearDownloads, lga.Handle, handle, lga.Dir, cacheDir).
		Info("Cleared source cache")
	return nil
}

// CacheClearSourceAll clears the ingest cache for src by removing every
// cache dir belonging to src.Handle, regardless of location hash. The
// per-source cache dir leaf (see CacheDirFor) is keyed on a hash that
// incorporates src.Location: for a location containing ${scheme:path}
// placeholders that's the resolved location, whose hash cannot be
// recomputed if the secret has rotated or become unavailable. Removing
// every leaf under the handle's dir catches them all, including leaves
// orphaned by changed options, catalog, or schema, and requires no
// secret resolution. Downloads are cleared too.
//
// Each leaf's cache lock is acquired before that leaf is cleared, and the
// lock of its download dir before that is cleared (see
// cacheClearer.clearDir), so an ingest, a read of the cache DB, or a
// download in another sq process is not disrupted: the clear waits for it,
// up to [OptCacheLockTimeout] for the clear as a whole. A dir whose lock
// can't be acquired in time is left as it is, the rest is still cleared,
// and an error is returned.
//
// collHandles is the set of all handles in the active collection. It is
// needed because a handle may coincide with a group prefix of another
// handle (e.g. @prod and @prod/db/x), in which case the nested source's
// cache dirs live below this handle's dir and must be left untouched.
// Collection.Add and the sq mv paths now reject creating such nesting,
// but it can exist in configs created before that validation, or
// hand-edited YAML, which is never re-validated for nesting.
func (fs *Files) CacheClearSourceAll(ctx context.Context, src *source.Source, collHandles []string) error {
	if cause := context.Cause(ctx); cause != nil {
		return errz.Err(cause)
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()

	// The context may have been canceled while waiting for fs.mu.
	if cause := context.Cause(ctx); cause != nil {
		return errz.Err(cause)
	}

	log := lg.FromContext(ctx)

	handle := src.Handle
	if err := source.ValidHandle(handle); err != nil {
		return errz.Wrapf(err, "clear cache: invalid handle: %s", handle)
	}

	handleDir := fs.sourceHandleDir(handle)
	if !ioz.DirExists(handleDir) {
		return nil
	}

	// Child dirs of handleDir are location-hash leaves, except where
	// another source's handle nests under this handle: its first path
	// segment below this handle names a child dir that must survive.
	nested := map[string]bool{}
	prefix := strings.TrimPrefix(handle, "@") + "/"
	for _, h := range collHandles {
		if hp := strings.TrimPrefix(h, "@"); strings.HasPrefix(hp, prefix) {
			nested[strings.SplitN(strings.TrimPrefix(hp, prefix), "/", 2)[0]] = true
		}
	}

	entries, err := os.ReadDir(handleDir)
	if err != nil {
		return errz.Wrapf(err, "%s: clear cache", handle)
	}

	c := &cacheClearer{
		cacheDir: fs.cacheDir,
		deadline: time.Now().Add(OptCacheLockTimeout.Get(options.FromContext(ctx))),
	}
	var errs error
	for _, entry := range entries {
		if !entry.IsDir() || nested[entry.Name()] {
			continue
		}

		if cause := context.Cause(ctx); cause != nil {
			// The error from the previous leaf may already report the
			// cause: don't report it again.
			if !errors.Is(errs, cause) {
				errs = errz.Append(errs, errz.Err(cause))
			}
			return errs
		}

		// Clear the leaf under its cache lock, and its download dir under
		// that dir's lock: see cacheClearer.clearDir. An ingest, a reader
		// of the cache DB, or a download in another process holds one of
		// those locks, and mustn't have the cache yanked out from under it.
		leafDir := filepath.Join(handleDir, entry.Name())
		if err = c.clearDir(ctx, leafDir); err != nil {
			errs = errz.Append(errs, err)
			continue
		}

		// The leaf is now empty: its contents are cleared and unlock
		// removed pid.lock. Remove the dir itself, non-recursively: if a
		// concurrent process re-acquired the lock in the interim, the
		// dir is non-empty and Remove fails, which is fine, as the
		// leaf's cache contents are already gone.
		_ = os.Remove(leafDir)
	}

	// Best-effort: prune handleDir if now empty. Failure is fine, and so is
	// an empty group dir above it: doCacheSweep prunes empty dirs eventually.
	_ = os.Remove(handleDir)

	if errs != nil {
		return errs
	}

	log.With(lga.Src, src, lga.Dir, handleDir).Info("Cleared source cache")
	return nil
}

// clearCacheDirContents removes the contents of the cache dir, whose lock
// the caller holds, always preserving pid.lock, and preserving the download
// dir if clearDownloads is false. The download dir is cleared under its own
// lock, which a download in progress holds (see cacheClearer.clearDir). Arg
// handle is used for error messages only.
func (fs *Files) clearCacheDirContents(ctx context.Context, cacheDir string, clearDownloads bool,
	handle string,
) error {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return errz.Wrapf(err, "%s: clear cache", handle)
	}

	for _, entry := range entries {
		fp := filepath.Join(cacheDir, entry.Name())
		switch entry.Name() {
		case cacheLockName:
			continue
		case downloadDirName:
			if !clearDownloads {
				continue
			}
			if entry.IsDir() {
				c := &cacheClearer{
					cacheDir: fs.cacheDir,
					deadline: time.Now().Add(OptCacheLockTimeout.Get(options.FromContext(ctx))),
				}
				if err = c.clearDir(ctx, fp); err != nil {
					return err
				}
				_ = os.Remove(fp)
				continue
			}
		default:
		}

		if err = os.RemoveAll(fp); err != nil {
			return errz.Wrapf(err, "%s: clear cache", handle)
		}
	}
	return nil
}

// relocateDirPrefix is the name prefix of the temporary dir that older sq
// versions moved the cache dir to before deleting it. Such a
// dir is left behind if its deletion failed (e.g. a file was still open).
// doCacheClearAll still removes these leftovers. The prefix is sq-specific
// because the dirs sit in the shared user-cache root, where sq must only
// remove dirs that it created itself.
const relocateDirPrefix = "sq_dead_cache_"

// doCacheClearAll clears the contents of the cache dir, leaving the cache dir
// itself in place. Every dir in the cache is cleared under its own cache lock
// (see cacheClearer.clearDir). See CacheClearAll.
func (fs *Files) doCacheClearAll(ctx context.Context) error {
	log := lg.FromContext(ctx).With(lga.Dir, fs.cacheDir)
	log.Debug("Clearing cache dir")

	removeStrayRelocatedDirs(log, filepath.Dir(fs.cacheDir))

	if !ioz.DirExists(fs.cacheDir) {
		log.Debug("Cache dir does not exist")
		return nil
	}

	c := &cacheClearer{
		cacheDir: fs.cacheDir,
		deadline: time.Now().Add(OptCacheLockTimeout.Get(options.FromContext(ctx))),
	}
	if err := c.clearDir(ctx, fs.cacheDir); err != nil {
		return err
	}

	log.Info("Cleared cache dir")
	return nil
}

// removeStrayRelocatedDirs makes a best-effort attempt to remove the dirs in
// parent, the cache dir's parent, that older sq versions left behind (see
// relocateDirPrefix). They are siblings of the cache dir, so doCacheSweep
// doesn't reach them.
//
// The dirs are matched by name prefix via os.ReadDir rather than
// filepath.Glob: filepath.Glob would misinterpret glob metacharacters in
// parent (e.g. '[' in a home dir name) and could match non-directories.
func removeStrayRelocatedDirs(log *slog.Logger, parent string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), relocateDirPrefix) {
			continue
		}
		stray := filepath.Join(parent, entry.Name())
		if err = os.RemoveAll(stray); err != nil {
			log.Warn("Could not remove stray relocated cache dir", lga.Path, stray, lga.Err, err)
		}
	}
}

// cacheClearer clears the cache dir for doCacheClearAll.
type cacheClearer struct {
	// deadline is when the clear stops waiting for cache locks. A lock
	// that is still busy after deadline fails at once.
	deadline time.Time

	// cacheDir is the cache dir being cleared.
	cacheDir string
}

// clearDir removes the contents of dir, which is the cache dir or a dir
// below it, while holding dir's cache lock (dir/pid.lock). Each subdir is
// cleared the same way, under its own lock, and then removed.
//
// An ingest into the ingest cache holds the lock of its source's cache dir
// (see CacheDirFor) exclusive for the whole ingest, and then shared for as
// long as the cache DB is open. An ingest with the ingest cache disabled
// holds the lock of its private cache dir (see PrivateCacheDir) until its
// cache DB is closed, and, while it ingests a remote source, the lock of
// the source's cache dir, shared. A download holds the lock of the download
// dir in the source's cache dir until the download completes. So taking the
// lock of every dir before deleting anything in it means that no cache DB
// or download is deleted while it's in use, without having to tell a
// source's cache dir apart from the dirs above or below it. The locks of
// dir's ancestors stay held while dir is cleared.
//
// Nothing is removed with os.RemoveAll: that would also unlink a lock file
// held by another process, letting a third process create and lock a new
// lock file at the same path. Dirs are removed with os.Remove, which fails,
// harmlessly, if an ingest has since created a cache dir in the dir. The lock
// file itself is removed when the lock is released (best-effort on Windows).
//
// A dir whose lock can't be acquired, or whose contents can't all be
// removed, is left in place, and clearDir carries on with the rest. The
// errors are returned together.
func (c *cacheClearer) clearDir(ctx context.Context, dir string) error {
	label := "cache"
	if rel, err := filepath.Rel(c.cacheDir, dir); err == nil && rel != "." {
		label = filepath.ToSlash(rel)
	}

	lock, err := lockfile.New(filepath.Join(dir, cacheLockName))
	if err != nil {
		return errz.Wrapf(err, "%s: clear cache", label)
	}

	unlock, err := lockAcquireTimeout(ctx, lock, label, max(time.Until(c.deadline), 0), false)
	if err != nil {
		return err
	}
	defer unlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return errz.Wrapf(err, "%s: clear cache", label)
	}

	var errs error
	for _, entry := range entries {
		if cause := context.Cause(ctx); cause != nil {
			// The error from a subdir may already report the cause: an
			// ancestor must not report it again.
			if !errors.Is(errs, cause) {
				errs = errz.Append(errs, errz.Err(cause))
			}
			return errs
		}

		fp := filepath.Join(dir, entry.Name())
		switch {
		case entry.Name() == cacheLockName:
			continue
		case entry.IsDir():
			// entry.IsDir is false for a symlink, so a symlink is never
			// followed: it is removed like a file, below.
			if err = c.clearDir(ctx, fp); err != nil {
				errs = errz.Append(errs, err)
				continue
			}
			_ = os.Remove(fp)
		default:
			if err = os.Remove(fp); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = errz.Append(errs, errz.Wrapf(err, "%s: clear cache", label))
			}
		}
	}

	return errs
}

// defaultSweepTimeout is the time budget of doCacheSweep, which runs as sq
// exits: the sweep is best-effort, and mustn't hold up the exit. Taking the
// config lock counts against the budget: if that fails because the budget
// runs out, the sweep is skipped.
const defaultSweepTimeout = 500 * time.Millisecond

// doCacheSweep sweeps the cache dir, making a best-effort attempt
// to remove any empty directories. Note that this operation is
// distinct from Files.CacheClearAll. Its context has a deadline of
// fs.sweepTimeout, which bounds the work that checks the context.
//
// REVISIT: This doesn't really do as much as desired. It should
// also be able to detect orphaned src cache dirs and delete those.
func (fs *Files) doCacheSweep() {
	log := fs.log.With(lga.Dir, fs.cacheDir)

	// Until sq first writes to the cache, the cache dir doesn't exist, and
	// there's nothing to sweep. Any other problem with the dir is left to the
	// sweep, which logs it. See #2136.
	if _, err := os.Stat(fs.cacheDir); errors.Is(err, os.ErrNotExist) {
		log.Debug("Sweep cache dir: skipped, dir doesn't exist")
		return
	}

	// The ctx carries fs's logger, so that a lock failure logs its details,
	// such as the attempts made (see #2126). It's fs.log rather than log, as
	// the cache dir isn't the dir of the config lock.
	ctx, cancelFn := context.WithTimeout(lg.NewContext(context.Background(), fs.log), fs.sweepTimeout)
	defer cancelFn()

	if unlock, err := fs.cfgLockFn(ctx); err != nil {
		log.Warn("Sweep cache dir: failed to acquire config lock", lga.Err, err)
		return
	} else {
		defer unlock()
	}

	fs.sweepPrivateDirs(ctx)

	count, err := ioz.PruneEmptyDirTree(ctx, fs.cacheDir)
	if err != nil {
		log.Warn("Problem sweeping cache dir", lga.Err, err, "deleted_dirs", count)
		return
	}

	log.Info("Swept cache dir", "deleted_dirs", count)
}

// privateDirMinSweepAge is how old a private cache dir must be for
// sweepPrivateDirs to remove it.
const privateDirMinSweepAge = time.Minute

// sweepPrivateDirs removes the private cache dirs (see PrivateCacheDir) whose
// cache lock no process holds. An ingest holds its private dir's lock until
// it removes the dir, so such a dir was left behind by a process that was
// killed, or crashed, during or after its ingest. A dir whose lock is held,
// by another process or by this one, is left alone. So is a dir modified in
// the last privateDirMinSweepAge: an ingest creates its private dir before it
// locks it, and in between, the sweep could take the lock. In this process,
// as the lock is re-entrant, the ingest would then go on to share the
// sweep's hold, and have its cache DB deleted.
func (fs *Files) sweepPrivateDirs(ctx context.Context) {
	log := fs.log.With(lga.Dir, fs.cacheDir)
	parent := filepath.Join(fs.cacheDir, privateDirName)
	entries, err := os.ReadDir(parent)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn("Sweep private cache dirs", lga.Err, err)
		}
		return
	}

	// A deadline of now means that a dir whose lock is busy is skipped at
	// once.
	c := &cacheClearer{deadline: time.Now(), cacheDir: fs.cacheDir}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if info, errInfo := entry.Info(); errInfo != nil || time.Since(info.ModTime()) < privateDirMinSweepAge {
			continue
		}
		dir := filepath.Join(parent, entry.Name())
		lock, err := lockfile.New(filepath.Join(dir, cacheLockName))
		if err != nil || lock.HeldByProcess() {
			continue
		}
		if err = c.clearDir(ctx, dir); err != nil {
			log.Debug("Sweep private cache dir: skipped", lga.Path, dir, lga.Err, err)
			continue
		}
		_ = os.Remove(dir)
		log.Info("Swept private cache dir", lga.Path, dir)
	}
}

// DefaultCacheDir returns the sq cache dir. This is generally
// in USER_CACHE_DIR/*/sq, but could also be in TEMP_DIR/*/sq/cache
// or similar. It is not guaranteed that the returned dir exists
// or is accessible.
func DefaultCacheDir() (dir string) {
	var err error
	if dir, err = os.UserCacheDir(); err != nil {
		// Some systems may not have a user cache dir, so we fall back
		// to the system temp dir.
		dir = filepath.Join(DefaultTempDir(), "cache")
		return dir
	}

	dir = filepath.Join(dir, "sq")
	return dir
}

// DefaultTempDir returns the default sq temp dir, which is the current
// user's own: see [usertemp.Dir]. It is not guaranteed that the returned
// dir exists or is accessible: see MakeDefaultTempDir.
func DefaultTempDir() (dir string) {
	return usertemp.Dir()
}

// MakeDefaultTempDir creates the dir that DefaultTempDir returns, if it
// doesn't exist, and returns its path. It returns an error if the dir
// belongs to another user.
func MakeDefaultTempDir() (dir string, err error) {
	return usertemp.Make()
}
