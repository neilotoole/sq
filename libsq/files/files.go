// Package files contains functionality for dealing with files,
// including remote files (e.g. HTTP). The files.Files type
// is the central API for interacting with files.
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/neilotoole/streamcache"

	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/files/internal/downloader"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// Files is the centralized API for interacting with files. It provides
// a uniform mechanism for reading files, whether from local disk, stdin,
// or remote HTTP.
type Files struct {
	// fileBufs provides  file-backed buffers, as used by Files.NewBuffer.
	fileBufs *ioz.Buffers

	log         *slog.Logger
	clnup       *cleanup.Cleanup
	optRegistry *options.Registry

	// streams is a map of keys to streamcache.Stream instances: this is used
	// to cache non-regular-file streams, such as stdin, or in-progress
	// downloads. Stdin is keyed by source.StdinHandle; remote HTTP sources are
	// keyed by their download dir (see Files.downloadPaths). This streamcache
	// mechanism permits multiple readers to access the stream. For example:
	//
	//  $ cat FILE | sq .data
	//
	// In this scenario FILE is provided on os.Stdin, but sq needs
	// to read the stdin stream several times: first, to detect the type
	// of data on stdin (via Files.DetectStdinType), and then to actually
	// ingest the data.
	streams map[string]*streamcache.Stream

	// interruptRead stops a blocked read from a stream's underlying source.
	// Keyed identically to Files.streams.
	// A streamcache.Reader must not be closed concurrently with Read.
	interruptRead map[string]func()

	// sealedStreams holds the streams in Files.streams that newStreamReader
	// or sealStream has sealed. It's kept here, under Files.mu, so that
	// retireSealedStream doesn't need streamcache.Stream.Sealed, which takes
	// the stream's lock: a reader closing the stream's source holds that lock.
	sealedStreams map[*streamcache.Stream]struct{}

	// refetch holds the download dirs (see Files.downloadPaths) of remote
	// sources whose next download must check the freshness of a download on
	// disk with the server, as a new sq process does, rather than read it from
	// disk as it is: retireSealedStream retired the source's download stream,
	// and the source hasn't been downloaded since.
	refetch map[string]struct{}

	// retiredSizes holds, by download dir (see Files.downloadPaths), the size
	// of the download of a stream that retireSealedStream retired, which
	// wasn't put on disk. A grip on the ingest of that download may still be
	// open: see Files.Filesize.
	retiredSizes map[string]int64

	// downloaders is a cache map of download dirs to the downloader for
	// that dir: we only ever want to have one downloader per download.
	// See Files.downloaderFor.
	downloaders map[string]*downloader.Downloader

	// downloadedFiles is a map of download dirs (see Files.downloadPaths) to
	// filepath of already downloaded files. Consulting this map allows Files
	// to directly serve the downloaded file from disk instead of
	// using downloader.Downloader (which typically makes an HTTP
	// call to check the freshness of an already downloaded file).
	downloadedFiles map[string]string

	// downloadReads is a map of download dirs (see Files.downloadPaths) to the
	// downloads that the readers of a remote source, returned by NewReader,
	// read. The ingest cache's checksum is that of the download an ingest
	// read, which may no longer be the download on disk when the ingest
	// completes. See recordDownloadRead and WriteIngestChecksum, which
	// consumes the record.
	downloadReads map[string][]downloadRead

	// closed is closed by Close.
	closed chan struct{}

	// cfgLockFn is the lock func for sq's config.
	cfgLockFn lockfile.LockFunc

	// downloadUnlocks holds the funcs that release the download locks of
	// downloads in progress (see unlockWhenFilled). Close invokes them.
	downloadUnlocks []func()

	cacheDir string

	// tempDir is this instance's own temp dir, created by New in the temp
	// dir passed to it, and removed by Close.
	tempDir string

	// tempLock is the lock on tempDir, held until Close. It's empty if the
	// lock couldn't be taken. See newTempDir.
	tempLock lockfile.Lockfile

	// detectFns is the set of functions that can detect
	// the type of a file.
	detectFns []TypeDetectFunc

	// sweepTimeout is the time budget of the cache sweep that Close runs
	// (see doCacheSweep), defaultSweepTimeout unless a test sets it.
	sweepTimeout time.Duration

	// mu guards access to Files' internals.
	mu sync.Mutex
}

// NewBuffer returns a new [ioz.Buffer] instance which may be in-memory or
// on-disk, or both, for use as a temporary buffer for potentially large data
// that may not fit in memory. The caller MUST invoke [ioz.Buffer.Close] on the
// returned buffer when done.
func (fs *Files) NewBuffer() ioz.Buffer {
	return fs.fileBufs.NewMem2Disk()
}

// New returns a new Files instance. The caller must invoke Files.Close
// when done with the instance. An empty cacheDir is an error. A relative
// cacheDir is made absolute: the cache locks, and so clearing the cache,
// need an absolute path.
func New(ctx context.Context, optReg *options.Registry, cfgLock lockfile.LockFunc,
	tmpDir, cacheDir string,
) (*Files, error) {
	log := lg.FromContext(ctx)

	if cacheDir == "" {
		return nil, errz.New("cache dir is empty")
	}

	if !filepath.IsAbs(cacheDir) {
		abs, err := filepath.Abs(cacheDir)
		if err != nil {
			return nil, errz.Wrapf(err, "cache dir: %s", cacheDir)
		}
		cacheDir = abs
	}
	log.Debug("Creating new Files instance", "tmp_dir", tmpDir, "cache_dir", cacheDir)

	if optReg == nil {
		optReg = &options.Registry{}
	}

	// Each instance gets its own temp dir, which is removed by Close. The
	// lock file in it needs an absolute path. An empty tmpDir would be the
	// working dir, and Close would sweep it (see sweepTempDirs).
	if tmpDir == "" {
		return nil, errz.New("temp dir is empty")
	}
	if !filepath.IsAbs(tmpDir) {
		abs, err := filepath.Abs(tmpDir)
		if err != nil {
			return nil, errz.Wrapf(err, "temp dir: %s", tmpDir)
		}
		tmpDir = abs
	}
	tmpDir, tmpLock, err := newTempDir(ctx, tmpDir)
	if err != nil {
		return nil, err
	}
	log.Debug("Created Files temp dir", lga.Dir, tmpDir)

	fs := &Files{
		log:             lg.FromContext(ctx),
		optRegistry:     optReg,
		cacheDir:        cacheDir,
		tempDir:         tmpDir,
		tempLock:        tmpLock,
		cfgLockFn:       cfgLock,
		sweepTimeout:    defaultSweepTimeout,
		clnup:           cleanup.New(),
		downloaders:     map[string]*downloader.Downloader{},
		downloadedFiles: map[string]string{},
		downloadReads:   map[string][]downloadRead{},
		streams:         map[string]*streamcache.Stream{},
		interruptRead:   map[string]func(){},
		sealedStreams:   map[*streamcache.Stream]struct{}{},
		refetch:         map[string]struct{}{},
		retiredSizes:    map[string]int64{},
		closed:          make(chan struct{}),
	}

	// A limit that doesn't fit in an int means that the buffers never spill.
	spillLimit := min(tuning.OptBufSpillLimit.Get(options.FromContext(ctx)).Bytes(), math.MaxInt)
	if fs.fileBufs, err = ioz.NewBuffers(
		filepath.Join(tmpDir, fmt.Sprintf("filebuf_%d_%s", os.Getpid(), stringz.Uniq8())),
		int(spillLimit),
	); err != nil {
		lg.WarnIfFuncError(log, "Remove Files temp dir", fs.removeTempDir)
		return nil, err
	}

	return fs, nil
}

// Filesize returns the file size of src.Location. If the source is being
// ingested asynchronously, this function may block until loading completes.
// An error is returned if src is not a document/file source.
//
// If src is a remote source, it must be the source that was read, with the same
// type and options: another source with the same handle has its own download.
func (fs *Files) Filesize(ctx context.Context, src *source.Source) (size int64, err error) {
	switch src.Location.Kind() {
	case location.KindFile:
		var fi os.FileInfo
		if fi, err = os.Stat(src.Location.Reveal()); err != nil {
			return 0, errz.Err(err)
		}
		return fi.Size(), nil

	case location.KindStdin:
		fs.mu.Lock()
		stdinStream, ok := fs.streams[source.StdinHandle]
		fs.mu.Unlock()
		if !ok {
			// This is a programming error; probably should panic here.
			return 0, errz.Errorf("stdin not present in cache")
		}
		return streamTotal(ctx, stdinStream)

	case location.KindHTTP:
		dlDir, _, err := fs.downloadPaths(src)
		if err != nil {
			return 0, err
		}
		// A retired download that wasn't put on disk, whose ingest a grip
		// may still have open, is the latest until the next download of src:
		// a download on disk is an earlier one (see retireSealedStream).
		fs.mu.Lock()
		_, pending := fs.refetch[dlDir]
		retiredSize, retired := fs.retiredSizes[dlDir]
		fs.mu.Unlock()
		if pending && retired {
			return retiredSize, nil
		}

		var dlStream *streamcache.Stream
		if size, dlStream, err = fs.downloadFilesize(ctx, src); err != nil || dlStream == nil {
			return size, err
		}

		// There's a download stream of src:
		// block until the download completes.
		return streamTotal(ctx, dlStream)

	case location.KindSQL:
		// Should be impossible.
		return 0, errz.Errorf("invalid to get size of SQL source: %s", src.Handle)

	default:
		// Should be impossible.
		return 0, errz.Errorf("unknown source location type: %s", src)
	}
}

// streamTotal returns the total size of stream. The total is known only
// once the stream has been read to its end, so this waits for that, but
// not past the stream finishing: if the stream's readers all close before
// its end, as a download's only reader closing early leaves it, no reader
// is left to produce the total, and waiting for it would wait for ctx.
// The stream is sealed by then, so no new reader can be made to read the
// rest of it either. That case fails at once instead.
func streamTotal(ctx context.Context, stream *streamcache.Stream) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-ctx.Done():
		return 0, errz.Err(context.Cause(ctx))
	case <-stream.Filled():
	case <-stream.Done():
		// A stream that was read to its end is both filled and done.
		select {
		case <-stream.Filled():
		default:
			if cause := context.Cause(ctx); cause != nil {
				return 0, errz.Err(cause)
			}
			return 0, errz.New("stream finished before it was read to its end, so its size is unknown")
		}
	}

	total, err := stream.Total(ctx)
	if err != nil {
		return 0, errz.Err(err)
	}
	return int64(total), nil
}

// downloadFilesize finds the size of the download of src, a remote source.
// It returns the size of the download on disk, or else dlStream, a download
// stream of src that fs has on record, whose total is then the size. It
// consults the record first (see downloadOnRecord), and looks on disk unless
// the record has a stream.
//
// Unless this process holds src's download lock, a download in another
// process may be putting a new file in place, which takes two renames, with
// no file there in between. So if the file isn't there, downloadFilesize
// waits for such a download, by taking the download lock, and looks again.
// The lock isn't taken for the first look: that would wait for any download
// of src in another process to complete, for as long as the lock timeout,
// when the size of the download on disk is there to be had.
//
// If the file isn't there with the lock held either, no other process was
// putting it in place, but fs may be: a download that fs started after its
// record was consulted. The lock doesn't keep that out, being a
// process-level lock. So downloadFilesize consults the record again, and
// returns the stream of such a download. Only when there's none does it
// report that the file isn't there, so that report waits for fs.mu a second
// time.
//
// The caller mustn't hold fs.mu, which downloadFilesize takes only to
// consult the record. It doesn't hold fs.mu while it waits for the download
// lock, which would hold up everything else that takes fs.mu. Nor does it
// keep its hold on the download lock while it waits for fs.mu:
// maybeStartDownload takes the download lock and then waits for fs.mu.
func (fs *Files) downloadFilesize(ctx context.Context, src *source.Source) (size int64,
	dlStream *streamcache.Stream, err error,
) {
	dlFile, dlStream, err := fs.downloadOnRecord(src)
	if err != nil || dlStream != nil {
		return 0, dlStream, err
	}

	if size, err = statDownload(dlFile); !errors.Is(err, os.ErrNotExist) {
		return size, nil, err
	}

	unlock, errLock := fs.DownloadLockAcquire(ctx, src)
	if errLock != nil {
		if ctx.Err() != nil || !errors.Is(errLock, lockfile.ErrBusy) {
			// The wait failed for another reason, such as a canceled
			// context, which a size found now mustn't hide. The context
			// is checked too, because the error can be a busy lock
			// although the context is canceled: a zero lock timeout makes
			// a single attempt at the lock, without consulting the
			// context, and the context's cause may itself be a busy lock.
			return 0, nil, errLock
		}

		// The lock stayed busy. Its holder may be an ingest with the
		// ingest cache disabled, which holds it for the whole ingest,
		// and may long since have put the file in place: look once more
		// before giving up.
		if size, err = statDownload(dlFile); err == nil {
			return size, nil, nil
		}
		return 0, nil, errLock
	}
	size, err = statDownload(dlFile)
	unlock()
	if !errors.Is(err, os.ErrNotExist) {
		return size, nil, err
	}

	// The file isn't there, and no other process was putting it in place:
	// see whether fs has started a download of src in the meantime.
	if _, dlStream, _ = fs.downloadOnRecord(src); dlStream != nil {
		return 0, dlStream, nil
	}
	return 0, nil, err
}

// downloadOnRecord consults fs's record of downloads for src, a remote
// source. It returns the path of the file that fs has on record as
// downloaded. Failing that, it returns the download stream of src that fs
// has on record. Failing that, it returns the path of the file where a
// download of src in another process goes. A file whose path is returned
// isn't guaranteed to exist.
func (fs *Files) downloadOnRecord(src *source.Source) (dlFile string, dlStream *streamcache.Stream, err error) {
	dlDir, defaultDLFile, err := fs.downloadPaths(src)
	if err != nil {
		return "", nil, err
	}

	// First check if the file is already downloaded and in Files' list
	// of downloaded files. If it's not, check if there's a download stream.
	fs.mu.Lock()
	if downloadRecordHook != nil {
		downloadRecordHook()
	}
	dlFile, ok := fs.downloadedFiles[dlDir]
	if !ok {
		dlStream = fs.streams[dlDir]
	}
	fs.mu.Unlock()
	if ok || dlStream != nil {
		return dlFile, dlStream, nil
	}

	// Finally, we turn to the download on disk. When the record was read,
	// fs had neither downloaded src, nor started a download of it: this
	// process may be reading src's ingest cache, which another process
	// wrote, having checked it against that process's download (see
	// CachedBackingSourceOnDisk). The downloader can't be asked for the
	// file: it only knows of its cache once it has been asked for the
	// download.
	return defaultDLFile, nil, nil
}

// downloadRecordHook, if non-nil, is called by downloadOnRecord once it has
// taken fs.mu. Tests use it to check what is held as the record is
// consulted, to count the times that it's consulted, and to act just as
// it's consulted; it is always nil otherwise.
var downloadRecordHook func()

// statDownload looks on disk for the download that goes at dlFile, and
// returns its size.
func statDownload(dlFile string) (size int64, err error) {
	if downloadStatHook != nil {
		downloadStatHook()
	}
	return ioz.Filesize(dlFile)
}

// downloadStatHook, if non-nil, is called by statDownload before it
// looks on disk. Tests use it to check what is held at each look, and to
// count the looks; it is always nil otherwise.
var downloadStatHook func()

// AddStdin copies f to fs's cache: the stdin data in f
// is later accessible via Files.NewReader(src) where src.Handle
// is source.StdinHandle; f's type can be detected via DetectStdinType.
//
// If ctx is canceled, f is closed, so that a read waiting for input returns
// the cancellation error. Thus ctx must last as long as stdin is needed.
// Where closing f can't interrupt a read, such as for a named FIFO on macOS
// (see prepareStdin), the read still waits for input or EOF.
func (fs *Files) AddStdin(ctx context.Context, f *os.File) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	if _, ok := fs.streams[source.StdinHandle]; ok {
		return errz.Errorf("%s already added to reader cache", source.StdinHandle)
	}

	in, closeIn, err := prepareStdin(f)
	if err != nil {
		return err
	}
	// The stream, a failed ingest and a canceled ctx can each close the pipe.
	r := &stdinReader{ctx: ctx, in: in, close: sync.OnceValue(closeIn)}
	fs.streams[source.StdinHandle] = streamcache.New(r)
	log := lg.FromContext(ctx).With(lga.Handle, source.StdinHandle, lga.File, f.Name())
	interrupt := func() { lg.WarnIfCloseError(log, lgm.CloseFileReader, r) }
	fs.interruptRead[source.StdinHandle] = interrupt
	// The stream checks for cancellation only before it reads from the pipe.
	// A read that is already waiting for input returns only if the pipe is
	// closed. Do that here, rather than in each ingest, so that it also covers
	// type detection and the rows read before an ingest's writer starts.
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		interrupt()
	})
	fs.clnup.Add(func() {
		if !stop() {
			<-done
		}
	})
	log.Debug("Added stdin to reader cache")
	return nil
}

// stdinReader reads in, and closes it via close. If in was closed because ctx
// was canceled, Read returns the cancellation error. It returns other errors,
// including io.EOF, as they are.
type stdinReader struct {
	ctx   context.Context
	in    io.Reader
	close func() error
}

func (r *stdinReader) Read(p []byte) (int, error) {
	n, err := r.in.Read(p)
	if errors.Is(err, os.ErrClosed) && r.ctx.Err() != nil {
		return n, errz.Err(context.Cause(r.ctx))
	}
	return n, err
}

func (r *stdinReader) Close() error { return errz.Err(r.close()) }

// filepath returns the file path of src.Location. An error is returned
// if the source's driver type is not a document type (e.g. it is a
// SQL driver). If src is a remote (http) location, the returned filepath
// is that of the cached download file. It's not guaranteed that that
// file exists.
func (fs *Files) filepath(src *source.Source) (string, error) {
	switch src.Location.Kind() {
	case location.KindFile:
		return src.Location.Reveal(), nil
	case location.KindHTTP:
		_, dlFile, err := fs.downloadPaths(src)
		if err != nil {
			return "", err
		}
		return dlFile, nil
	case location.KindSQL:
		return "", errz.Errorf("cannot get filepath of SQL source: %s", src.Handle)
	case location.KindStdin:
		return "", errz.Errorf("cannot get filepath of stdin source: %s", src.Handle)
	default:
		return "", errz.Errorf("unknown source location type for %s: %s", src.Handle, src.Location.Display())
	}
}

// NewReader returns a new io.ReadCloser for src.Location. Arg ingesting is
// a performance hint that indicates that the reader is being used to ingest
// data (as opposed to, say, sampling the data for type detection). For a
// stream, such as stdin, or a download in progress, ingesting=true seals the
// stream. For stdin, it's an error to invoke NewReader again after that. For
// a remote source, NewReader can be invoked again once the readers of the
// sealed stream are closed, or it has been read to the end: the download is
// then resolved afresh (see retireSealedStream). Until then, NewReader
// returns an error.
//
// If src.Handle is StdinHandle, AddStdin must first have been invoked.
//
// The caller must close the reader.
func (fs *Files) NewReader(ctx context.Context, src *source.Source, ingesting bool) (io.ReadCloser, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	return fs.newReader(ctx, src, ingesting)
}

type streamReader struct {
	io.ReadCloser
	interrupt func()
}

func (fs *Files) newStreamReader(ctx context.Context, key, handle string, final bool) *streamReader {
	stream := fs.streams[key]
	r := stream.NewReader(ctx)
	if final {
		lg.FromContext(ctx).Debug("Sealing source stream", lga.Handle, handle)
		stream.Seal()
		fs.sealedStreams[stream] = struct{}{}
	}
	return &streamReader{ReadCloser: r, interrupt: fs.interruptRead[key]}
}

// IngestReaderCleanup returns a function that interrupts a blocked read and
// one that closes r after reading stops. For a stream, interrupt the pipe or
// HTTP request directly. Closing a cache reader can leave the source open.
// For other readers, interrupt by closing r exactly once.
func IngestReaderCleanup(ctx context.Context, r io.ReadCloser) (interrupt, closeReader func()) {
	closeReader = sync.OnceFunc(func() {
		lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseFileReader, r)
	})
	if sr, ok := r.(*streamReader); ok {
		return sr.interrupt, closeReader
	}
	return closeReader, closeReader
}

// newReader returns a new io.ReadCloser for src.Location. If finalRdr is
// true, and src is using a streamcache.Stream, that cache is sealed after
// the reader is created. See NewReader for when newReader can be called
// again for src.
func (fs *Files) newReader(ctx context.Context, src *source.Source, finalRdr bool) (io.ReadCloser, error) {
	log := lg.FromContext(ctx).With(lga.Src, src)
	lg.Depth(log, slog.LevelDebug, 2, "Invoked Files.NewReader", "final_reader", finalRdr)

	switch src.Location.Kind() {
	case location.KindUnknown:
		return nil, errz.Errorf("unknown source location type: %s", src.Location.Display())
	case location.KindSQL:
		return nil, errz.Errorf("invalid to read SQL source: %s", src.Location.Display())
	case location.KindFile:
		return errz.Return(os.Open(src.Location.Reveal()))
	case location.KindStdin:
		if _, ok := fs.streams[source.StdinHandle]; !ok {
			// This is a programming error: AddStdin should have been invoked first.
			// Probably should panic here.
			return nil, errz.New("@stdin not cached: has AddStdin been invoked yet?")
		}
		return fs.newStreamReader(ctx, source.StdinHandle, source.StdinHandle, finalRdr), nil
	default:
		// It's a remote file.
	}

	dlDir, _, err := fs.downloadPaths(src)
	if err != nil {
		return nil, err
	}

	// A sealed download stream can't be read again.
	if err = fs.retireSealedStream(dlDir, src.Handle); err != nil {
		return nil, err
	}

	// Is there a download in progress?
	if dlStream, ok := fs.streams[dlDir]; ok {
		fs.recordDownloadRead(dlDir, downloadRead{stream: dlStream})
		return fs.newStreamReader(ctx, dlDir, src.Handle, finalRdr), nil
	}

	// Is the file already downloaded?
	if fp, ok := fs.downloadedFiles[dlDir]; ok {
		return fs.openDownload(dlDir, fp)
	}

	// One of dlFile, dlStream, or err is guaranteed to be non-nil.
	dlFile, dlStream, err := fs.maybeStartDownload(ctx, src, false)
	switch {
	case err != nil:
		return nil, err
	case dlFile != "":
		return fs.openDownload(dlDir, dlFile)
	case dlStream != nil:
		fs.recordDownloadRead(dlDir, downloadRead{stream: dlStream})
		return fs.newStreamReader(ctx, dlDir, src.Handle, finalRdr), nil
	default:
		// Should be impossible.
		panic("Files.maybeStartDownload returned all nils")
	}
}

// downloadRead is a download of a remote source that a reader returned by
// Files.NewReader reads: either a download stream, or a file of a completed
// download, and its checksum as it was opened.
type downloadRead struct {
	// stream is the download stream read, or nil if a file was read.
	stream *streamcache.Stream

	// path is the path of the file read, if stream is nil.
	path string

	// sum is the checksum of the file read, if stream is nil.
	sum checksum.Checksum
}

// recordDownloadRead records that a reader of a remote source whose download
// dir is dlDir reads the download in read. See Files.downloadReads.
func (fs *Files) recordDownloadRead(dlDir string, read downloadRead) {
	if slices.Contains(fs.downloadReads[dlDir], read) {
		return
	}
	fs.downloadReads[dlDir] = append(fs.downloadReads[dlDir], read)
}

// EndIngest is called when an ingest of src, a remote source, ends, whether
// it succeeded or failed. It seals src's download stream, if one is
// registered, as the ingesting reader of src does (see NewReader): not every
// driver's ingest uses that reader. Then the stream is retired when src is
// next read (see retireSealedStream), and src's next ingest, in this
// process, gets the download as a new sq process does. Until then, the
// stream stays registered, such as for Files.Filesize.
func (fs *Files) EndIngest(ctx context.Context, src *source.Source) {
	if src.Location.Kind() != location.KindHTTP {
		return
	}
	dlDir, _, err := fs.downloadPaths(src)
	if err != nil {
		return
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if stream, ok := fs.streams[dlDir]; ok {
		fs.sealStream(ctx, stream)
	}
}

// sealStream seals stream, a download stream registered in Files.streams, if
// it isn't already sealed. If it has no open readers, its source is closed
// too, which ends the download. The stream is retired when its source is next
// read (see retireSealedStream).
//
// The caller must hold fs.mu.
func (fs *Files) sealStream(ctx context.Context, stream *streamcache.Stream) {
	if _, sealed := fs.sealedStreams[stream]; sealed {
		return
	}
	stream.Seal()
	fs.sealedStreams[stream] = struct{}{}
	closeDoneStreamSource(lg.FromContext(ctx), stream)
}

// closeDoneStreamSource closes the source of stream, such as a download's
// response body, if the stream is done: sealed, with all its readers closed.
// The last reader to close closes the source, but a stream sealed when it
// has no readers open, as by Files.sealStream, isn't closed by any. The
// source of a download that was read only partway then stays open, and so
// does the download's staging file in the download cache. With no readers,
// nothing reads the source, so it's safe to close; closing it again does no
// harm. A close error is logged to log.
func closeDoneStreamSource(log *slog.Logger, stream *streamcache.Stream) {
	select {
	case <-stream.Done():
	default:
		return
	}
	if c, ok := stream.Source().(io.Closer); ok {
		lg.WarnIfCloseError(log, lgm.CloseHTTPResponseBody, c)
	}
}

// ClearDownloadReads clears fs's record of the downloads that the readers of
// src, a remote source, read (see Files.downloadReads). An ingest into the
// ingest cache calls it as it starts, so that the record holds only the
// downloads that the ingest itself reads. Otherwise the reads of an earlier
// ingest of src, which failed, or didn't use the ingest cache, and so didn't
// consume the record, could keep the ingest from being cached. An ingest
// that doesn't use the ingest cache calls it once it's done, so that the
// record doesn't grow with each such ingest.
func (fs *Files) ClearDownloadReads(src *source.Source) {
	if src.Location.Kind() != location.KindHTTP {
		return
	}
	dlDir, _, err := fs.downloadPaths(src)
	if err != nil {
		return
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	delete(fs.downloadReads, dlDir)
}

// openDownload opens dlFile, the file of a completed download in dlDir,
// for reading, and records the download read. Another download can replace
// the file at dlFile at any time after it's opened, so its checksum is
// computed from the open file.
func (fs *Files) openDownload(dlDir, dlFile string) (io.ReadCloser, error) {
	f, err := os.Open(dlFile)
	if err != nil {
		return nil, errz.Err(err)
	}
	if openDownloadHook != nil {
		openDownloadHook(dlFile)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, errz.Wrap(err, "open download")
	}
	fs.recordDownloadRead(dlDir, downloadRead{path: dlFile, sum: checksum.ForFileInfo(fi)})
	return f, nil
}

// openDownloadHook, if non-nil, is called by openDownload with the path of
// the file it has just opened, before it computes the file's checksum.
// Tests use it to replace the file at that path; it is always nil otherwise.
var openDownloadHook func(dlFile string)

// Ping implements a ping mechanism for document
// sources (local or remote files).
func (fs *Files) Ping(ctx context.Context, src *source.Source) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	switch src.Location.Kind() {
	case location.KindStdin:
		// Stdin is always available.
		return nil
	case location.KindFile:
		if _, err := os.Stat(src.Location.Reveal()); err != nil {
			return errz.Wrapf(err, "ping: failed to stat file source %s: %s", src.Handle, src.Location.Display())
		}
		return nil

	case location.KindHTTP:
		// The *url.Error from NewRequestWithContext or Do holds the
		// location's query, and may quote part of it (gh1561).
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, src.Location.Reveal(), nil)
		if err != nil {
			return errz.Wrapf(httpz.RedactURLError(err), "ping: %s", src.Handle)
		}

		c := fs.httpClientFor(ctx, src)
		resp, err := c.Do(req) //nolint:bodyclose
		if err != nil {
			return errz.Wrapf(httpz.RedactURLError(err), "ping: %s", src.Handle)
		}

		// This shouldn't be necessary because the request method was HEAD,
		// so resp.Body should be nil?
		lg.WarnIfCloseError(fs.log, lgm.CloseHTTPResponseBody, resp.Body)

		if resp.StatusCode != http.StatusOK {
			return errz.Errorf("ping: %s: expected {%s} but got {%s}",
				src.Handle, httpz.StatusText(http.StatusOK), httpz.StatusText(resp.StatusCode))
		}
		return nil

	default:
		// Shouldn't happen
		return errz.Errorf("ping: %s is not a document source", src.Handle)
	}
}

// Close closes any open resources.
func (fs *Files) Close() error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	select {
	case <-fs.closed:
		// Already closed.
		return nil
	default:
	}

	var err error
	for _, stream := range fs.streams {
		select {
		case <-stream.Done():
		// Nothing to do, it's already closed.
		default:
			if c, ok := stream.Source().(io.Closer); ok {
				err = errz.Append(err, c.Close())
			}
		}
	}

	// The download streams' sources are closed, so the downloads are over:
	// release their download locks.
	for _, unlock := range fs.downloadUnlocks {
		unlock()
	}
	fs.downloadUnlocks = nil
	select {
	case <-fs.closed:
	default:
		close(fs.closed)
	}

	err = errz.Append(err, fs.fileBufs.Close())
	err = errz.Append(err, fs.clnup.Run())
	err = errz.Append(err, fs.removeTempDir())

	fs.sweepTempDirs(lg.NewContext(context.Background(), fs.log))
	fs.doCacheSweep()

	return err
}

// CreateTemp creates a new temporary file in fs's temp dir with the given
// filename pattern, as per the os.CreateTemp docs. If arg clean is
// true, the file is added to the cleanup sequence invoked by fs.Close.
// It is the callers responsibility to close the returned file.
func (fs *Files) CreateTemp(pattern string, clean bool) (*os.File, error) {
	f, err := os.CreateTemp(fs.tempDir, pattern)
	if err != nil {
		return nil, errz.Err(err)
	}

	if clean {
		fname := f.Name()
		fs.clnup.AddE(func() error {
			return errz.Err(os.Remove(fname))
		})
	}
	return f, nil
}

// NewReaderFunc returns a func that returns an io.ReadCloser. The caller
// is responsible for closing the returned io.ReadCloser.
type NewReaderFunc func(ctx context.Context) (io.ReadCloser, error)

// detectionReader reports the cancellation that interrupted the read
// instead of the error from closing the underlying pipe or download.
type detectionReader struct {
	ctx context.Context
	io.Reader
}

func (r *detectionReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && r.ctx.Err() != nil {
		return n, errz.Err(context.Cause(r.ctx))
	}
	return n, err
}

// TwoPassReader returns a reader factory for scratch databases that need
// all column kinds before the first insert. Read the first reader to EOF
// before opening the second. The caller must defer the cleanup function.
// Rewind regular files and let streamed input spill to disk.
func (fs *Files) TwoPassReader(ctx context.Context, src *source.Source) (NewReaderFunc, func(), error) {
	r, err := fs.NewReader(ctx, src, true)
	if err != nil {
		return nil, nil, err
	}
	interrupt, closeReader := IngestReaderCleanup(ctx, r)
	if f, ok := r.(*os.File); ok {
		if info, statErr := f.Stat(); statErr == nil && info.Mode().IsRegular() {
			return func(context.Context) (io.ReadCloser, error) {
				if _, err := f.Seek(0, io.SeekStart); err != nil {
					return nil, errz.Err(err)
				}
				return io.NopCloser(f), nil
			}, closeReader, nil
		}
	}
	// The first pass runs before the writer can interrupt a blocked
	// read. Stop the underlying pipe or download and wait for the
	// interrupt to finish before releasing the stream reader.
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		interrupt()
	})
	buf := fs.NewBuffer()
	closeReaders := sync.OnceFunc(func() {
		if !stop() {
			<-done
		}
		closeReader()
		lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseFileReader, buf)
	})
	next := io.TeeReader(&detectionReader{ctx: ctx, Reader: r}, buf)
	return func(context.Context) (io.ReadCloser, error) {
		cur := next
		next = buf
		return io.NopCloser(cur), nil
	}, closeReaders, nil
}
