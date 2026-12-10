package libsq_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// panicGrip wraps a driver.Grip, and returns a SQLDriver whose
// NewRecordFunc panics with val when it converts row number panicRow
// (1-based).
type panicGrip struct {
	driver.Grip
	panicRow int
	val      any
}

func (g panicGrip) SQLDriver() driver.SQLDriver {
	return panicDriver{SQLDriver: g.Grip.SQLDriver(), panicRow: g.panicRow, val: g.val}
}

// panicDriver wraps a driver.SQLDriver, and returns a NewRecordFunc that
// panics with val when it converts row number panicRow (1-based).
type panicDriver struct {
	driver.SQLDriver
	panicRow int
	val      any
}

func (d panicDriver) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, hints map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	recMeta, newRecFn, err := d.SQLDriver.RecordMeta(ctx, colTypes, hints)
	if err != nil {
		return nil, nil, err
	}

	var n int
	return recMeta, func(row []any) (record.Record, error) {
		n++
		if n == d.panicRow {
			panic(d.val)
		}
		return newRecFn(row)
	}, nil
}

// TestQuerySQL_RecordFuncPanic verifies that a panic in a driver's
// NewRecordFunc fails the query with an error, and doesn't crash sq (gh1684).
func TestQuerySQL_RecordFuncPanic(t *testing.T) {
	testCases := []struct {
		name     string
		panicRow int
		val      any
		wantMsg  string
	}{
		{"row1/string", 1, "conversion bug", "conversion bug"},
		{"row2/string", 2, "conversion bug", "conversion bug"},
		{"row1/error", 1, errors.New("conversion bug"), "conversion bug"},
		{"row2/error", 2, errors.New("conversion bug"), "conversion bug"},
		// The panic value is formatted, not wrapped, so a panic with
		// context.Canceled doesn't read as a canceled query.
		{"row2/canceled", 2, context.Canceled, "context canceled"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Duck)
			grip := panicGrip{Grip: th.Open(src), panicRow: tc.panicRow, val: tc.val}

			sink := &testh.RecordSink{}
			recw := output.NewRecordWriterAdapter(th.Context, sink)
			err := libsq.QuerySQL(th.Context, grip, nil, recw, nil, "SELECT * FROM actor ORDER BY actor_id")
			require.Error(t, err)
			require.Contains(t, err.Error(), "query against "+sakila.Duck+": convert row: panic: "+tc.wantMsg)
			require.False(t, errors.Is(err, context.Canceled))
		})
	}
}

// TestQuerySQL_RecordFuncPanicNil verifies that panic(nil) in a driver's
// NewRecordFunc also fails the query. With GODEBUG=panicnil=1, recover returns
// nil for panic(nil), and the query must not treat the unfinished conversion
// as success (gh1684).
func TestQuerySQL_RecordFuncPanicNil(t *testing.T) {
	t.Setenv("GODEBUG", "panicnil=1")

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	grip := panicGrip{Grip: th.Open(src), panicRow: 2, val: nil}

	sink := &testh.RecordSink{}
	recw := output.NewRecordWriterAdapter(th.Context, sink)
	err := libsq.QuerySQL(th.Context, grip, nil, recw, nil, "SELECT * FROM actor ORDER BY actor_id")
	require.Error(t, err)
	require.Contains(t, err.Error(), "query against "+sakila.Duck+": convert row: did not finish")
}

// panicNextConnector is a database/sql connector whose rows panic with val
// in Rows.Next on row number panicRow (1-based). Each query returns up to
// three rows, with one column.
type panicNextConnector struct {
	val      any
	panicRow int
}

func (c panicNextConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return panicNextConn(c), nil
}

func (c panicNextConnector) Driver() sqldriver.Driver {
	return nil
}

type panicNextConn panicNextConnector

func (c panicNextConn) Prepare(string) (sqldriver.Stmt, error) {
	return nil, errors.New("not supported")
}

func (c panicNextConn) Close() error {
	return nil
}

func (c panicNextConn) Begin() (sqldriver.Tx, error) {
	return nil, errors.New("not supported")
}

func (c panicNextConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return &panicNextRows{panicRow: c.panicRow, val: c.val}, nil
}

type panicNextRows struct {
	val      any
	panicRow int
	n        int
}

func (r *panicNextRows) Columns() []string {
	return []string{"a"}
}

func (r *panicNextRows) Close() error {
	return nil
}

func (r *panicNextRows) Next(dest []sqldriver.Value) error {
	r.n++
	if r.n == r.panicRow {
		panic(r.val)
	}
	if r.n > 3 {
		return io.EOF
	}
	dest[0] = int64(r.n)
	return nil
}

// TestQuerySQL_RowsNextPanic verifies that a panic in the database driver's
// Rows.Next fails the query with an error, and doesn't crash sq. The
// ClickHouse driver panics there on some column types (gh1750).
func TestQuerySQL_RowsNextPanic(t *testing.T) {
	testCases := []struct {
		name     string
		panicRow int
	}{
		// Row 1 is read before the RecordWriter is opened, and row 2 after.
		{"row1", 1},
		{"row2", 2},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Duck)
			db := sql.OpenDB(panicNextConnector{panicRow: tc.panicRow, val: "read bug"})
			t.Cleanup(func() { _ = db.Close() })

			sink := &testh.RecordSink{}
			recw := output.NewRecordWriterAdapter(th.Context, sink)
			err := libsq.QuerySQL(th.Context, th.Open(src), db, recw, nil, "SELECT a")
			require.Error(t, err)
			require.Contains(t, err.Error(), "query against "+sakila.Duck+": read row: panic: read bug")
		})
	}
}
