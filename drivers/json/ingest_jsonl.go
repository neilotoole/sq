package json

import (
	"bufio"
	"bytes"
	"context"
	stdj "encoding/json"
	"io"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// DetectJSONL returns a files.TypeDetectFunc that can
// detect JSONL.
func DetectJSONL(sampleSize int) files.TypeDetectFunc {
	return func(ctx context.Context, newRdrFn files.NewReaderFunc) (detected drivertype.Type,
		score float32, err error,
	) {
		log := lg.FromContext(ctx)
		start := time.Now()
		defer func() {
			log.Debug("JSONL detection complete", lga.Elapsed, time.Since(start), lga.Score, score)
		}()

		var r1, r2 io.ReadCloser

		r1, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r1)
		if cannotBeJSON(r1) {
			return drivertype.None, 0, nil
		}

		r2, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r2)

		sc := scannerz.NewScanner(ctx, r2)
		var validLines int
		var line []byte

		for sc.Scan() {
			select {
			case <-ctx.Done():
				return drivertype.None, 0, ctx.Err()
			default:
			}

			if err = sc.Err(); err != nil {
				return drivertype.None, 0, errz.Wrap(err, "jsonl")
			}

			line = sc.Bytes()
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				// Probably want to skip blank lines? Maybe
				continue
			}

			// Each line of JSONL must be braced
			if line[0] != '{' || line[len(line)-1] != '}' {
				return drivertype.None, 0, nil
			}

			// If the line is JSONL, it should marshall into map[string]any
			var vals map[string]any
			err = stdj.Unmarshal(line, &vals)
			if err != nil {
				return drivertype.None, 0, nil
			}

			validLines++
			if validLines >= sampleSize {
				break
			}
		}

		if err = sc.Err(); err != nil {
			return drivertype.None, 0, errz.Wrap(err, "jsonl")
		}

		if validLines > 0 {
			return drivertype.JSONL, 1.0, nil
		}

		return drivertype.None, 0, nil
	}
}

func ingestJSONL(ctx context.Context, job *ingestJob) error {
	log := lg.FromContext(ctx)
	defer lg.WarnIfCloseError(log, "Close JSONL ingest job", job)
	bar := progress.FromContext(ctx).NewUnitCounter("Ingest JSONL", "object")
	defer bar.Stop()

	r, err := job.newRdrFn(ctx)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r)

	drvr := job.destGrip.SQLDriver()
	db, err := job.destGrip.DB(ctx)
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return errz.Err(err)
	}
	defer lg.WarnIfCloseError(log, lgm.CloseDB, conn)

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return errz.Err(err)
	}
	// Roll back unless we reach the explicit Commit below. Wrapping the whole
	// ingest in one transaction collapses the per-row autocommit fsyncs that
	// make this catastrophically slow on Windows (gh866; cache DB durability
	// pragmas tracked in gh868).
	committed := false
	defer func() {
		if !committed {
			lg.WarnIfError(log, "Rollback JSONL ingest tx", errz.Err(tx.Rollback()))
		}
	}()

	proc := newProcessor(job.flatten)
	scan := newLineScanner(ctx, r, '{')

	var (
		hasMore        bool
		schemaModified bool
		line           []byte

		// replay is set when a value after the sample changes the kind of
		// a column that already holds values. From then on, the lines are
		// only sampled, and once all have been, they are ingested again: see
		// ingestJob.replayFlat.
		replay bool
	)

	for {
		hasMore, line, err = scan.next()
		if err != nil {
			return err
		}

		if hasMore {
			bar.Incr(1)
		}

		// scan.validLineCount includes line, which hasn't been processed yet.
		if schemaModified && (!hasMore || scan.validLineCount > job.sampleSize) {
			log.Debug("Time to (re)build the schema", lga.Line, scan.totalLineCount)
			if proc.curSchema == nil {
				log.Debug("First time building the schema")
			}

			if replay, err = job.flushSchemaFlat(ctx, drvr, tx, proc, replay); err != nil {
				return err
			}
		}

		if !hasMore {
			// We're done
			break
		}

		var m map[string]any
		if m, err = decodeJSONLLine(line); err != nil {
			return err
		}

		schemaModified, err = proc.processObject(m, line)
		if err != nil {
			return err
		}

		// Initial schema has not been created: we're still in
		// the sampling phase. So we loop.
		if proc.curSchema == nil {
			continue
		}

		// If we got this far, the initial schema has already been created.
		if schemaModified {
			// But... the schema has been modified. We could still be in
			// the sampling phase, so we loop.
			continue
		}

		// The schema exists in the DB, and the current JSON chunk hasn't
		// dirtied the schema, so it's safe to insert the recent rows.
		if err = job.insertPendingFlat(ctx, drvr, tx, proc, replay); err != nil {
			return err
		}
	}

	if scan.validLineCount == 0 {
		return errz.New("empty JSONL input")
	}

	if replay {
		var r2 io.ReadCloser
		if r2, err = job.newRdrFn(ctx); err != nil {
			return err
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r2)

		scan2 := newLineScanner(ctx, r2, '{')
		next := func() (map[string]any, []byte, error) {
			more, line2, err2 := scan2.next()
			if err2 != nil || !more {
				return nil, nil, err2
			}

			m, err2 := decodeJSONLLine(line2)
			return m, line2, err2
		}

		if err = job.replayFlat(ctx, drvr, tx, proc, next); err != nil {
			return err
		}
	}

	// tx.Commit marks the tx as done whether or not it succeeds, so the
	// deferred rollback could only ever return ErrTxDone. Skip it either way.
	committed = true
	if err = tx.Commit(); err != nil {
		return errz.Err(err)
	}
	return nil
}

// decodeJSONLLine decodes a line of JSONL, which holds one JSON object.
func decodeJSONLLine(line []byte) (map[string]any, error) {
	var m map[string]any
	dec := stdj.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, errz.Err(err)
	}

	if err := normalizeObject(m); err != nil {
		return nil, err
	}

	return m, nil
}

// lineScanner scans lines of JSON. Empty lines are skipped. Thus
// totalLineCount may be greater than validLineCount. If a non-empty
// line does not begin with requireAnchor, an error is returned.
type lineScanner struct {
	ctx            context.Context
	sc             *bufio.Scanner
	requireAnchor  byte
	totalLineCount int
	validLineCount int
}

func newLineScanner(ctx context.Context, r io.Reader, requireAnchor byte) *lineScanner {
	return &lineScanner{
		ctx:           ctx,
		sc:            scannerz.NewScanner(ctx, r),
		requireAnchor: requireAnchor,
	}
}

// next returns the next non-empty line.
func (ls *lineScanner) next() (hasMore bool, line []byte, err error) {
	for {
		select {
		case <-ls.ctx.Done():
			return false, nil, ls.ctx.Err()
		default:
		}

		hasMore = ls.sc.Scan()
		if !hasMore {
			return false, nil, errz.Wrap(ls.sc.Err(), "JSON line scan")
		}

		if err = ls.sc.Err(); err != nil {
			return false, nil, errz.Wrap(err, "JSON line scan")
		}

		line = ls.sc.Bytes()
		ls.totalLineCount++
		if len(line) == 0 {
			// Probably want to skip blank lines? Maybe
			continue
		}

		if line[0] != ls.requireAnchor {
			return false, nil, errz.Errorf("line %d expected to begin with '%s' but got '%s'",
				ls.totalLineCount-1, string(ls.requireAnchor), string(line[0]))
		}

		ls.validLineCount++
		return true, line, nil
	}
}
