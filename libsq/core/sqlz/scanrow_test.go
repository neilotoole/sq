package sqlz_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// scanConn is a database/sql connector, its connection, and the results of any
// query: rows rows, each with a column that holds a 1. The database driver scans
// the value itself, as pgx does.
type scanConn struct {
	queryErr, nextErr, closeErr error
	scan                        func() error
	rows                        int
}

func (c *scanConn) Connect(context.Context) (sqldriver.Conn, error) { return c, nil }
func (*scanConn) Driver() sqldriver.Driver                          { return nil }
func (*scanConn) Prepare(string) (sqldriver.Stmt, error)            { return nil, errors.New("not supported") }

func (*scanConn) Begin() (sqldriver.Tx, error) { return nil, errors.New("not supported") }
func (*scanConn) Close() error                 { return nil }

func (c *scanConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	return &scanRows{c: c}, nil
}

type scanRows struct {
	c *scanConn
	n int
}

func (*scanRows) Columns() []string            { return []string{"a"} }
func (r *scanRows) Close() error               { return r.c.closeErr }
func (*scanRows) Next([]sqldriver.Value) error { return io.EOF } // Not called.

func (r *scanRows) NextRow() error {
	if r.n++; r.n > r.c.rows {
		if r.c.nextErr != nil {
			return r.c.nextErr
		}
		return io.EOF
	}
	return nil
}

func (r *scanRows) ScanColumn(scanCtx sqldriver.ScanContext, _ int, dest any) error {
	if r.c.scan != nil {
		if err := r.c.scan(); err != nil {
			return err
		}
	}
	return sql.ConvertAssign(scanCtx, dest, int64(1))
}

// TestScan verifies ScanRow and RowsScanColumn. If the database driver panics while
// it scans, they return an error, instead of blocking in Rows.Close.
func TestScan(t *testing.T) {
	bang := errors.New("bang")
	for _, tc := range []struct {
		name       string
		conn       scanConn
		wantErr    error // For both funcs.
		wantRowErr error // For ScanRow only.
		wantPanic  bool
	}{
		{name: "one_row", conn: scanConn{rows: 1}},
		{name: "two_rows", conn: scanConn{rows: 2}},
		{name: "no_rows", wantRowErr: sql.ErrNoRows},
		{name: "query_fails", conn: scanConn{queryErr: bang}, wantErr: bang},
		{name: "next_fails", conn: scanConn{nextErr: bang}, wantErr: bang},
		{name: "scan_fails", conn: scanConn{rows: 1, scan: func() error { return bang }}, wantErr: bang},
		{name: "close_fails", conn: scanConn{rows: 1, closeErr: bang}, wantErr: bang},
		{name: "scan_panics", conn: scanConn{rows: 1, scan: func() error { panic("bug") }}, wantPanic: true},
	} {
		for _, fn := range []string{"ScanRow", "RowsScanColumn"} {
			t.Run(tc.name+"/"+fn, func(t *testing.T) {
				db := sql.OpenDB(&tc.conn)
				t.Cleanup(func() { _ = db.Close() })

				var got []int64
				done := make(chan error, 1)
				go func() {
					if fn == "ScanRow" {
						var n int64
						err := sqlz.ScanRow(t.Context(), db, "q", []any{1}, &n)
						got = append(got, n)
						done <- err
						return
					}
					rows, err := db.QueryContext(t.Context(), "q") //nolint:rowserrcheck,sqlclosecheck
					if err == nil {
						got, err = sqlz.RowsScanColumn[int64](t.Context(), rows)
					}
					done <- err
				}()
				var err error
				select {
				case err = <-done:
				case <-time.After(10 * time.Second):
					t.Fatal("timed out")
				}

				wantErr := tc.wantErr
				if fn == "ScanRow" && tc.wantRowErr != nil {
					wantErr = tc.wantRowErr
				}
				require.Equal(t, tc.wantPanic, errz.Has[*errz.PanicError](err))
				if tc.wantPanic {
					require.ErrorContains(t, err, "panic: bug")
					require.Equal(t, 1, db.Stats().InUse, "the rows can't be closed")
					return
				}
				require.Zero(t, db.Stats().InUse)
				if wantErr != nil {
					require.ErrorIs(t, err, wantErr)
					return
				}
				require.NoError(t, err)
				wantRows := tc.conn.rows
				if fn == "ScanRow" {
					wantRows = 1
				}
				require.Len(t, got, wantRows)
				for _, n := range got {
					require.EqualValues(t, 1, n)
				}
			})
		}
	}
}
