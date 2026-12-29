package libsq_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

// The tests in this file are for a panic in a database driver, called via
// database/sql, or in sq's code outside the goroutine of a DBWriter. After some
// driver panics, database/sql never releases its lock on the connection.

// scriptedDB is a database/sql connector, and its connection, statement and tx.
// Each func, if non-nil, is called in place of the method it's named for.
type scriptedDB struct {
	exec     func() error
	query    func() error
	rollback func()
	begin    func()

	commits   *atomic.Int64
	rollbacks *atomic.Int64
}

func (d *scriptedDB) Connect(context.Context) (sqldriver.Conn, error) { return scriptedConn{d}, nil }
func (d *scriptedDB) Driver() sqldriver.Driver                        { return nil }

type scriptedConn struct{ *scriptedDB }

func (c scriptedConn) Prepare(string) (sqldriver.Stmt, error) { return scriptedStmt(c), nil }
func (scriptedConn) Close() error                             { return nil }

func (c scriptedConn) Begin() (sqldriver.Tx, error) {
	if c.begin != nil {
		c.begin()
	}
	return scriptedTx(c), nil
}

func (c scriptedConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return nil, c.query()
}

type scriptedStmt struct{ *scriptedDB }

func (scriptedStmt) Close() error  { return nil }
func (scriptedStmt) NumInput() int { return -1 }

func (scriptedStmt) Query([]sqldriver.Value) (sqldriver.Rows, error) {
	return nil, errz.New("not supported")
}

func (s scriptedStmt) Exec([]sqldriver.Value) (sqldriver.Result, error) {
	return sqldriver.RowsAffected(1), s.exec()
}

type scriptedTx struct{ *scriptedDB }

func (tx scriptedTx) Commit() error {
	tx.commits.Inc()
	return nil
}

func (tx scriptedTx) Rollback() error {
	if tx.rollback != nil {
		tx.rollback()
	}
	tx.rollbacks.Inc()
	return nil
}

// scriptedDriver uses driver.DefaultNewBatchInsert, one row to a batch. Each
// func, if non-nil, is called in place of, or before, what it's named for.
type scriptedDriver struct {
	driver.SQLDriver
	munge          func(record.Record) error
	beforeExec     func()
	newBatchInsert func()
}

func (d *scriptedDriver) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, tbl string, cols []string,
) (*driver.BatchInsert, error) {
	if d.newBatchInsert != nil {
		d.newBatchInsert()
	}
	return driver.DefaultNewBatchInsert(ctx, msg, d, db, tbl, cols)
}

func (d *scriptedDriver) PrepareInsertStmt(ctx context.Context, db sqlz.DB, _ string, _ []string, _ int) (
	*driver.StmtExecer, error,
) {
	stmt, err := db.PrepareContext(ctx, "INSERT")
	if err != nil {
		return nil, err
	}
	munge := func(rec record.Record) error {
		if d.munge == nil {
			return nil
		}
		return d.munge(rec)
	}
	return driver.NewStmtExecer(stmt, munge, func(ctx context.Context, args ...any) (int64, error) {
		if d.beforeExec != nil {
			d.beforeExec()
		}
		_, err := stmt.ExecContext(ctx, args...)
		return 1, err
	}, nil), nil
}

// newScripted returns a grip for a scriptedDB and a scriptedDriver.
func newScripted(t *testing.T, txSupport dialect.TxSupport) (*stubGrip, *scriptedDB, *scriptedDriver) {
	t.Helper()
	sdb := &scriptedDB{
		exec:      func() error { return nil },
		query:     func() error { return nil },
		commits:   atomic.NewInt64(0),
		rollbacks: atomic.NewInt64(0),
	}
	drvr := &scriptedDriver{SQLDriver: newFakeSQLDriver(t, txSupport, 2)}
	db := sql.OpenDB(sdb)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return &stubGrip{db: db, sqlDriver: drvr}, sdb, drvr
}

// openWithin calls w.Open, failing the test if it doesn't return within 10s.
func openWithin(ctx context.Context, t *testing.T, w *libsq.DBWriter, cancel context.CancelFunc) (
	chan<- record.Record, error,
) {
	t.Helper()
	type result struct {
		recCh chan<- record.Record
		err   error
	}
	done := make(chan result, 1)
	go func() {
		recCh, _, err := w.Open(ctx, cancel, noTxRecMeta())
		done <- result{recCh, err}
	}()
	select {
	case res := <-done:
		return res.recCh, res.err
	case <-time.After(10 * time.Second):
		t.Fatal("Open didn't return")
		return nil, errz.New("unreachable")
	}
}

// blockedErr is part of the error for a rollback that never returns.
const blockedErr = "rollback tx: did not return within"

// TestDBWriter_PanicInserter verifies that a panic in the goroutine of
// driver.DefaultNewBatchInsert fails the write. It crashed sq. If the driver
// panics in Stmt.Exec, the rollback never returns, so only recovering the panic
// would make it a hang.
func TestDBWriter_PanicInserter(t *testing.T) {
	t.Parallel()
	panicFn := func() { panic("bug") }

	testCases := []struct {
		name        string
		txSupport   dialect.TxSupport
		inDriver    bool
		wantInUse   int
		wantUnconf  int64
		wantBlocked bool
	}{
		{name: "tx/sq", txSupport: dialect.TxFull},
		{name: "tx/driver", txSupport: dialect.TxFull, inDriver: true, wantInUse: 1, wantBlocked: true},
		{name: "no_tx/sq", txSupport: dialect.TxNone, wantUnconf: 1},
		{name: "no_tx/driver", txSupport: dialect.TxNone, inDriver: true, wantInUse: 1, wantUnconf: 1},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			grip, sdb, drvr := newScripted(t, tc.txSupport)
			if tc.inDriver {
				sdb.exec = func() error { panicFn(); return nil }
			} else {
				drvr.beforeExec = panicFn
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, logBuf := logCapture(ctx)
			w := libsq.NewDBWriter("test", grip, noTxTbl, 1)
			w.SetPanicWait(50 * time.Millisecond)
			recCh, err := openWithin(ctx, t, w, cancel)
			require.NoError(t, err)
			recCh <- noTxRecord(0)
			close(recCh)

			_, err = waitWithin(t, w, 10*time.Second)
			require.ErrorContains(t, err, "batch insert: panic: bug")
			require.True(t, errz.Has[*errz.PanicError](err))
			require.Contains(t, logBuf.String(), "Recovered from panic")
			require.Zero(t, sdb.commits.Load())
			require.Equal(t, tc.wantInUse, grip.db.Stats().InUse)

			if tc.wantBlocked {
				require.ErrorContains(t, err, blockedErr)
			} else {
				require.NotContains(t, err.Error(), "did not return")
			}
			if tc.txSupport == dialect.TxFull {
				require.Equal(t, !tc.wantBlocked, sdb.rollbacks.Load() == 1)
				return
			}
			partial, ok := errz.As[*libsq.PartialWriteError](err)
			require.True(t, ok)
			require.Zero(t, partial.Written)
			require.Equal(t, tc.wantUnconf, partial.Unconfirmed)
		})
	}
}

// TestDBWriter_PanicInserterCounts verifies the counts of a write without
// transactions if a batch other than the first panics.
func TestDBWriter_PanicInserterCounts(t *testing.T) {
	const numRecs = 250 // Batches of 100 rows.
	grip, drvr, _ := newNoTxGrip(t, 200)
	createNoTxTable(t, grip.db)
	drvr.execScript = func(n int64, run func() (int64, error)) (int64, error) {
		affected, err := run()
		if n == 2 {
			panic("bug after the batch was written")
		}
		return affected, err
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := libsq.NewDBWriter("test", grip, noTxTbl, numRecs)
	recCh, err := openWithin(ctx, t, w, cancel)
	require.NoError(t, err)
	for i := range numRecs {
		recCh <- noTxRecord(i)
	}
	close(recCh)

	written, err := waitWithin(t, w, 10*time.Second)
	partial, ok := errz.As[*libsq.PartialWriteError](err)
	require.True(t, ok, "got: %v", err)
	require.EqualValues(t, 100, partial.Written)
	require.EqualValues(t, 100, partial.Unconfirmed)
	require.EqualValues(t, 100, written)
	require.EqualValues(t, 200, rowCount(t, grip.db))
	require.Zero(t, grip.db.Stats().InUse)
}

// TestDBWriter_PanicAfterOtherFailure verifies that the write doesn't hang if the
// batch inserter panics when the write has already failed for another reason. The
// writer hasn't received the panic then, but the rollback is still blocked.
func TestDBWriter_PanicAfterOtherFailure(t *testing.T) {
	t.Parallel()
	mungeErr := errz.New("munge failed")
	for _, name := range []string{"munge", "cancel"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			grip, sdb, drvr := newScripted(t, dialect.TxFull)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			entered, release := make(chan struct{}), make(chan struct{})
			sdb.exec = func() error {
				close(entered)
				<-release
				time.Sleep(20 * time.Millisecond) // Let the writer see the other failure first.
				panic("late bug")
			}
			munged := 0
			drvr.munge = func(record.Record) error {
				if munged++; munged < 2 {
					return nil
				}
				<-entered
				close(release)
				return mungeErr
			}

			w := libsq.NewDBWriter("test", grip, noTxTbl, 2)
			w.SetPanicWait(50 * time.Millisecond)
			recCh, err := openWithin(ctx, t, w, cancel)
			require.NoError(t, err)
			recCh <- noTxRecord(0)
			wantErr := context.Canceled
			if name == "munge" {
				recCh <- noTxRecord(1)
				wantErr = mungeErr
			} else {
				<-entered
				cancel()
				close(release)
			}

			_, err = waitWithin(t, w, 10*time.Second)
			require.ErrorIs(t, err, wantErr)
			require.ErrorContains(t, err, "batch insert: panic: late bug")
			require.ErrorContains(t, err, blockedErr)
			require.Zero(t, sdb.commits.Load())
		})
	}
}

// TestDBWriter_PanicInDriver verifies that the write fails with an error if the
// driver panics in Tx.QueryContext, called from the writer's goroutine, as when
// ingest widens a column. It hung, because the rollback never returned.
func TestDBWriter_PanicInDriver(t *testing.T) {
	grip, sdb, drvr := newScripted(t, dialect.TxFull)
	sdb.query = func() error { panic("driver bug") }
	tx := make(chan sqlz.DB, 1)
	hook := libsq.DBWriterPreWriteHook{
		Write: func(_ context.Context, _ record.Meta, _ driver.Grip, db sqlz.DB) (bool, error) {
			tx <- db
			return false, nil
		},
	}
	drvr.munge = func(record.Record) error { // The writer's goroutine calls this.
		_, err := (<-tx).QueryContext(t.Context(), "SELECT 1") //nolint:sqlclosecheck,rowserrcheck
		return err
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := libsq.NewDBWriter("test", grip, noTxTbl, 1, hook)
	w.SetPanicWait(50 * time.Millisecond)
	recCh, err := openWithin(ctx, t, w, cancel)
	require.NoError(t, err)
	recCh <- noTxRecord(0)
	close(recCh)

	_, err = waitWithin(t, w, 10*time.Second)
	require.ErrorContains(t, err, panicWriteMsg+"panic: driver bug")
	require.ErrorContains(t, err, blockedErr)
	require.Zero(t, sdb.commits.Load())
	require.Equal(t, 1, grip.db.Stats().InUse)
}

// TestDBWriter_PanicInOpen verifies that Open returns an error if anything panics
// in it once it has a connection. It crashed sq.
func TestDBWriter_PanicInOpen(t *testing.T) {
	t.Parallel()
	const prefix = "insert into @stub." + noTxTbl + ": "
	queryPanics := func(db sqlz.DB) error {
		_, err := db.QueryContext(context.Background(), "SELECT 1") //nolint:sqlclosecheck,rowserrcheck
		return err
	}

	testCases := []struct {
		name  string
		setup func(sdb *scriptedDB, drvr *scriptedDriver) (hook libsq.DBWriterPreWriteHook)
		// wantStep and wantStepNoTx are the step in the error.
		wantStep, wantStepNoTx string
		// wantInUse is 1 if the driver's panic leaves the connection locked.
		wantInUse int
		// wantCreated is PartialWriteError.MayHaveCreated.
		wantCreated bool
		txOnly      bool
	}{
		{
			name: "check",
			setup: func(*scriptedDB, *scriptedDriver) (hook libsq.DBWriterPreWriteHook) {
				hook.Check = func(context.Context, driver.Grip, sqlz.DB) (bool, error) { panic("bug") }
				return hook
			},
			wantStep: "begin", wantStepNoTx: "prepare",
		},
		{
			name: "check_in_driver",
			setup: func(sdb *scriptedDB, _ *scriptedDriver) (hook libsq.DBWriterPreWriteHook) {
				sdb.query = func() error { panic("bug") }
				hook.Check = func(_ context.Context, _ driver.Grip, db sqlz.DB) (bool, error) {
					return false, queryPanics(db)
				}
				return hook
			},
			wantStep: "begin", wantStepNoTx: "prepare", wantInUse: 1,
		},
		{
			name: "begin_tx",
			setup: func(sdb *scriptedDB, _ *scriptedDriver) (hook libsq.DBWriterPreWriteHook) {
				sdb.begin = func() { panic("bug") }
				return hook
			},
			wantStep: "begin", wantInUse: 1, txOnly: true,
		},
		{
			name: "create_table",
			setup: func(*scriptedDB, *scriptedDriver) (hook libsq.DBWriterPreWriteHook) {
				hook.Write = func(context.Context, record.Meta, driver.Grip, sqlz.DB) (bool, error) { panic("bug") }
				return hook
			},
			wantStep: "prepare", wantStepNoTx: "prepare", wantCreated: true,
		},
		{
			name: "create_table_in_driver",
			setup: func(sdb *scriptedDB, _ *scriptedDriver) (hook libsq.DBWriterPreWriteHook) {
				sdb.query = func() error { panic("bug") }
				hook.Write = func(_ context.Context, _ record.Meta, _ driver.Grip, db sqlz.DB) (bool, error) {
					return false, queryPanics(db)
				}
				return hook
			},
			wantStep: "prepare", wantStepNoTx: "prepare", wantInUse: 1, wantCreated: true,
		},
		{
			name: "new_batch_insert",
			setup: func(_ *scriptedDB, drvr *scriptedDriver) (hook libsq.DBWriterPreWriteHook) {
				drvr.newBatchInsert = func() { panic("bug") }
				return hook
			},
			wantStep: "prepare", wantStepNoTx: "prepare",
		},
	}

	for _, txSupport := range []dialect.TxSupport{dialect.TxFull, dialect.TxNone} {
		for _, tc := range testCases {
			isTx := txSupport == dialect.TxFull
			if tc.txOnly && !isTx {
				continue
			}
			t.Run(txSupport.String()+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				grip, sdb, drvr := newScripted(t, txSupport)
				hook := tc.setup(sdb, drvr)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				w := libsq.NewDBWriter("test", grip, noTxTbl, 1, hook)
				w.SetPanicWait(50 * time.Millisecond)

				_, err := openWithin(ctx, t, w, cancel)
				require.True(t, errz.Has[*errz.PanicError](err), "got: %v", err)
				require.Equal(t, tc.wantInUse, grip.db.Stats().InUse)
				require.Zero(t, sdb.commits.Load())
				if isTx {
					require.ErrorContains(t, err, prefix+tc.wantStep+": panic: bug")
					wantRollback := tc.wantStep == "prepare" && tc.wantInUse == 0
					require.Equal(t, wantRollback, sdb.rollbacks.Load() == 1)
					return
				}
				require.ErrorContains(t, err, prefix+tc.wantStepNoTx+": panic: bug")
				partial, ok := errz.As[*libsq.PartialWriteError](err)
				require.True(t, ok)
				require.Equal(t, tc.wantCreated, partial.MayHaveCreated)
			})
		}
	}
}

// TestDBWriter_SlowRollback verifies that an ordinary failed write waits for its
// rollback, however long that takes: only a panic limits the wait.
func TestDBWriter_SlowRollback(t *testing.T) {
	grip, sdb, _ := newScripted(t, dialect.TxFull)
	insertErr := errz.New("insert failed")
	sdb.exec = func() error { return insertErr }
	sdb.rollback = func() { time.Sleep(300 * time.Millisecond) }

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := libsq.NewDBWriter("test", grip, noTxTbl, 1)
	w.SetPanicWait(time.Millisecond)
	recCh, err := openWithin(ctx, t, w, cancel)
	require.NoError(t, err)
	recCh <- noTxRecord(0)
	close(recCh)

	_, err = waitWithin(t, w, 10*time.Second)
	require.ErrorIs(t, err, insertErr)
	require.Equal(t, insertErr.Error(), err.Error())
	require.EqualValues(t, 1, sdb.rollbacks.Load())
	require.Zero(t, grip.db.Stats().InUse)
}
