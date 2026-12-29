package duckdb

import (
	"context"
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

// quietLog is the log for the tests of a nil dereference. Its message starts with
// "runtime error:", and if that's in the output of a test, even one that passes,
// tparse, which CI uses, reports a panic.
var quietLog = lg.Discard()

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
			// The inserter has no Appender, so the panic is in appendChunk, inside
			// conn.Raw. There's another in close.
			name: "append_chunk", convert: convertSame[int64],
			wantErr: "duckdb: append rows: panic: ",
		},
		{
			name: "convert_chunk", convert: func(any) (sqldriver.Value, bool) { panic("bug") },
			wantErr: "batch insert: panic: bug",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := lg.NewContext(t.Context(), quietLog)
			db, err := sql.Open("duckdb", "")
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			_, err = db.ExecContext(ctx, "CREATE TABLE t (n INTEGER)")
			require.NoError(t, err)
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			tx, err := conn.BeginTx(ctx, nil)
			require.NoError(t, err)

			bi := &appendInserter{
				conn: conn, db: tx, tbl: "t", cols: []string{"n"},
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

// nilConnector returns a nil DuckDB connection, which panics if it's used.
type nilConnector struct{}

func (nilConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return (*duckdbdriver.Conn)(nil), nil
}

func (nilConnector) Driver() sqldriver.Driver { return nil }

// TestNewAppender_Panic verifies that a panic while creating an Appender is an
// error.
func TestNewAppender_Panic(t *testing.T) {
	db := sql.OpenDB(nilConnector{}) // Closing it would panic too.
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)

	within(t, func() { _, err = newAppender(quietLog, conn, tablefq.New("t"), []string{"n"}) })
	require.ErrorContains(t, err, "duckdb: create appender: panic: ")
	require.True(t, errz.Has[*errz.PanicError](err))
	require.NoError(t, conn.Close())
	require.Zero(t, db.Stats().InUse)
}

// TestNewBatchInsert_AppenderPanics verifies that NewBatchInsert returns an error
// if creating the Appender panics. For any other error, it uses INSERT instead, but
// the connection may be in a bad state after a panic.
func TestNewBatchInsert_AppenderPanics(t *testing.T) {
	ctx := lg.NewContext(t.Context(), quietLog)
	db, err := sql.Open("duckdb", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	good, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = good.Close() })
	_, err = good.ExecContext(ctx, "CREATE TABLE t (n INTEGER)")
	require.NoError(t, err)
	bad, err := sql.OpenDB(nilConnector{}).Conn(ctx) // Closing the DB would panic too.
	require.NoError(t, err)

	// NewBatchInsert reads the table's columns with good, and INSERT would use it
	// too. Only the Appender uses bad.
	bi, err := (&driveri{log: quietLog}).NewBatchInsert(ctx, "test", bad, good, nil, "t", []string{"n"})
	require.Nil(t, bi)
	require.ErrorContains(t, err, "duckdb: create appender: panic: ")
	require.True(t, errz.Has[*errz.PanicError](err))
	require.NoError(t, bad.Close())
}
