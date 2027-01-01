package bigquery

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"reflect"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/iterator"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// rows implements driver.Rows for the result of a query.
type rows struct {
	// ctx is the query's context, since Next has none of its own.
	ctx       context.Context
	connector *connector

	// job is the query's job. It can be nil.
	job *bigquery.Job

	// next returns the next row, or iterator.Done.
	next func() ([]bigquery.Value, error)

	// peeked holds the row that was read ahead, until Next returns it.
	peeked *peekedRow
	schema bigquery.Schema

	// ended is true if there's nothing left to cancel: every row has been read,
	// or the query has been canceled.
	ended bool
}

// peekedRow is the result of a call of rows.next.
type peekedRow struct {
	err error
	row []bigquery.Value
}

var (
	_ sqldriver.Rows                           = (*rows)(nil)
	_ sqldriver.RowsColumnTypeDatabaseTypeName = (*rows)(nil)
	_ sqldriver.RowsColumnTypeNullable         = (*rows)(nil)
	_ sqldriver.RowsColumnTypePrecisionScale   = (*rows)(nil)
	_ sqldriver.RowsColumnTypeScanType         = (*rows)(nil)
)

// newRows returns the rows of it. It reads one row ahead, because the client
// may know the schema only then, and database/sql wants it before any rows. If
// the client would get some of the values wrong, the rows are read again from
// the start, without the client's conversion.
func newRows(ctx context.Context, c *connector, it *bigquery.RowIterator) (*rows, error) {
	r := &rows{ctx: ctx, connector: c, job: it.SourceJob()}
	r.next = func() ([]bigquery.Value, error) {
		var row []bigquery.Value
		err := it.Next(&row)
		return row, err
	}

	var clientErr error
	if !needsRawRead(it.Schema) {
		r.peek()
		r.schema = it.Schema
		clientErr = r.peeked.err
		switch {
		case errors.Is(clientErr, iterator.Done), clientErr == nil && !needsRawRead(it.Schema):
			return r, nil
		case clientErr != nil && (it.Schema != nil || !isConversionError(clientErr)):
			return nil, r.fail(clientErr)
		}
		// Either the rows must be read again, or the client failed to convert
		// the first page, and so doesn't know the schema. The raw rows' schema
		// says whether that's why.
	}

	if r.job == nil {
		return nil, r.fail(errz.Append(clientErr, errz.New("bigquery: the query's result can't be read again")))
	}
	raw, err := newRawReader(ctx, c, r.job)
	if clientErr != nil && (err != nil || !needsRawRead(raw.schema)) {
		return nil, r.fail(clientErr)
	}
	if err != nil {
		return nil, r.fail(err)
	}

	r.schema, r.next = raw.schema, raw.next
	r.peek()
	if err = r.peeked.err; err != nil && !errors.Is(err, iterator.Done) {
		return nil, r.fail(err)
	}
	return r, nil
}

// isConversionError returns true if err, from the client's row iterator, may
// be a failure to convert a value. The client has no type for that.
func isConversionError(err error) bool {
	return err != nil && !errors.Is(err, iterator.Done) && httpCode(err) == 0 && !errz.IsErrContext(err)
}

// peek reads a row ahead.
func (r *rows) peek() {
	row, err := r.next()
	r.peeked = &peekedRow{row: row, err: err}
	if errors.Is(err, iterator.Done) {
		r.ended = true
	}
}

// fail returns the error to report for err. If the context is done, fail
// cancels the query's job, and returns the context's error.
func (r *rows) fail(err error) error {
	if r.ctx.Err() == nil {
		return errw(err)
	}
	r.cancel()
	return errz.Err(r.ctx.Err())
}

// cancel cancels the query's job, unless the rows have ended.
func (r *rows) cancel() {
	if r.ended {
		return
	}
	r.ended = true
	if r.job != nil {
		r.connector.cancelKnownQuery(r.ctx, r.job)
	}
}

// Columns implements driver.Rows. The name of a column whose alias was encoded
// is the original alias.
func (r *rows) Columns() []string {
	names := make([]string, len(r.schema))
	for i, f := range r.schema {
		names[i] = decodeName(f.Name)
	}
	return names
}

// Close implements driver.Rows. If the context is done, and there may be more
// rows, it cancels the query's job. The sql.Rows never calls Close and Next at
// the same time.
func (r *rows) Close() error {
	if r.ctx.Err() != nil {
		r.cancel()
	}
	return nil
}

// Next implements driver.Rows.
func (r *rows) Next(dest []sqldriver.Value) error {
	if err := r.ctx.Err(); err != nil {
		return r.fail(err)
	}
	if r.peeked == nil {
		r.peek()
	}
	row, err := r.peeked.row, r.peeked.err
	r.peeked = nil

	switch {
	case errors.Is(err, iterator.Done):
		return io.EOF
	case err != nil:
		return r.fail(err)
	case len(row) != len(r.schema):
		return errz.Errorf("bigquery: row has %d values for %d columns", len(row), len(r.schema))
	}
	for i, f := range r.schema {
		if dest[i], err = toDriverValue(f, row[i]); err != nil {
			return err
		}
	}
	return nil
}

// ColumnTypeDatabaseTypeName implements driver.RowsColumnTypeDatabaseTypeName.
func (r *rows) ColumnTypeDatabaseTypeName(i int) string { return typeName(r.schema[i]) }

// ColumnTypeNullable implements driver.RowsColumnTypeNullable.
func (r *rows) ColumnTypeNullable(i int) (nullable, ok bool) { return !r.schema[i].Required, true }

// ColumnTypePrecisionScale implements driver.RowsColumnTypePrecisionScale.
func (r *rows) ColumnTypePrecisionScale(i int) (precision, scale int64, ok bool) {
	f := r.schema[i]
	return f.Precision, f.Scale, f.Precision > 0
}

// ColumnTypeScanType implements driver.RowsColumnTypeScanType.
func (r *rows) ColumnTypeScanType(i int) reflect.Type {
	return scanType(kindFromTypeName(typeName(r.schema[i])))
}
