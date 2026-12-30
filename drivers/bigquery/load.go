package bigquery

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	gax "github.com/googleapis/gax-go/v2"
	"go.uber.org/atomic"
	"google.golang.org/api/googleapi"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// NewBatchInsert implements driver.SQLDriver. It inserts all the rows with one
// load job, which is free, and which writes either every row or none. The rows
// are uploaded as they arrive. If there are none, there's no job.
//
// If ctx is done once all the rows are uploaded, that may be too late to stop
// the job, so the insert waits a while to find out what the job did.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	if err := sqlz.RequireSingleConn(db); err != nil {
		return nil, err
	}

	var ld *loader
	err := withConnector(ctx, db, func(c *connector) (err error) {
		ld, err = newLoader(ctx, c, destTbl, destColNames)
		return err
	})
	if err != nil {
		return nil, err
	}
	ld.pbar = progress.FromContext(ctx).NewUnitCounter(msg, "rec")

	var (
		recCh       = make(chan []any, 1024)
		errCh       = make(chan error, 1)
		written     = atomic.NewInt64(0)
		unconfirmed = atomic.NewInt64(0)
	)
	log := lg.FromContext(ctx)
	go driver.RunBatchInsert(log, errCh, func() error {
		defer ld.pbar.Stop()

		rows, err := ld.run(ctx, recCh)
		switch {
		case err == nil:
			written.Store(rows)
		case classifyExecErr(err, true) == driver.ExecErrUnconfirmed:
			unconfirmed.Store(rows)
		}
		return err
	}, nil)

	munge := mungeFunc(destTbl, recordMetaOf(ctx, ld.enc.cols))
	return driver.NewBatchInsert(recCh, errCh, written, munge).WithUnconfirmed(unconfirmed), nil
}

// loader inserts rows into a table with one load job.
type loader struct {
	connector *connector
	tbl       *bigquery.Table
	enc       *rowEncoder
	pbar      progress.Bar
}

// newLoader returns a loader for the columns of destTbl that destColNames mean.
// Its pbar isn't set.
func newLoader(ctx context.Context, c *connector, destTbl string, destColNames []string) (*loader, error) {
	if err := requireDataset(c); err != nil {
		return nil, err
	}
	tbl := c.dataset().Table(destTbl)
	md, err := c.tableMD(ctx, tbl, bigquery.WithMetadataView(bigquery.BasicMetadataView))
	if err != nil {
		return nil, errw(err)
	}
	if err = rejectRange(md.Schema); err != nil {
		return nil, err
	}
	cols, err := resolveDestCols(md.Schema, destColNames)
	if err != nil {
		return nil, err
	}
	enc, err := newRowEncoder(cols)
	if err != nil {
		return nil, err
	}
	return &loader{connector: c, tbl: tbl, enc: enc}, nil
}

// rowInput is the rows of an insert. It keeps the start of the upload, so that it can be
// sent again if BigQuery refuses the job for now.
type rowInput struct {
	recCh <-chan []any

	// first is the first record. It's nil once it's been taken.
	first []any

	// kept is the encoded rows, as long as they're all here. See keep.
	kept     []byte
	keptRows int64

	// rows is the number of rows uploaded, not counting any that are sent again.
	rows int64

	// dropped is true if kept was too big to keep.
	dropped bool
}

// maxKept is how much of an upload the client reads before its first request.
const maxKept = googleapi.DefaultUploadChunkSize

// keep adds line, an encoded row that's about to be sent. If the client has read more than
// maxKept, then BigQuery has accepted the first request. To save memory, keep then drops
// what it has, and the upload can't be sent again.
func (in *rowInput) keep(line []byte) {
	if in.dropped {
		return
	}
	if len(in.kept) > maxKept {
		in.kept, in.dropped = nil, true
		return
	}
	in.kept = append(in.kept, line...)
	in.keptRows++
}

// run inserts the records from recCh until that's closed. Any error is an
// outcomeError, or an *errz.PanicError, whose outcome is unknown. The returned
// rows is the number of rows that were uploaded. If there's no error, they were
// all written, and if the error's class is ExecErrUnconfirmed, they may have
// been. Otherwise, nothing was written.
//
// If BigQuery refuses the job for a reason that may pass, run submits another one. It
// limits how often a user can submit a job, for example. Google's client does the same for
// other jobs, but it can't send an upload again. Nor can run, if it was refused after the
// first maxKept bytes.
func (ld *loader) run(ctx context.Context, recCh <-chan []any) (rows int64, err error) {
	in := &rowInput{recCh: recCh}
	select {
	case <-ctx.Done():
		return 0, newOutcomeError(driver.ExecErrLocal, ctx.Err())
	case rec, ok := <-recCh:
		if !ok {
			return 0, nil
		}
		in.first = rec
	}

	var (
		waits   = ld.connector.waits
		backoff = gax.Backoff{Initial: waits.pause, Max: waits.maxPause, Multiplier: 2}
		refused time.Time // When BigQuery first refused the job.
	)
	for {
		jobID := newJobID()
		if err = ld.runJob(ctx, jobID, in); err == nil || in.dropped || !isRefusedForNow(err) {
			return in.rows, err
		}
		if refused.IsZero() {
			refused = time.Now()
		}
		if time.Since(refused) >= waits.rateLimit {
			return in.rows, err
		}
		lg.FromContext(ctx).Info("BigQuery refused the load job for now, so the rows are sent again",
			logJobID, jobID, lga.Err, err)
		if !sleep(ctx, backoff.Pause()) {
			return in.rows, newOutcomeError(driver.ExecErrLocal, ctx.Err())
		}
	}
}

// isRefusedForNow returns true if err is from a job that wrote nothing, because of a rate
// limit.
func isRefusedForNow(err error) bool {
	outcome, ok := errz.As[*outcomeError](err)
	if !ok || outcome.Class == driver.ExecErrUnconfirmed {
		return false
	}
	reason, _ := queryErrInfo(err)
	return reason == reasonRateLimit || reason == reasonJobRateLimit
}

// runJob uploads in with one job, whose ID is jobID. The error is that of run.
func (ld *loader) runJob(ctx context.Context, jobID string, in *rowInput) error {
	// If this panics once the rows are uploaded, the job may write them, so the
	// caller must still get their number.
	return errz.Guard(lg.FromContext(ctx), "run load job", func() error {
		_, err := ld.connector.runWrite(ctx, ld.connector.waits, jobID,
			func(ctx context.Context) (*bigquery.Job, error) { return ld.upload(ctx, jobID, in) })
		return err
	})
}

// errUploadStopped is what the feeder gets if the client stops reading.
var errUploadStopped = errors.New("the upload has stopped")

// upload uploads in, which starts the job with jobID.
//
// BigQuery starts the job once it has the end of the upload, and the client
// sends that only if the pipe is closed without an error. So if the pipe wasn't,
// nothing was written, and the error is an outcomeError that says so. If the pipe
// was, but the client then panicked, it's an outcomeError that says that the
// outcome is unknown. So it is if the job starts before the upload has ended.
func (ld *loader) upload(ctx context.Context, jobID string, in *rowInput) (*bigquery.Job, error) {
	var (
		log    = lg.FromContext(ctx)
		pr, pw = io.Pipe()
		stop   = make(chan struct{})

		// The feeder has in, and sets feedErr, until it closes fed.
		fed     = make(chan struct{})
		feedErr error
	)
	go func() {
		defer close(fed)
		// A panic must be an error here: if the pipe were closed without one,
		// BigQuery would load the rows that it has.
		feedErr = errz.Guard(log, "upload rows", func() error {
			return ld.feed(ctx, pw, in, stop)
		})
		_ = pw.CloseWithError(feedErr) // If feedErr is nil, this ends the upload.
	}()

	var job *bigquery.Job
	err := errz.Guard(log, "submit load job", func() (err error) {
		src := bigquery.NewReaderSource(pr)
		src.SourceFormat = bigquery.JSON
		bqLoader := ld.tbl.LoaderFrom(src)
		bqLoader.JobID = jobID
		bqLoader.CreateDisposition = bigquery.CreateNever
		// WriteEmpty would remove the table's primary and foreign keys.
		bqLoader.WriteDisposition = bigquery.WriteAppend
		// Without a type, the client would read ahead to guess it.
		bqLoader.MediaOptions = []googleapi.MediaOption{googleapi.ContentType("application/octet-stream")}
		job, err = bqLoader.Run(ctx)
		return err
	})

	// If Run failed, the feeder may still be waiting, for a record or for the
	// client to read.
	close(stop)
	_ = pr.CloseWithError(errUploadStopped)
	<-fed

	switch {
	case err == nil && feedErr != nil:
		// The job has started, although the upload never ended. BigQuery shouldn't
		// do that. The upload is incomplete, so this isn't a success, whatever the
		// job does with the rows that it has.
		return nil, newOutcomeError(driver.ExecErrUnconfirmed, feedErr)
	case feedErr == nil && errz.Has[*errz.PanicError](err):
		// The job may have started. Report the panic now, whatever it did.
		return nil, newOutcomeError(driver.ExecErrUnconfirmed, err)
	case feedErr == nil:
		return job, err
	case errors.Is(feedErr, errUploadStopped):
		return nil, newOutcomeError(driver.ExecErrLocal, err)
	default:
		// The client's error is only a consequence, or beside the point.
		return nil, newOutcomeError(driver.ExecErrLocal, feedErr)
	}
}

// feed writes the rows of in to w, until recCh is closed. If in has rows that were sent
// before, those come first. It adds each row written to in.rows, which is right even if feed
// panics. It returns an error if a record can't be encoded, if ctx is done, or, matching
// errUploadStopped, if stop is closed or w is.
//
// The client ignores ctx while it reads, so feed must not.
func (ld *loader) feed(ctx context.Context, w io.Writer, in *rowInput, stop <-chan struct{}) (err error) {
	if len(in.kept) > 0 {
		if _, err = w.Write(in.kept); err != nil {
			return errz.Err(err)
		}
		// The last row may not have been written before.
		n := in.keptRows - in.rows
		in.rows += n
		ld.pbar.Incr(int(n))
	}

	var line []byte
	rec := in.first
	in.first = nil
	for {
		if rec != nil {
			if line, err = ld.enc.append(line[:0], rec); err != nil {
				return errz.Wrapf(err, "row %d", in.rows+1)
			}
			in.keep(line)
			if _, err = w.Write(line); err != nil {
				return errz.Err(err)
			}
			in.rows++
			ld.pbar.Incr(1)
		}

		var ok bool
		select {
		case <-ctx.Done():
			return errz.Err(ctx.Err())
		case <-stop:
			return errz.Err(errUploadStopped)
		case rec, ok = <-in.recCh:
			if !ok {
				return errz.Err(ctx.Err()) // Nil, unless both happened.
			}
		}
	}
}

// recordMetaOf returns the metadata of records whose values are for cols.
func recordMetaOf(ctx context.Context, cols []*bigquery.FieldSchema) record.Meta {
	recMeta := make(record.Meta, len(cols))
	for i, f := range cols {
		recMeta[i] = record.NewFieldMeta(&record.ColumnTypeData{
			Name:             f.Name,
			DatabaseTypeName: typeName(f),
			Kind:             kindOf(ctx, f),
			HasNullable:      true,
			Nullable:         !f.Required,
		}, f.Name)
	}
	return recMeta
}

// mungeFunc returns the InsertMungeFunc for destMeta, the columns of destTbl. It
// sets an empty string to nil, since that's how a CSV file has NULL, unless the
// column is a STRING or BYTES. Unlike driver.DefaultInsertMungeFunc, it leaves a
// nil for a NOT NULL column as it is, and BigQuery then rejects the row.
func mungeFunc(destTbl string, destMeta record.Meta) driver.InsertMungeFunc {
	return func(rec record.Record) error {
		if len(rec) != len(destMeta) {
			return errz.Errorf("insert record has %d vals but dest table %s has %d cols (%s)",
				len(rec), destTbl, len(destMeta), strings.Join(destMeta.Names(), driver.Comma))
		}
		for i := range rec {
			if rec[i] == "" && !acceptsEmptyText(destMeta[i]) {
				rec[i] = nil
			}
		}
		return nil
	}
}

// acceptsEmptyText returns true if an empty string is a value of the column. It
// isn't one of the other types that sq reads as text, such as JSON.
func acceptsEmptyText(col *record.FieldMeta) bool {
	return col.Kind() == kind.Bytes || strings.HasPrefix(col.DatabaseTypeName(), typeString)
}
