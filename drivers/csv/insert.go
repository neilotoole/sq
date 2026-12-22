package csv

import (
	"context"
	"encoding/csv"
	"errors"
	"io"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
)

// execInsert sends the sampled CSV rows first, then the remaining rows from
// r. The writer checks and munges each row in order, before insertion.
func execInsert(ctx context.Context, w libsq.RecordWriter, tbl *schema.Table,
	emptyAsNull bool, readAheadRecs [][]string, r *csv.Reader, interrupt func(),
) (int64, error) {
	read := func(ctx context.Context, send func(record.Record) error) error {
		pending := readAheadRecs
		for {
			var fields []string
			if len(pending) > 0 {
				fields = pending[0]
				pending = pending[1:]
			} else {
				if err := ctx.Err(); err != nil {
					return errz.Err(err)
				}
				var err error
				fields, err = r.Read()
				if errors.Is(err, io.EOF) {
					return nil
				}
				if err != nil {
					return errz.Wrap(err, "read from CSV data source")
				}
			}

			rec := make(record.Record, len(fields))
			for i, s := range fields {
				if s != "" || !emptyAsNull {
					rec[i] = s
				}
			}
			if err := send(rec); err != nil {
				return err
			}
		}
	}
	return libsq.WriteIngestRecords(ctx, w, tbl, interrupt, read)
}
