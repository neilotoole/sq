package csv

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strconv"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/driver"
)

// execInsert inserts the CSV records in readAheadRecs (followed by records
// from the csv.Reader) via recw, waits for recw to complete, and returns the
// number of records written.
//
// On failure, execInsert cancels recw before it closes the record channel, so
// that recw rolls back rather than commits the records sent so far. And it
// waits for recw before it returns, whether or not it failed: the caller may
// close the DB and delete its file next, which must not happen while recw's
// tx is still open (gh1463).
func execInsert(ctx context.Context, recw libsq.RecordWriter, recMeta record.Meta,
	mungers []kind.MungeFunc, readAheadRecs [][]string, r *csv.Reader,
) (written int64, err error) {
	ctx, cancelFn := context.WithCancel(ctx)
	// We don't do "defer cancelFn" here. The cancelFn is passed
	// to recw, whose Wait method invokes it.

	recordCh, errCh, err := recw.Open(ctx, cancelFn, recMeta)
	if err != nil {
		cancelFn()
		return 0, err
	}

	if err = sendCSVRecords(ctx, recordCh, errCh, recMeta.Names(), mungers, readAheadRecs, r); err != nil {
		// Cancel before closing recordCh: a closed recordCh with ctx not
		// canceled tells recw to commit.
		cancelFn()
		close(recordCh)
		_, _ = recw.Wait()
		return 0, err
	}

	close(recordCh)
	return recw.Wait()
}

// sendCSVRecords sends the CSV records in readAheadRecs (followed by records
// from the csv.Reader) on recordCh. It doesn't close recordCh.
func sendCSVRecords(ctx context.Context, recordCh chan<- record.Record, errCh <-chan error,
	colNames []string, mungers []kind.MungeFunc, readAheadRecs [][]string, r *csv.Reader,
) error {
	var err error

	// Before we continue reading from CSV, we first write out
	// any CSV records we read earlier.
	for i := range readAheadRecs {
		var rec []any
		if rec, err = mungeCSV2InsertRecord(ctx, mungers, colNames, i+1, readAheadRecs[i]); err != nil {
			return err
		}

		select {
		case err = <-errCh:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case recordCh <- rec:
		}
	}

	rowNum := len(readAheadRecs)
	var csvRecord []string
	for {
		csvRecord, err = r.Read()
		if errors.Is(err, io.EOF) {
			// We're done reading
			return nil
		}
		if err != nil {
			return errz.Wrap(err, "read from CSV data source")
		}

		rowNum++
		var rec []any
		if rec, err = mungeCSV2InsertRecord(ctx, mungers, colNames, rowNum, csvRecord); err != nil {
			return err
		}

		select {
		case err = <-errCh:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case recordCh <- rec:
		}
	}
}

// mungeCSV2InsertRecord returns a new []any containing
// the values of the csvRec []string. On a munge failure, the returned error
// names the column (from colNames) and rowNum, the 1-based number of the data
// record, not counting any header row.
func mungeCSV2InsertRecord(ctx context.Context, mungers []kind.MungeFunc, colNames []string, rowNum int,
	csvRec []string,
) ([]any, error) {
	var err error
	a := make([]any, len(csvRec))
	for i := range csvRec {
		if i >= len(mungers) {
			lg.FromContext(ctx).Error("no munger for field", lga.Index, i, lga.Val, csvRec[i])
			// Maybe should panic here, or return an error?
			// But, in future we may be able to handle ragged-edge records,
			// so maybe logging the error is best.
			continue
		}

		if mungers[i] != nil {
			a[i], err = mungers[i](csvRec[i])
			if err != nil {
				colName := strconv.Itoa(i)
				if i < len(colNames) {
					colName = colNames[i]
				}
				return nil, errz.Wrapf(err, "column %q, row %d", colName, rowNum)
			}
		} else {
			a[i] = csvRec[i]
		}
	}
	return a, nil
}

func createTblDef(tblName string, colNames []string, kinds []kind.Kind) *schema.Table {
	tbl := &schema.Table{Name: tblName}

	cols := make([]*schema.Column, len(colNames))
	for i := range colNames {
		cols[i] = &schema.Column{Table: tbl, Name: colNames[i], Kind: kinds[i]}
	}

	tbl.Cols = cols
	return tbl
}

// getIngestRecMeta returns record.Meta to use with RecordWriter.Open.
func getIngestRecMeta(ctx context.Context, destGrip driver.Grip, tblDef *schema.Table) (record.Meta, error) {
	db, err := destGrip.DB(ctx)
	if err != nil {
		return nil, err
	}

	drvr := destGrip.SQLDriver()

	colTypes, err := drvr.TableColumnTypes(ctx, db, tblDef.Name, tblDef.ColNames())
	if err != nil {
		return nil, err
	}

	destMeta, _, err := drvr.RecordMeta(ctx, colTypes, nil)
	if err != nil {
		return nil, err
	}

	return destMeta, nil
}
