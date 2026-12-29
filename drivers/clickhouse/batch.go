package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	chv2 "github.com/ClickHouse/clickhouse-go/v2"
	chdriver "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// batchOptions returns the options of the native connection that NewBatchInsert
// opens for src.
func batchOptions(src *source.Source) (*chv2.Options, error) {
	_, opts, _, err := connLocation(src)
	return opts, err
}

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
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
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

	opts, err := batchOptions(src)
	if err != nil {
		return nil, err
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

	mungeFn := driver.DefaultInsertMungeFunc(destTbl, destColsMeta, nil)

	// Build the INSERT query for PrepareBatch using the canonical-case
	// column names from destColsMeta, not the (possibly mismatched-case)
	// destColNames input.
	wantCols := destColsMeta.Names()
	insertQuery, err := batchInsertQuery(ctx, db, destTbl, wantCols)
	if err != nil {
		lg.WarnIfCloseError(log, "Close clickhouse native conn", conn)
		return nil, err
	}

	recCh := make(chan []any, min(batchSize*8, 1024))
	errCh := make(chan error, 1)
	written := atomic.NewInt64(0)
	unconfirmed := atomic.NewInt64(0)
	newBatch := func() (chdriver.Batch, error) {
		return prepareCheckedBatch(ctx, conn, insertQuery, destTbl, wantCols)
	}

	go func() {
		r := &batchRun{
			newBatch:    newBatch,
			recCh:       recCh,
			written:     written,
			unconfirmed: unconfirmed,
			msg:         msg,
			target:      src.Handle + "." + destTbl,
			numCols:     len(destColNames),
			batchSize:   batchSize,
		}
		driver.RunBatchInsert(log, errCh, func() error { return runBatches(ctx, r) }, r.abort)

		// The writer may have finished by now, so this can only be logged.
		const closeMsg = "Close clickhouse native conn"
		lg.WarnIfError(log, closeMsg, errz.Guard(log, closeMsg, conn.Close))
	}()

	return driver.NewBatchInsert(recCh, errCh, written, mungeFn).WithUnconfirmed(unconfirmed), nil
}

// batchRun holds the inputs and counters of runBatches.
type batchRun struct {
	// newBatch returns a prepared native batch.
	newBatch func() (chdriver.Batch, error)

	// recCh delivers the records; its closing ends the insert.
	recCh <-chan []any

	// written counts the rows of the batches sent.
	written *atomic.Int64

	// unconfirmed is the row count of a batch whose outcome is unknown.
	unconfirmed *atomic.Int64

	// msg is the progress bar message, and target names the destination
	// in the log.
	msg, target string

	// numCols is the number of values in a record, and batchSize the rows
	// in a full batch.
	numCols, batchSize int

	// pending is the current batch, if it has been neither sent nor aborted.
	pending chdriver.Batch
}

// abort aborts r.pending, if any, which releases its connection. It's the cleanup
// for runBatches, however that ends.
func (r *batchRun) abort() error {
	if r.pending == nil {
		return nil
	}
	batch := r.pending
	r.pending = nil
	return errz.Wrap(batch.Abort(), "abort clickhouse batch")
}

// runBatches appends the records received on r.recCh to native batches from
// r.newBatch, sending each batch when it holds r.batchSize rows, and the
// final short batch when r.recCh is closed. It adds the rows of each sent
// batch to r.written. If a batch's Send fails, its rows may already have
// gone out, so runBatches stores the batch's row count in r.unconfirmed,
// unless the error is a clickhouse.Exception: the server rejected the
// batch, so none of its rows were written. It does the same if Send panics.
// If anything else panics, so does runBatches, but none of the current
// batch's rows were written. It returns the first error, or ctx's error when
// ctx is done. The caller must call r.abort afterward, even after a panic.
func runBatches(ctx context.Context, r *batchRun) error {
	recCh, numCols, batchSize := r.recCh, r.numCols, r.batchSize
	written, unconfirmed := r.written, r.unconfirmed
	log := lg.FromContext(ctx)
	pbar := progress.FromContext(ctx).NewUnitCounter(r.msg, "rec")
	defer pbar.Stop()

	var batch chdriver.Batch
	newBatch := func() (err error) {
		if batch, err = r.newBatch(); err == nil {
			r.pending = batch
		}
		return err
	}
	err := newBatch()
	if err != nil {
		return err
	}

	rowCount := 0

	// send sends batch, and records the outcome.
	send := func(final bool) error {
		r.pending = nil // Send releases the connection, even if it fails.
		if sendErr := errz.Guard(log, "clickhouse batch send", batch.Send); sendErr != nil {
			if _, rejected := errors.AsType[*chv2.Exception](sendErr); !rejected {
				unconfirmed.Store(int64(rowCount))
			}
			if final {
				return errz.Wrapf(sendErr, "clickhouse batch send (final)")
			}
			return errz.Wrapf(sendErr, "clickhouse batch send")
		}
		written.Add(int64(rowCount))
		pbar.Incr(rowCount)
		rowCount = 0
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case rec, ok := <-recCh:
			if !ok {
				// Channel closed: send any remaining rows.
				if rowCount > 0 {
					if err = send(true); err != nil {
						return err
					}
				}

				log.Debug("ClickHouse batch insert complete",
					lga.Target, r.target, lga.Count, written.Load())
				return nil
			}

			if len(rec) != numCols {
				return errz.Errorf("clickhouse batch insert: record should have %d values but found %d",
					numCols, len(rec))
			}

			if err = batch.Append(rec...); err != nil {
				return errz.Wrapf(err, "clickhouse batch append")
			}
			rowCount++

			if rowCount == batchSize {
				if err = send(false); err != nil {
					return err
				}

				if err = newBatch(); err != nil {
					return err
				}
			}
		}
	}
}

// batchInsertQuery returns the INSERT statement passed to clickhouse-go's
// PrepareBatch for inserting cols into tbl.
//
// clickhouse-go reads the column names back out of the statement's column
// list, without decoding escapes, and requires them to match the names the
// server reports. ClickHouse decodes backslash escapes inside a quoted
// identifier (see enquoteClickHouse), while clickhouse-go only strips the
// backticks. So each name in the list is spelled as follows:
//
//   - A name with no backslash or backtick is quoted with enquoteClickHouse.
//   - A name with a backslash but no backtick is spelled with its backslashes
//     as-is, if the server reads that spelling back as the same name (see
//     backslashSpellingOK). This holds when every backslash starts a sequence
//     that ClickHouse doesn't decode, such as \q.
//   - Any other name can't be spelled so that both agree.
//
// Even when every name can be spelled, clickhouse-go can't find the list if
// the parentheses in the names don't suit its parsing (see parenListBreak)
// or a name looks like a SETTINGS clause (see settingsListBreak).
//
// If the list can't be used, the statement omits it, which is possible only
// when cols are all of tbl's insertable columns (see
// getInsertableColumnNames), in table order. Otherwise an error is returned.
// In either case the caller must check each prepared batch's columns with
// checkBatchColumns.
func batchInsertQuery(ctx context.Context, db sqlz.DB, tbl string, cols []string) (string, error) {
	tblQuoted := enquoteClickHouse(tbl)
	quotedCols := make([]string, len(cols))
	bad := -1
	for i, col := range cols {
		switch {
		case !strings.ContainsAny(col, "`\\"):
			quotedCols[i] = enquoteClickHouse(col)
		case !strings.Contains(col, "`") && backslashSpellingOK(ctx, db, col):
			quotedCols[i] = "`" + col + "`"
		default:
			if bad < 0 {
				bad = i
			}
		}
	}
	if bad < 0 {
		bad = parenListBreak(quotedCols)
	}
	if bad < 0 {
		bad = settingsListBreak(tblQuoted, quotedCols)
	}
	if bad < 0 {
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
		"clickhouse: insert into %q: column name %q can't be used in a partial or reordered"+
			" column list for a batch insert",
		tbl, cols[bad],
	)
}

// clickhouse-go v2.52.0 looks for a trailing SETTINGS clause before
// extracting the column list. The closing backtick supplies the required
// text after '=', even when the name ends there.
var insertSettings = regexp.MustCompile(`(?i)\bSETTINGS\s+\w+\s*=`)

// settingsListBreak returns the index of the column that clickhouse-go
// would mistake for a SETTINGS clause, or -1. It checks only the first
// match in the statement, even if that match fails its keyword boundary
// check. A match in the table name therefore masks all column matches.
func settingsListBreak(quotedTable string, quotedCols []string) int {
	if insertSettings.MatchString(quotedTable) {
		return -1
	}
	for i, col := range quotedCols {
		if loc := insertSettings.FindStringIndex(col); loc != nil {
			// The opening backtick guarantees a byte before SETTINGS.
			start := loc[0]
			const keyword = "SETTINGS"
			if strings.IndexByte(" \t\r\n\v\f;)", col[start-1]) >= 0 &&
				strings.EqualFold(col[start:start+len(keyword)], keyword) {
				return i
			}
			return -1
		}
	}
	return -1
}

// parenListBreak returns -1 if clickhouse-go (v2.51.0) finds the column list
// of a batch INSERT statement whose list holds quotedCols, joined with ", ",
// as far as the parentheses in the names go. Otherwise it returns the index of
// the name that breaks the list.
//
// clickhouse-go finds the list with regular expressions that aren't
// quote-aware: the list ends at the first ")" outside a pair of parentheses
// nested one level deep, and starts at the last "(" that follows whitespace.
// So the parentheses must balance and nest at most one level deep across the
// whole list, and no "(" may follow whitespace. A "(" in one name can pair with
// a ")" in a later one. So count(x), and open( followed by close), pass, while
// col)q, f((x)) and f (x) don't. See #1501.
func parenListBreak(quotedCols []string) int {
	depth := 0
	opener := -1 // Index of the name holding the unmatched "(", if any.
	for i, quoted := range quotedCols {
		for j := 0; j < len(quoted); j++ {
			switch quoted[j] {
			case '(':
				// The first byte of a quoted name is a backtick, so j > 0 here.
				// Go's regexp \s matches only these ASCII whitespace bytes.
				if strings.IndexByte(" \t\n\f\r", quoted[j-1]) >= 0 {
					return i
				}
				depth++
				if depth > 1 {
					return i
				}
				opener = i
			case ')':
				depth--
				if depth < 0 {
					return i
				}
			}
		}
	}
	if depth != 0 {
		return opener
	}
	return -1
}

// backslashSpellingOK reports whether the server reads the identifier col,
// backtick-quoted with its backslashes left as-is, back as col. It asks the
// server rather than reimplementing ClickHouse's escape rules, which vary by
// version. Any error, such as the syntax error from a trailing backslash
// escaping the closing backtick, is reported as false.
func backslashSpellingOK(ctx context.Context, db sqlz.DB, col string) bool {
	rows, err := db.QueryContext(ctx, "SELECT 1 AS `"+col+"` LIMIT 0")
	if err != nil {
		return false
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	names, err := rows.Columns()
	return err == nil && len(names) == 1 && names[0] == col
}

// prepareCheckedBatch prepares a batch for insertQuery on conn, and checks its
// columns with checkBatchColumns. If the check fails, the batch is aborted.
func prepareCheckedBatch(ctx context.Context, conn chdriver.Conn, insertQuery, tbl string,
	wantCols []string,
) (chdriver.Batch, error) {
	batch, err := conn.PrepareBatch(ctx, insertQuery)
	if err != nil {
		return nil, errz.Wrapf(err, "prepare clickhouse batch")
	}
	if err = checkBatchColumns(tbl, batch, wantCols); err != nil {
		lg.WarnIfFuncError(lg.FromContext(ctx), "Abort clickhouse batch", batch.Abort)
		return nil, err
	}
	return batch, nil
}

// checkBatchColumns returns an error unless the prepared batch's columns are
// wantCols, in order. When the INSERT omits its column list, the batch's
// columns are whatever the table has when the batch is prepared, so a
// concurrent ALTER could otherwise put values in the wrong columns.
func checkBatchColumns(tbl string, batch chdriver.Batch, wantCols []string) error {
	cols := batch.Columns()
	gotCols := make([]string, len(cols))
	for i, col := range cols {
		gotCols[i] = col.Name()
	}
	return compareBatchColumns(tbl, gotCols, wantCols)
}

// compareBatchColumns returns an error unless gotCols equals wantCols. See
// checkBatchColumns.
func compareBatchColumns(tbl string, gotCols, wantCols []string) error {
	if slices.Equal(gotCols, wantCols) {
		return nil
	}
	return errz.Errorf("clickhouse: insert into %q: batch columns %q don't match insert columns %q",
		tbl, gotCols, wantCols)
}

// getInsertableColumnNames returns the names of tbl's columns that an INSERT
// without a column list fills, in table order: ordinary and DEFAULT columns.
// MATERIALIZED, ALIAS and EPHEMERAL columns are left out of such an INSERT, as
// would be any other kind ClickHouse adds.
func getInsertableColumnNames(ctx context.Context, db sqlz.DB, tbl string) ([]string, error) {
	const query = `SELECT name FROM system.columns
		WHERE database = currentDatabase() AND table = ?
		AND default_kind IN ('', 'DEFAULT')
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
