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
// number of records written. Each record is also checked by widener, before
// it is munged.
//
// On failure, execInsert cancels recw before it closes the record channel, so
// that recw rolls back rather than commits the records sent so far. And it
// waits for recw before it returns, whether or not it failed: the caller may
// close the DB and delete its file next, which must not happen while recw's
// tx is still open (gh1463).
func execInsert(ctx context.Context, recw libsq.RecordWriter, recMeta record.Meta,
	mungers []kind.MungeFunc, widener *kind.Widener, readAheadRecs [][]string, r *csv.Reader,
) (written int64, err error) {
	ctx, cancelFn := context.WithCancel(ctx)
	// We don't do "defer cancelFn" here. The cancelFn is passed
	// to recw, whose Wait method invokes it.

	recordCh, errCh, err := recw.Open(ctx, cancelFn, recMeta)
	if err != nil {
		cancelFn()
		return 0, err
	}

	m := &csvMunger{colNames: recMeta.Names(), mungers: mungers, widener: widener}
	if err = sendCSVRecords(ctx, recordCh, errCh, m, readAheadRecs, r); err != nil {
		// Cancel before closing recordCh: a closed recordCh with ctx not
		// canceled tells recw to commit.
		cancelFn()
		close(recordCh)
		_, waitErr := recw.Wait()
		return 0, libsq.PreferWriterErr(err, waitErr)
	}

	close(recordCh)
	return recw.Wait()
}

// sendCSVRecords sends the CSV records in readAheadRecs (followed by records
// from the csv.Reader) on recordCh, each munged by m. It doesn't close
// recordCh.
func sendCSVRecords(ctx context.Context, recordCh chan<- record.Record, errCh <-chan error,
	m *csvMunger, readAheadRecs [][]string, r *csv.Reader,
) error {
	var err error

	// Before we continue reading from CSV, we first write out
	// any CSV records we read earlier.
	for i := range readAheadRecs {
		var rec []any
		if rec, err = m.munge(ctx, i+1, readAheadRecs[i]); err != nil {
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
		if rec, err = m.munge(ctx, rowNum, csvRecord); err != nil {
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

// csvMunger munges CSV records for insert.
type csvMunger struct {
	// widener checks each record before it is munged. It may be nil.
	widener *kind.Widener

	// colNames names the columns in a munge error.
	colNames []string

	// mungers holds a munge func, or nil, for each column.
	mungers []kind.MungeFunc
}

// munge checks csvRec with m.widener, and returns a new []any containing the
// values of csvRec, munged by m.mungers.
//
// Each munger is applied via widener.Munge: if a munger fails, and the field's
// column widens as a result, the field is inserted as it is, to be kept when
// the caller alters the column. Otherwise the returned error names the column
// and rowNum, the 1-based number of the data record, not counting any header
// row.
func (m *csvMunger) munge(ctx context.Context, rowNum int, csvRec []string) ([]any, error) {
	m.widener.CheckStrings(csvRec)

	var err error
	a := make([]any, len(csvRec))
	for i := range csvRec {
		if i >= len(m.mungers) {
			lg.FromContext(ctx).Error("no munger for field", lga.Index, i, lga.Val, csvRec[i])
			// Maybe should panic here, or return an error?
			// But, in future we may be able to handle ragged-edge records,
			// so maybe logging the error is best.
			continue
		}

		if m.mungers[i] != nil {
			if a[i], err = m.widener.Munge(m.mungers, i, csvRec[i], csvRec[i]); err != nil {
				colName := strconv.Itoa(i)
				if i < len(m.colNames) {
					colName = m.colNames[i]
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
