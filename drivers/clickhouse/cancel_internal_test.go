package clickhouse

import (
	"context"
	sqldriver "database/sql/driver"
	"io"
	"testing"
	"time"

	chv2 "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestConn_Canceled verifies the error of a statement that ends after its context was canceled.
func TestConn_Canceled(t *testing.T) {
	const insert, sel = "INSERT INTO a SELECT 1", "SELECT 1"
	exception := &chv2.Exception{Code: 241, Message: "memory limit exceeded"}

	testCases := []struct {
		name  string
		query string

		// err is the error of clickhouse-go.
		err error

		// live is true if the context isn't canceled.
		live bool

		wantUnknown bool
	}{
		{name: "write", query: insert, err: context.Canceled, wantUnknown: true},
		{name: "write_conn_lost", query: insert, err: io.ErrUnexpectedEOF, wantUnknown: true},
		// The server keeps what it wrote before the error.
		{name: "write_exception", query: insert, err: exception, wantUnknown: true},
		{name: "write_not_sent", query: insert, err: sqldriver.ErrBadConn},
		{name: "write_completes", query: insert},
		{name: "write_not_canceled", query: insert, err: exception, live: true},
		{name: "read", query: sel, err: context.Canceled},
		{name: "read_exception", query: sel, err: exception},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := &conn{stubConn{fn: func() error {
				if !tc.live {
					cancel()
				}
				return tc.err
			}}}

			_, execErr := c.ExecContext(ctx, tc.query, nil)
			_, queryErr := c.QueryContext(ctx, tc.query, nil)
			for _, err := range []error{execErr, queryErr} {
				require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
				if tc.wantUnknown {
					require.ErrorIs(t, err, context.Canceled)
					continue
				}
				require.Equal(t, tc.err, err)
			}
		})
	}
}

// stubConn is an implConn whose statements call fn.
type stubConn struct {
	implConn
	fn func() error
}

// ExecContext implements sqldriver.ExecerContext.
func (c stubConn) ExecContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Result, error) {
	return sqldriver.RowsAffected(0), c.fn()
}

// QueryContext implements sqldriver.QueryerContext.
func (c stubConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return nil, c.fn()
}

// TestConn_Timeout verifies that a write that timed out isn't reported as canceled.
func TestConn_Timeout(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	c := &conn{stubConn{fn: ctx.Err}}

	_, execErr := c.ExecContext(ctx, "INSERT INTO a SELECT 1", nil)
	_, queryErr := c.QueryContext(ctx, "INSERT INTO a SELECT 1", nil)
	for _, err := range []error{execErr, queryErr} {
		require.Equal(t, context.DeadlineExceeded, err)
	}
}

func TestMayWrite(t *testing.T) {
	testCases := map[string]bool{
		"":                               false,
		"SELECT 1":                       false,
		"/* a */ select 1":               false,
		"(SELECT 1)":                     false,
		"FROM a SELECT b":                false,
		"WITH 1 AS insert SELECT insert": false,
		"EXECUTE AS a SELECT 1":          false,
		"SHOW TABLES":                    false,
		"DESCRIBE TABLE a":               false,
		"DESC a":                         false,
		"EXISTS TABLE a":                 false,
		"EXPLAIN SELECT 1":               false,
		"CHECK TABLE a":                  false,
		"WATCH a":                        false,
		"BEGIN TRANSACTION":              false,
		"ROLLBACK":                       false,
		"COMMIT":                         true,
		"SET DEFAULT ROLE a TO b":        true,
		"SET a = 1 PARALLEL WITH INSERT INTO b SELECT 1": true,
		"USE a PARALLEL WITH INSERT INTO b SELECT 1":     true,
		"WITH a.select AS b INSERT INTO c SELECT b":      true,
		"INSERT INTO a SELECT 1":                         true,
		"-- a\ninsert into a select 1":                   true,
		"WITH 1 AS b INSERT INTO a SELECT b":             true,
		"EXECUTE AS a INSERT INTO b SELECT 1":            true,
		"CREATE TABLE a ENGINE = Memory AS b":            true,
		"ALTER TABLE a UPDATE b = 1 WHERE 1":             true,
		"DELETE FROM a WHERE 1":                          true,
		"TRUNCATE TABLE a":                               true,
		"OPTIMIZE TABLE a FINAL":                         true,
		"RESTORE TABLE a FROM Disk('b', 'c')":            true,
		"/* a comment with no ending":                    true,
		"INSERT INTO a FORMAT CSV 'no ending":            true,
		// What follows the verb isn't read.
		"SELECT 1 /* a comment with no ending": false,
	}
	d := &driveri{}
	for query, want := range testCases {
		t.Run(query, func(t *testing.T) {
			require.Equal(t, want, mayWrite(query))
			require.Equal(t, want, d.QueryMayWrite(query, true))
			require.False(t, d.QueryMayWrite(query, false))
		})
	}
}
