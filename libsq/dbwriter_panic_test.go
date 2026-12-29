package libsq_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// panicWriteMsg is the start of the error for a panic in the goroutine of a
// DBWriter that writes to noTxTbl of a stubGrip.
const panicWriteMsg = "insert into @stub." + noTxTbl + ": write records: "

// TestDBWriter_Panic verifies that a panic in the writer goroutine fails the
// write with an error that's reported once, stops the source, and releases the
// connection. With transactions, the tx is rolled back. Previously, Wait never
// returned, because closing the connection waited for the tx to end.
func TestDBWriter_Panic(t *testing.T) {
	const (
		numRecs     = 300 // Batches of 100 rows.
		panicAt     = 250
		wantWritten = 200 // Rows written before the panic.
	)

	testCases := []struct {
		name      string
		panicFn   func()
		wantMsg   string
		txSupport dialect.TxSupport
	}{
		{"tx/string", func() { panic("munge bug") }, "panic: munge bug", dialect.TxFull},
		{"tx/error", func() { panic(errors.New("munge bug")) }, "panic: munge bug", dialect.TxFull},
		// The panic value is formatted, not wrapped, so a panic with
		// context.Canceled doesn't read as a canceled write.
		{"tx/canceled", func() { panic(context.Canceled) }, "panic: context canceled", dialect.TxFull},
		{"no_tx/string", func() { panic("munge bug") }, "panic: munge bug", dialect.TxNone},
		{"no_tx/canceled", func() { panic(context.Canceled) }, "panic: context canceled", dialect.TxNone},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var grip *stubGrip
			var drvr *fakeSQLDriver
			if tc.txSupport == dialect.TxFull {
				grip = newStubGrip(t)
				drvr = newFakeSQLDriver(t, dialect.TxFull, 200)
				grip.sqlDriver = drvr
			} else {
				grip, drvr, _ = newNoTxGrip(t, 200)
			}
			createNoTxTable(t, grip.db)
			drvr.mungeFailAt = panicAt
			drvr.mungePanic = func() {
				// Let the two full batches finish. Interrupting one can add
				// SQLite's "cannot rollback" error to the panic's.
				for start := time.Now(); time.Since(start) < 10*time.Second; time.Sleep(time.Millisecond) {
					if drvr.bi.Acknowledged() == wantWritten {
						break
					}
				}
				tc.panicFn()
			}

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			ctx, logBuf := logCapture(ctx)

			w := libsq.NewDBWriter("test", grip, noTxTbl, numRecs)
			recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
			require.NoError(t, err)
			for i := range numRecs {
				recCh <- noTxRecord(i) // recCh has room for every record.
			}

			// The writer stops the source, which may be blocked, without
			// waiting for recCh to close.
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Second):
				t.Fatal("the writer didn't cancel the source")
			}

			_, err = waitWithin(t, w, 10*time.Second)
			require.ErrorContains(t, err, panicWriteMsg+tc.wantMsg)
			require.False(t, errors.Is(err, context.Canceled))
			stacks := errz.Stacks(err)
			require.NotEmpty(t, stacks)
			require.Contains(t, fmt.Sprintf("%+v", stacks[len(stacks)-1].Frames), "TestDBWriter_Panic",
				"the stack trace must include the frames that panicked")
			require.Contains(t, logBuf.String(), "Recovered from panic")
			require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")

			var gotErrs []error
			for chErr := range errCh {
				gotErrs = append(gotErrs, chErr)
			}
			require.Len(t, gotErrs, 1)

			if tc.txSupport == dialect.TxFull {
				require.Zero(t, rowCount(t, grip.db), "the tx must be rolled back")
				return
			}
			var partial *libsq.PartialWriteError
			require.ErrorAs(t, err, &partial)
			require.EqualValues(t, wantWritten, partial.Written)
			require.EqualValues(t, wantWritten, rowCount(t, grip.db))
		})
	}
}

// TestDBWriter_PanicNil verifies that panic(nil), for which recover returns nil
// with GODEBUG=panicnil=1, also fails the write.
func TestDBWriter_PanicNil(t *testing.T) {
	t.Setenv("GODEBUG", "panicnil=1")

	grip := newStubGrip(t)
	createNoTxTable(t, grip.db)
	drvr := newFakeSQLDriver(t, dialect.TxFull, 200)
	drvr.mungePanic, drvr.mungeFailAt = func() { panic(nil) }, 1
	grip.sqlDriver = drvr

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	w := libsq.NewDBWriter("test", grip, noTxTbl, 1)
	recCh, _, err := w.Open(ctx, cancel, noTxRecMeta())
	require.NoError(t, err)
	recCh <- noTxRecord(0)
	close(recCh)

	_, err = waitWithin(t, w, 10*time.Second)
	require.ErrorContains(t, err, panicWriteMsg+"did not finish")
	require.Zero(t, rowCount(t, grip.db))
	require.Zero(t, grip.db.Stats().InUse)
}

// TestQuerySQL_DBWriterPanic verifies that QuerySQL returns the error for a
// panic in a DBWriter, rather than the cancellation that follows, while the
// query still has rows to send.
func TestQuerySQL_DBWriterPanic(t *testing.T) {
	th := testh.New(t)
	grip := newStubGrip(t)
	createNoTxTable(t, grip.db)
	drvr := newFakeSQLDriver(t, dialect.TxFull, 200)
	drvr.mungePanic, drvr.mungeFailAt = func() { panic("munge bug") }, 2
	grip.sqlDriver = drvr

	w := libsq.NewDBWriter("test", grip, noTxTbl, 0)
	done := make(chan error, 1)
	go func() {
		done <- libsq.QuerySQL(th.Context, th.Open(th.Source(sakila.SL3)), nil, w, nil,
			"WITH RECURSIVE c(id) AS (SELECT 1 UNION ALL SELECT id + 1 FROM c) SELECT id, 'x' AS v FROM c")
	}()

	select {
	case err := <-done:
		require.ErrorContains(t, err, panicWriteMsg+"panic: munge bug")
	case <-time.After(10 * time.Second):
		t.Fatal("QuerySQL didn't return")
	}

	_, err := waitWithin(t, w, 10*time.Second)
	require.ErrorContains(t, err, panicWriteMsg+"panic: munge bug")
	require.Zero(t, rowCount(t, grip.db))
	require.Zero(t, grip.db.Stats().InUse)
}

// panicAlterDriver panics instead of altering a table.
type panicAlterDriver struct {
	driver.SQLDriver
}

func (panicAlterDriver) AlterTableColumnKinds(context.Context, sqlz.DB, string, []string, []kind.Kind) error {
	panic("alter bug")
}

// TestIngestWriter_Panic verifies that ingest fails with an error if widening a
// column panics, as in #2502.
func TestIngestWriter_Panic(t *testing.T) {
	ctx, drvr, db := newIngestDB(t)
	grip := &stubGrip{db: db, sqlDriver: panicAlterDriver{SQLDriver: drvr}}
	tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
	require.NoError(t, drvr.CreateTable(ctx, db, tbl))

	done := make(chan error, 1)
	go func() {
		_, err := writeIngestRows(t, ctx, grip, tbl, []record.Record{{"1"}, {"word"}, {"2"}})
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorContains(t, err, "insert into @stub.data: write records: panic: alter bug")
	case <-time.After(10 * time.Second):
		t.Fatal("ingest didn't return")
	}
	require.Zero(t, db.Stats().InUse)
	var n int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&n))
	require.Zero(t, n, "the tx must be rolled back")
}

// panicTxConnector is a database/sql connector whose transactions panic when
// they end.
type panicTxConnector struct{}

func (panicTxConnector) Connect(context.Context) (sqldriver.Conn, error) { return panicTxConn{}, nil }
func (panicTxConnector) Driver() sqldriver.Driver                        { return nil }

type panicTxConn struct{}

func (panicTxConn) Prepare(string) (sqldriver.Stmt, error) { return nil, errors.New("not supported") }
func (panicTxConn) Close() error                           { return nil }
func (panicTxConn) Begin() (sqldriver.Tx, error)           { return panicTx{}, nil }

type panicTx struct{}

func (panicTx) Commit() error   { panic("commit bug") }
func (panicTx) Rollback() error { panic("rollback bug") }

// TestDBWriter_PanicEndingTx verifies that the write fails with an error if the
// database driver panics in Commit or Rollback. After that, database/sql never
// releases the connection, and closing it would wait forever, so it's left open.
func TestDBWriter_PanicEndingTx(t *testing.T) {
	const prefix = "insert into @stub." + noTxTbl + ": "
	insertErr := errz.New("insert failed")

	newGrip := func(t *testing.T, batchErr error) *stubGrip {
		t.Helper()
		db := sql.OpenDB(panicTxConnector{})
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		return &stubGrip{db: db, sqlDriver: failingBatchInsertDriver{err: batchErr}}
	}

	write := func(t *testing.T, grip *stubGrip) error {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		w := libsq.NewDBWriter("test", grip, noTxTbl, 0)
		recCh, _, err := w.Open(ctx, cancel, nil)
		require.NoError(t, err)
		close(recCh)
		_, err = waitWithin(t, w, 10*time.Second)
		return err
	}

	t.Run("commit", func(t *testing.T) {
		grip := newGrip(t, nil)
		err := write(t, grip)
		require.EqualError(t, err, prefix+"commit tx: panic: commit bug")
		require.Equal(t, 1, grip.db.Stats().InUse)
	})

	t.Run("rollback", func(t *testing.T) {
		grip := newGrip(t, insertErr)
		err := write(t, grip)
		require.ErrorIs(t, err, insertErr, "the error that caused the rollback must be reported too")
		require.ErrorContains(t, err, prefix+"rollback tx: panic: rollback bug")
		require.Equal(t, 1, grip.db.Stats().InUse)
	})

	// If a pre-write hook fails, Open itself rolls back the tx.
	t.Run("rollback_in_open", func(t *testing.T) {
		grip := newGrip(t, nil)
		w := libsq.NewDBWriter("test", grip, noTxTbl, 0, libsq.DBWriterPreWriteHook{
			Write: func(context.Context, record.Meta, driver.Grip, sqlz.DB) (bool, error) { return false, insertErr },
		})
		done := make(chan error, 1)
		go func() {
			_, _, err := w.Open(t.Context(), nil, nil)
			done <- err
		}()
		select {
		case err := <-done:
			require.ErrorIs(t, err, insertErr, "the error that caused the rollback must be reported too")
			require.ErrorContains(t, err, prefix+"rollback tx: panic: rollback bug")
		case <-time.After(10 * time.Second):
			t.Fatal("Open didn't return")
		}
		require.Equal(t, 1, grip.db.Stats().InUse)
	})
}
