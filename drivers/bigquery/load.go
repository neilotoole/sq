package bigquery

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"

	"cloud.google.com/go/bigquery"
	"go.uber.org/atomic"
	"google.golang.org/api/googleapi"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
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

// run inserts the records from recCh until that's closed. Any error is an
// outcomeError, or an *errz.PanicError, whose outcome is unknown. The returned
// rows is the number of rows that were uploaded. If there's no error, they were
// all written, and if the error's class is ExecErrUnconfirmed, they may have
// been. Otherwise, nothing was written.
func (ld *loader) run(ctx context.Context, recCh <-chan []any) (rows int64, err error) {
	var first []any
	select {
	case <-ctx.Done():
		return 0, newOutcomeError(driver.ExecErrLocal, ctx.Err())
	case rec, ok := <-recCh:
		if !ok {
			return 0, nil
		}
		first = rec
	}

	jobID := newJobID()
	// If this panics once the rows are uploaded, the job may write them, so the
	// caller must still get their number.
	err = errz.Guard(lg.FromContext(ctx), "run load job", func() (err error) {
		_, err = ld.connector.waits.runJob(ctx, ld.connector.client, jobID,
			func(ctx context.Context) (job *bigquery.Job, err error) {
				job, rows, err = ld.upload(ctx, jobID, first, recCh)
				return job, err
			})
		return err
	})
	return rows, err
}

// errUploadStopped is what the feeder gets if the client stops reading.
var errUploadStopped = errors.New("the upload has stopped")

// upload uploads the record first and those from recCh, which starts the job
// with jobID. It returns the number of rows uploaded.
//
// BigQuery starts the job once it has the end of the upload, and the client
// sends that only if the pipe is closed without an error. So if the pipe wasn't,
// nothing was written, and the error is an outcomeError that says so. If the pipe
// was, but the client then panicked, it's an outcomeError that says that the
// outcome is unknown. So it is if the job starts before the upload has ended.
func (ld *loader) upload(ctx context.Context, jobID string, first []any, recCh <-chan []any,
) (*bigquery.Job, int64, error) {
	var (
		log    = lg.FromContext(ctx)
		pr, pw = io.Pipe()
		stop   = make(chan struct{})

		// The feeder sets rows and feedErr before it closes fed.
		fed     = make(chan struct{})
		rows    int64
		feedErr error
	)
	go func() {
		defer close(fed)
		// A panic must be an error here: if the pipe were closed without one,
		// BigQuery would load the rows that it has.
		feedErr = errz.Guard(log, "upload rows", func() error {
			return ld.feed(ctx, pw, first, recCh, stop, &rows)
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
		return nil, rows, newOutcomeError(driver.ExecErrUnconfirmed, feedErr)
	case feedErr == nil && errz.Has[*errz.PanicError](err):
		// The job may have started. Report the panic now, whatever it did.
		return nil, rows, newOutcomeError(driver.ExecErrUnconfirmed, err)
	case feedErr == nil:
		return job, rows, err
	case errors.Is(feedErr, errUploadStopped):
		return nil, rows, newOutcomeError(driver.ExecErrLocal, err)
	default:
		// The client's error is only a consequence, or beside the point.
		return nil, rows, newOutcomeError(driver.ExecErrLocal, feedErr)
	}
}

// feed writes rec and then the records from recCh to w, until recCh is closed.
// It adds each row written to rows, which is right even if feed panics. It returns
// an error if a record can't be encoded, if ctx is done, or, matching
// errUploadStopped, if stop is closed or w is.
//
// The client ignores ctx while it reads, so feed must not.
func (ld *loader) feed(ctx context.Context, w io.Writer, rec []any, recCh <-chan []any, stop <-chan struct{},
	rows *int64,
) (err error) {
	var line []byte
	for {
		if line, err = ld.enc.append(line[:0], rec); err != nil {
			return errz.Wrapf(err, "row %d", *rows+1)
		}
		if _, err = w.Write(line); err != nil {
			return errz.Err(err)
		}
		*rows++
		ld.pbar.Incr(1)

		var ok bool
		select {
		case <-ctx.Done():
			return errz.Err(ctx.Err())
		case <-stop:
			return errz.Err(errUploadStopped)
		case rec, ok = <-recCh:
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
