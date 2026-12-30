package duckdb

import (
	"database/sql"
	sqldriver "database/sql/driver"
	"testing"
	"time"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
)

// The panics in these tests are calls to panic, and not a nil dereference: on
// Windows, recovering from that can crash the test binary, because of a Go bug
// (https://github.com/golang/go/issues/81238).

// within fails the test if fn doesn't return within 10s.
func within(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
	}
}

// TestAppendInserter_Panic verifies that a panic while the Appender is in use is
// reported as an error, and that the tx can then be rolled back. If the panic
// reached conn.Raw, that would block until the tx ended, which it never did.
func TestAppendInserter_Panic(t *testing.T) {
	testCases := []struct {
		name    string
		convert appendConverter
		wantErr string
	}{
		{
			// This panics inside conn.Raw.
			name: "append_chunk", convert: func(any) (sqldriver.Value, bool) { return panicValue{}, true },
			wantErr: "duckdb: append rows: panic: bug",
		},
		{
			name: "convert_chunk", convert: func(any) (sqldriver.Value, bool) { panic("bug") },
			wantErr: "batch insert: panic: bug",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := lg.NewContext(t.Context(), lg.Discard())
			db, err := sql.Open("duckdb", "")
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			_, err = db.ExecContext(ctx, "CREATE TABLE t (n INTEGER)")
			require.NoError(t, err)
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			tx, err := conn.BeginTx(ctx, nil)
			require.NoError(t, err)

			appender, err := newAppender(lg.Discard(), conn, tablefq.New("t"), []string{"n"})
			require.NoError(t, err)
			bi := &appendInserter{
				appender: appender,
				conn:     conn, db: tx, tbl: "t", cols: []string{"n"},
				converters: []appendConverter{tc.convert},
				written:    atomic.NewInt64(0),
			}
			recCh, errCh := make(chan []any, 1), make(chan error, 1)
			recCh <- []any{int64(1)}
			close(recCh)
			go driver.RunBatchInsert(lg.FromContext(ctx), errCh,
				func() error { return bi.run(ctx, "test", recCh) },
				func() error { return bi.close(lg.FromContext(ctx)) })

			within(t, func() { err = <-errCh })
			require.ErrorContains(t, err, tc.wantErr)
			require.True(t, errz.Has[*errz.PanicError](err))
			require.Zero(t, bi.written.Load())
			within(t, func() { err = errz.Combine(tx.Rollback(), conn.Close()) })
			require.NoError(t, err)
			require.Zero(t, db.Stats().InUse)
		})
	}
}

// panicValue is a value that panics when the Appender reads it.
type panicValue struct{}

func (panicValue) Value() (sqldriver.Value, error) { panic("bug") }

// TestNewBatchInsert_AppenderPanics verifies that NewBatchInsert returns an error
// if creating the Appender panics. For any other error, it uses INSERT instead, but
// the connection may be in a bad state after a panic.
func TestNewBatchInsert_AppenderPanics(t *testing.T) {
	createAppender = func(sqldriver.Conn, string, string, string, []string) (*duckdbdriver.Appender, error) {
		panic("bug")
	}
	t.Cleanup(func() { createAppender = duckdbdriver.NewAppenderWithColumns })

	ctx := lg.NewContext(t.Context(), lg.Discard())
	db, err := sql.Open("duckdb", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, "CREATE TABLE t (n INTEGER)")
	require.NoError(t, err)
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)

	var bi *driver.BatchInsert
	within(t, func() {
		bi, err = (&driveri{log: lg.Discard()}).NewBatchInsert(ctx, "test", conn, tx, nil, "t", []string{"n"})
	})
	require.Nil(t, bi)
	require.ErrorContains(t, err, "duckdb: create appender: panic: bug")
	require.True(t, errz.Has[*errz.PanicError](err))
	within(t, func() { err = errz.Combine(tx.Rollback(), conn.Close()) })
	require.NoError(t, err)
	require.Zero(t, db.Stats().InUse)
}
