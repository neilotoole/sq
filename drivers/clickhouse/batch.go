package clickhouse

import (
	"context"
	"fmt"
	"slices"
	"strings"

	chv2 "github.com/ClickHouse/clickhouse-go/v2"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// NewBatchInsert implements driver.SQLDriver. It uses clickhouse-go's native
// Batch API (PrepareBatch/Append/Send) instead of the standard multi-row
// INSERT approach (see driver.DefaultNewBatchInsert), which doesn't work with
// clickhouse-go due to its single-row parameter binding requirement.
//
// This method opens a separate native ClickHouse connection (via chv2.Open)
// rather than using the sql.DB connection from the db parameter. This is
// necessary because the native Batch API (PrepareBatch/Append/Send) is not
// exposed through the database/sql interface. The db parameter is still used
// to retrieve column metadata for value transformation (munging).
//
// ClickHouse does not support ACID transactions, so there is no transactional
// consistency to maintain between this connection and the caller's sql.DB.
// Each batch Send is atomic at the batch level—either all rows in a batch are
// inserted or none are.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, db sqlz.DB,
	src *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	// MaxBatchValues is used here as a rows-per-batch limit (not a placeholder
	// count) because the native Batch API uses Append per row rather than
	// generating SQL placeholders.
	batchSize := d.Dialect().MaxBatchValues
	log := lg.FromContext(ctx)
	if err := sqlz.RequireSingleConn(db); err != nil {
		return nil, err
	}

	// Apply default port if not specified.
	loc, _, err := locationWithDefaultPort(src.Location)
	if err != nil {
		return nil, err
	}

	// Parse the DSN to get native connection options.
	opts, err := chv2.ParseDSN(loc)
	if err != nil {
		return nil, errz.Wrapf(err, "parse clickhouse DSN for batch insert")
	}

	// Open a native clickhouse connection for the batch API.
	// The standard database/sql connection doesn't expose PrepareBatch,
	// so a separate native connection is required.
	conn, err := chv2.Open(opts)
	if err != nil {
		return nil, errz.Wrapf(err, "open clickhouse native connection for batch insert")
	}

	// Get column metadata for the munge function. getTableRecordMeta also
	// case-folds destColNames to the destination table's stored case (see
	// driver.ResolveTableColumnsFold), so destColsMeta.Names() carries the
	// canonical-case names — the only ones ClickHouse will recognize when
	// quoted into the INSERT query below.
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		lg.WarnIfCloseError(log, "Close clickhouse native conn", conn)
		return nil, err
	}

	mungeFn := driver.DefaultInsertMungeFunc(destTbl, destColsMeta)

	// Build the INSERT query for PrepareBatch using the canonical-case
	// column names from destColsMeta, not the (possibly mismatched-case)
	// destColNames input.
	insertQuery, err := batchInsertQuery(ctx, db, destTbl, destColsMeta.Names())
	if err != nil {
		lg.WarnIfCloseError(log, "Close clickhouse native conn", conn)
		return nil, err
	}

	pbar := progress.FromContext(ctx).NewUnitCounter(msg, "rec")
	recCh := make(chan []any, min(batchSize*8, 1024))
	errCh := make(chan error, 1)
	written := atomic.NewInt64(0)

	go func() {
		defer lg.WarnIfCloseError(log, "Close clickhouse native conn", conn)
		defer close(errCh)
		defer pbar.Stop()

		batch, batchErr := conn.PrepareBatch(ctx, insertQuery)
		if batchErr != nil {
			errCh <- errz.Wrapf(batchErr, "prepare clickhouse batch")
			return
		}

		rowCount := 0

		for {
			select {
			case <-ctx.Done():
				lg.WarnIfFuncError(log, "Abort clickhouse batch", batch.Abort)
				errCh <- ctx.Err()
				return

			case rec, ok := <-recCh:
				if !ok {
					// Channel closed: send any remaining rows.
					if rowCount > 0 {
						if sendErr := batch.Send(); sendErr != nil {
							errCh <- errz.Wrapf(sendErr, "clickhouse batch send (final)")
							return
						}
						written.Add(int64(rowCount))
						pbar.Incr(rowCount)
					}

					log.Debug("ClickHouse batch insert complete",
						lga.Target, src.Handle+"."+destTbl,
						lga.Count, written.Load())
					return
				}

				if len(rec) != len(destColNames) {
					lg.WarnIfFuncError(log, "Abort clickhouse batch", batch.Abort)
					errCh <- errz.Errorf(
						"clickhouse batch insert: record should have %d values but found %d",
						len(destColNames), len(rec),
					)
					return
				}

				if appendErr := batch.Append(rec...); appendErr != nil {
					lg.WarnIfFuncError(log, "Abort clickhouse batch", batch.Abort)
					errCh <- errz.Wrapf(appendErr, "clickhouse batch append")
					return
				}
				rowCount++

				if rowCount == batchSize {
					if sendErr := batch.Send(); sendErr != nil {
						errCh <- errz.Wrapf(sendErr, "clickhouse batch send")
						return
					}
					written.Add(int64(rowCount))
					pbar.Incr(rowCount)
					rowCount = 0

					batch, batchErr = conn.PrepareBatch(ctx, insertQuery)
					if batchErr != nil {
						errCh <- errz.Wrapf(batchErr, "prepare clickhouse batch")
						return
					}
				}
			}
		}
	}()

	return driver.NewBatchInsert(recCh, errCh, written, mungeFn), nil
}

// batchInsertQuery returns the INSERT statement passed to clickhouse-go's
// PrepareBatch for inserting cols into tbl.
//
// clickhouse-go reads the column names back out of the statement's column
// list, without decoding escapes, and requires them to match the names the
// server reports. A name containing a backslash or backtick can't be written
// so that both agree: ClickHouse decodes backslash escapes inside a quoted
// identifier (see enquoteClickHouse), while clickhouse-go only strips the
// backticks. For such a name the statement omits the column list, which is
// possible only when cols are all of tbl's insertable columns, in table
// order. Otherwise an error is returned.
func batchInsertQuery(ctx context.Context, db sqlz.DB, tbl string, cols []string) (string, error) {
	tblQuoted := enquoteClickHouse(tbl)
	bad := slices.IndexFunc(cols, func(col string) bool {
		return strings.ContainsAny(col, "`\\")
	})
	if bad < 0 {
		quotedCols := make([]string, len(cols))
		for i, col := range cols {
			quotedCols[i] = enquoteClickHouse(col)
		}
		return fmt.Sprintf("INSERT INTO %s (%s)", tblQuoted, strings.Join(quotedCols, ", ")), nil
	}

	tblCols, err := getInsertableColumnNames(ctx, db, tbl)
	if err != nil {
		return "", err
	}
	if slices.Equal(cols, tblCols) {
		return "INSERT INTO " + tblQuoted, nil
	}

	return "", errz.Errorf(
		"clickhouse: insert into %q: column name %q contains a backslash or backtick,"+
			" which the ClickHouse client can't handle in a partial or reordered column list",
		tbl, cols[bad],
	)
}

// getInsertableColumnNames returns the names of tbl's columns that an INSERT
// without a column list fills, in table order. MATERIALIZED and ALIAS columns
// are computed by the server, so they are excluded.
func getInsertableColumnNames(ctx context.Context, db sqlz.DB, tbl string) ([]string, error) {
	const query = `SELECT name FROM system.columns
		WHERE database = currentDatabase() AND table = ?
		AND default_kind NOT IN ('MATERIALIZED', 'ALIAS')
		ORDER BY position`

	rows, err := db.QueryContext(ctx, query, tbl)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, errw(err)
		}
		names = append(names, name)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return names, nil
}
