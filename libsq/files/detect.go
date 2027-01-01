package files

import (
	"context"
	"errors"
	"io"
	"mime"
	"os"
	"strings"
	"time"

	"github.com/h2non/filetype"
	"github.com/h2non/filetype/matchers"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TypeDetectFunc interrogates a byte stream to determine
// the source driver type. A score is returned indicating
// the confidence that the driver type has been detected.
// A score <= 0 is failure, a score >= 1 is success; intermediate
// values indicate some level of confidence.
// An error is returned only if an IO problem occurred.
// The implementation gets access to the byte stream by invoking
// newRdrFn, and is responsible for closing any reader it opens.
type TypeDetectFunc func(ctx context.Context, newRdrFn NewReaderFunc) (
	detected drivertype.Type, score float32, err error)

// AddDriverDetectors adds driver type detectors. If detectors tie for the
// highest score, the first registered detector wins.
func (fs *Files) AddDriverDetectors(detectFns ...TypeDetectFunc) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.detectFns = append(fs.detectFns, detectFns...)
}

// DetectType returns the driver type of loc.
// This may result in loading files into the cache. A remote file is downloaded
// only as far as the detectors read it, and the download ends when DetectType
// returns: reading the source, or detecting its type again, can make another
// request. But if a reader of the same source, without a type, is still open,
// the download goes on until that reader closes. Until then, opening the
// source again without a type, or detecting its type again, can return an
// error.
func (fs *Files) DetectType(ctx context.Context, handle, loc string) (drivertype.Type, error) {
	// Both loc and a handle inferred from it may contain credentials.
	log := lg.FromContext(ctx).With(lga.Scheme, location.Scheme(loc))
	fields, err := location.ParseFields(loc)
	if err != nil {
		return drivertype.None, err
	}

	if fields.DriverType != drivertype.None {
		return fields.DriverType, nil
	}

	if location.IsObjectStore(loc) {
		// Of the drivers detected here, only parquet can read an object-store
		// URL (DuckDB reads it directly). The byte detectors can't read one
		// either, so the extension is the only signal: anything other than a
		// parquet extension is undetermined, rather than a driver such as csv
		// that would treat the URL as a local file path.
		if typ, ok := driverFromFileExt(fields.Ext); ok && typ == drivertype.Parquet {
			return typ, nil
		}
		return drivertype.None, errz.Errorf("unable to determine driver type: %s",
			httpz.RedactURLString(loc))
	}

	if fields.Ext != "" {
		// Check sq's own file extensions before falling through to the MIME
		// lookup, which depends on the OS MIME table.
		if typ, ok := driverFromFileExt(fields.Ext); ok {
			return typ, nil
		}

		mtype := mime.TypeByExtension(fields.Ext)
		if mtype == "" {
			log.Debug("unknown mime type", lga.Type, mtype)
		} else {
			if typ, ok := driverFromMediaType(mtype); ok {
				return typ, nil
			}
			log.Debug("unknown driver type for media type", lga.Type, mtype)
		}
	}

	// REVISIT: We really should try to be smarter here, esp with sqlite files.

	fs.mu.Lock()
	defer fs.mu.Unlock()
	// Fall back to the byte detectors
	typ, ok, err := fs.detectType(ctx, handle, loc)
	if err != nil {
		return drivertype.None, err
	}

	if !ok {
		if location.KindOf(loc) == location.KindHTTP {
			// A remote file's URL may carry credentials (gh1561).
			return drivertype.None, errz.Errorf("unable to determine driver type: %s", httpz.RedactURLString(loc))
		}
		return drivertype.None, errz.New("unable to determine driver type")
	}

	return typ, nil
}

// DetectStdinType detects the type of stdin as previously added
// by AddStdin. An error is returned if AddStdin was not
// first invoked. If the type cannot be detected, TypeNone and
// nil are returned.
func (fs *Files) DetectStdinType(ctx context.Context) (drivertype.Type, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	if _, ok := fs.streams[source.StdinHandle]; !ok {
		return drivertype.None, errz.New("must invoke Files.AddStdin before invoking DetectStdinType")
	}

	typ, ok, err := fs.detectType(ctx, source.StdinHandle, source.StdinHandle)
	if err != nil {
		return drivertype.None, err
	}

	if !ok {
		return drivertype.None, nil
	}

	return typ, nil
}

// detectType detects the type of the location text loc. If the type can't be
// detected, drivertype.None and false are returned.
func (fs *Files) detectType(ctx context.Context, handle, loc string) (typ drivertype.Type, ok bool, err error) {
	if len(fs.detectFns) == 0 {
		return drivertype.None, false, nil
	}
	// Both loc and a handle inferred from it may contain credentials.
	log := lg.FromContext(ctx).With(lga.Scheme, location.Scheme(loc))
	start := time.Now()

	var newRdrFn NewReaderFunc
	kind := location.KindOf(loc)
	switch kind {
	case location.KindHTTP:
		// Resolve the download once, before the detectors run concurrently.
		// If the first GET fails there's no stream for them to share, and
		// each would start a new download into the same directory (gh1797).
		src := &source.Source{Handle: handle, Location: location.ParseLiteral(drivertype.None, loc)}
		file, stream, dlErr := fs.maybeStartDownload(ctx, src, false)
		if dlErr != nil {
			err = errz.Wrap(dlErr, "detect")
			log.Error("Failed to detect driver type", lga.Err, err)
			return drivertype.None, false, err
		}
		if stream != nil {
			// The detectors may read only a sample. No ingest reads the rest:
			// the source with a type has its own download. So end this one,
			// rather than hold its request and download lock until Close.
			defer fs.sealStream(ctx, stream)
		}
		newRdrFn = func(ctx context.Context) (io.ReadCloser, error) {
			if stream != nil {
				return stream.NewReader(ctx), nil
			}
			return errz.Return(os.Open(file))
		}
	case location.KindFile:
		newRdrFn = func(_ context.Context) (io.ReadCloser, error) {
			f, openErr := os.Open(loc)
			omitDetectionPath(openErr, loc)
			return errz.Return(f, openErr)
		}
	default:
		newRdrFn = func(ctx context.Context) (io.ReadCloser, error) {
			src := &source.Source{Handle: handle, Location: location.ParseLiteral(drivertype.None, loc)}
			return fs.newReader(ctx, src, false)
		}
	}

	// We do the magic number first, because it's so fast.
	detected, score, err := DetectMagicNumber(ctx, newRdrFn)
	if err == nil && score >= 1.0 {
		return detected, true, nil
	}

	type result struct {
		typ   drivertype.Type
		score float32
	}

	// Each detector writes only to its own slot, so that ties can be broken
	// by detectFns order rather than by goroutine completion order.
	results := make([]result, len(fs.detectFns))

	select {
	case <-ctx.Done():
		return drivertype.None, false, ctx.Err()
	default:
	}

	g, gCtx := errgroup.WithContext(ctx)
	for i, detectFn := range fs.detectFns {
		g.Go(func() error {
			select {
			case <-gCtx.Done():
				return gCtx.Err()
			default:
			}

			gTyp, gScore, gErr := detectFn(gCtx, newRdrFn)
			if gErr != nil {
				return errz.Wrap(gErr, "detect")
			}

			if gScore > 0 {
				results[i] = result{typ: gTyp, score: gScore}
			}
			return nil
		})
	}

	// REVISIT: We shouldn't have to wait for all goroutines to complete.
	// This logic could be refactored to return as soon as a single
	// goroutine returns a score >= 1.0 (then cancelling the other detector
	// goroutines).

	if err = g.Wait(); err != nil {
		switch kind {
		case location.KindHTTP, location.KindStdin:
			// The downloader masks a remote file's URL in its errors.
			log.Error("Failed to detect driver type", lga.Err, err)
		default:
			// A detector can also get a PathError while reading the file.
			omitDetectionPath(err, loc)
			// Other details in detector errors can include unvalidated input (gh1561).
			log.Error("Failed to detect driver type")
		}
		return drivertype.None, false, err
	}

	// A detector can treat a canceled read as input that doesn't match its
	// type. Don't report that as a failure to detect the type.
	if ctx.Err() != nil {
		return drivertype.None, false, errz.Err(context.Cause(ctx))
	}

	// On a tie, the first detector in detectFns wins, because only a
	// strictly higher score replaces the current best.
	var highestScore float32
	for _, res := range results {
		if res.score > highestScore {
			highestScore = res.score
			typ = res.typ
		}
	}

	const detectScoreThreshold = 0.5
	if highestScore >= detectScoreThreshold {
		log.Debug("Type detected", lga.Type, typ, lga.Elapsed, time.Since(start))
		return typ, true, nil
	}

	log.Warn("No type detected", lga.Type, typ, lga.Elapsed, time.Since(start))
	return drivertype.None, false, nil
}

// omitDetectionPath removes the unvalidated location from an OS error.
// It may be a mistyped DSN. The filesystem operation and cause are retained.
func omitDetectionPath(err error, loc string) {
	if pathErr, ok := errz.As[*os.PathError](err); ok && pathErr.Path == loc {
		pathErr.Path = "<location>"
	}
}

var _ TypeDetectFunc = DetectMagicNumber

// typeDuckDB is the filetype.Type registered for DuckDB files.
// The matcher is also registered here at package initialization time via the
// filetype.AddMatcher call below (its return value is assigned to the blank
// identifier to avoid a gochecknoinits violation while still registering the
// matcher at startup).
var typeDuckDB = filetype.AddType("duckdb", "application/vnd.duckdb")

// Register the DuckDB magic-byte matcher with the h2non/filetype library.
// DuckDB stores the ASCII bytes "DUCK" at offset 8 of the file header.
//
//nolint:gochecknoglobals
var _ = filetype.AddMatcher(typeDuckDB, IsDuckDB)

// IsDuckDB reports whether b is the start of a DuckDB database file.
// DuckDB stores the magic bytes "DUCK" at offset 8 of the file header.
func IsDuckDB(b []byte) bool {
	return len(b) >= 12 && string(b[8:12]) == "DUCK"
}

// DetectMagicNumber is a TypeDetectFunc that detects the "magic number"
// from the start of files.
func DetectMagicNumber(ctx context.Context, newRdrFn NewReaderFunc,
) (detected drivertype.Type, score float32, err error) {
	log := lg.FromContext(ctx)
	var r io.ReadCloser
	r, err = newRdrFn(ctx)
	if err != nil {
		return drivertype.None, 0, errz.Err(err)
	}
	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r)

	// We only have to pass the file header = first 261 bytes
	head := make([]byte, 261)
	if _, err = io.ReadFull(r, head); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return drivertype.None, 0, errz.Wrapf(err, "failed to read header")
	}

	ftype, err := filetype.Match(head)
	if err != nil {
		return drivertype.None, 0, errz.Err(err)
	}

	switch ftype {
	default:
		return drivertype.None, 0, nil
	case matchers.TypeXlsx:
		// This doesn't seem to work, because .xlsx files are
		// zipped, so the type returns as a zip. Perhaps there's
		// something we can do about it, such as first extracting
		// the zip, and then reading the inner magic number, but
		// the xlsx.DetectXLSX func should catch the type anyway.
		return drivertype.XLSX, 1.0, nil
	case matchers.TypeXls:
		// TODO: our xlsx driver doesn't yet support XLS
		return drivertype.XLSX, 1.0, errz.Errorf("Microsoft XLS (%s) not currently supported", ftype)
	case matchers.TypeSqlite:
		return drivertype.SQLite, 1.0, nil
	case typeDuckDB:
		return drivertype.DuckDB, 1.0, nil
	}
}

// driverFromFileExt returns the driver type for the extensions of file
// formats that sq reads. This doesn't rely on the OS MIME table, which
// mime.TypeByExtension consults: on Windows that's the registry, which may
// have no entry for .tsv, and DuckDB's .duckdb and .ddb, and Parquet's .parquet
// and .pq, have no registered MIME type anywhere. Content sniffing can't stand
// in for a missing entry, because it can't identify a small CSV or TSV file.
func driverFromFileExt(ext string) (typ drivertype.Type, ok bool) {
	switch strings.ToLower(ext) {
	case ".csv":
		return drivertype.CSV, true
	case ".tsv":
		return drivertype.TSV, true
	case ".xlsx":
		return drivertype.XLSX, true
	case ".duckdb", ".ddb":
		return drivertype.DuckDB, true
	case ".parquet", ".pq":
		return drivertype.Parquet, true
	}
	return drivertype.None, false
}

// driverFromMediaType returns the driver type corresponding to mediatype.
// For example:
//
//	xlsx		application/vnd.openxmlformats-officedocument.spreadsheetml.sheet
//	csv			text/csv
//
// Note that we don't rely on this function for types such
// as application/json, because JSON can map to multiple
// driver types (json, jsona, jsonl).
func driverFromMediaType(mediatype string) (typ drivertype.Type, ok bool) {
	switch {
	case strings.Contains(mediatype, `application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`):
		return drivertype.XLSX, true
	case strings.Contains(mediatype, `text/csv`):
		return drivertype.CSV, true
	case strings.Contains(mediatype, `text/tab-separated-values`):
		return drivertype.TSV, true
	}

	return drivertype.None, false
}
