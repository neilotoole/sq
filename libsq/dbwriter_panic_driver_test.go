package libsq_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
)

// The tests in this file are for a panic in a database driver, called via
// database/sql, or in sq's code outside the goroutine of a DBWriter. After some
// driver panics, database/sql never releases its lock on the connection.

// scriptedDB is a database/sql connector, and its connection, statement and tx.
// Each func, if non-nil, is called in place of the method it's named for.
type scriptedDB struct {
	exec     func() error
	query    func() error
	scan     func()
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
	return &scriptedRows{scriptedDB: c.scriptedDB}, c.query()
}

// scriptedRows is one row with one column, which holds a 1. It scans the value
// itself, as pgx and the MySQL driver do.
type scriptedRows struct {
	*scriptedDB
	read bool
}

func (*scriptedRows) Columns() []string            { return []string{"a"} }
func (*scriptedRows) Close() error                 { return nil }
func (*scriptedRows) Next([]sqldriver.Value) error { return io.EOF } // Not called.

func (r *scriptedRows) NextRow() error {
	if r.read {
		return io.EOF
	}
	r.read = true
	return nil
}

func (r *scriptedRows) ScanColumn(scanCtx sqldriver.ScanContext, _ int, dest any) error {
	if r.scan != nil {
		r.scan()
	}
	return sql.ConvertAssign(scanCtx, dest, int64(1))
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

	// insert and cleanup, if insert is non-nil, are the args of
	// driver.RunBatchInsert, instead of those of driver.DefaultNewBatchInsert.
	insert  func(ctx context.Context, recCh <-chan []any) error
	cleanup func(db sqlz.DB) error
}

func (d *scriptedDriver) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, tbl string, cols []string,
) (*driver.BatchInsert, error) {
	if d.newBatchInsert != nil {
		d.newBatchInsert()
	}
	if d.insert == nil {
		return driver.DefaultNewBatchInsert(ctx, msg, d, db, tbl, cols)
	}

	recCh, errCh := make(chan []any), make(chan error, 1)
	go driver.RunBatchInsert(lg.FromContext(ctx), errCh,
		func() error { return d.insert(ctx, recCh) },
		func() error { return d.cleanup(db) })
	munge := func(rec record.Record) error {
		if d.munge == nil {
			return nil
		}
		return d.munge(rec)
	}
	return driver.NewBatchInsert(recCh, errCh, atomic.NewInt64(0), munge), nil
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

const (
	// blockedErr is part of the error for a rollback that never returns.
	blockedErr = "rollback tx: did not return within"

	// stuckWait is the writer's limit in a test in which a step takes longer than
	// that. The other steps must finish in time even on a busy machine. Where
	// every step should finish, a test uses the default limit.
	stuckWait = time.Second
)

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
			if tc.wantInUse > 0 {
				w.SetPanicWait(stuckWait)
			}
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
// transactions if a batch other than the first panics, or calls runtime.Goexit.
func TestDBWriter_PanicInserterCounts(t *testing.T) {
	for name, fail := range map[string]func(){
		"panic":  func() { panic("bug after the batch was written") },
		"goexit": runtime.Goexit,
	} {
		t.Run(name, func(t *testing.T) {
			const numRecs = 250 // Batches of 100 rows.
			grip, drvr, _ := newNoTxGrip(t, 200)
			createNoTxTable(t, grip.db)
			drvr.execScript = func(n int64, run func() (int64, error)) (int64, error) {
				affected, err := run()
				if n == 2 {
					fail()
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
			require.True(t, errz.Has[*errz.PanicError](err), "got: %v", err)
			partial, ok := errz.As[*libsq.PartialWriteError](err)
			require.True(t, ok, "got: %v", err)
			require.EqualValues(t, 100, partial.Written)
			require.EqualValues(t, 100, partial.Unconfirmed)
			require.EqualValues(t, 100, written)
			require.EqualValues(t, 200, rowCount(t, grip.db))
			require.False(t, drvr.bi.InFlight())
			require.Zero(t, grip.db.Stats().InUse)
		})
	}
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
			ctx, logBuf := logCapture(ctx)

			entered := make(chan struct{})
			sdb.exec = func() error {
				close(entered)
				// Panic only once the writer has seen the other failure.
				for start := time.Now(); time.Since(start) < 10*time.Second; time.Sleep(time.Millisecond) {
					if strings.Contains(logBuf.String(), "tx will rollback") {
						break
					}
				}
				panic("late bug")
			}
			munged := 0
			drvr.munge = func(record.Record) error {
				if munged++; munged < 2 {
					return nil
				}
				<-entered
				return mungeErr
			}

			w := libsq.NewDBWriter("test", grip, noTxTbl, 2)
			w.SetPanicWait(stuckWait)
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
	w.SetPanicWait(stuckWait)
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
				if tc.wantInUse > 0 {
					w.SetPanicWait(stuckWait)
				}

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

// TestDBWriter_PanicInScan verifies that the write fails with an error if the
// driver panics in Rows.Scan, when a sq driver checks whether the destination
// table exists. It hung, because Row.Scan closes the rows, which never returned.
func TestDBWriter_PanicInScan(t *testing.T) {
	t.Parallel()
	reg := testh.New(t).Registry()
	for _, typ := range []drivertype.Type{
		drivertype.Pg, drivertype.MySQL, drivertype.MSSQL, drivertype.Oracle, drivertype.SQLite,
		drivertype.Rqlite, drivertype.DuckDB, drivertype.ClickHouse,
	} {
		t.Run(typ.String(), func(t *testing.T) {
			t.Parallel()
			drvr, err := reg.DriverFor(typ)
			require.NoError(t, err)
			sqlDrvr, ok := drvr.(driver.SQLDriver)
			require.True(t, ok)
			grip, sdb, _ := newScripted(t, dialect.TxFull)
			grip.sqlDriver = sqlDrvr

			exists, err := sqlDrvr.TableExists(t.Context(), grip.db, "a")
			require.NoError(t, err)
			require.True(t, exists || typ == drivertype.DuckDB) // It compares the name.

			sdb.scan = func() { panic("bug") }
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := libsq.NewDBWriter("test", grip, noTxTbl, 1, libsq.DBWriterCreateTableIfNotExistsHook(noTxTbl))
			w.SetPanicWait(stuckWait)
			_, err = openWithin(ctx, t, w, cancel)
			require.True(t, errz.Has[*errz.PanicError](err), "got: %v", err)
			require.ErrorContains(t, err, "panic: bug")
			require.Zero(t, sdb.commits.Load())
		})
	}
}

// TestDBWriter_PanicSlowInserter verifies that if the writer panics, it doesn't
// wait forever for the batch inserter to stop, and that once the inserter does
// stop, the tx is rolled back, and the connection released.
func TestDBWriter_PanicSlowInserter(t *testing.T) {
	t.Parallel()
	for _, txSupport := range []dialect.TxSupport{dialect.TxFull, dialect.TxNone} {
		t.Run(txSupport.String(), func(t *testing.T) {
			t.Parallel()
			grip, sdb, drvr := newScripted(t, txSupport)
			release := make(chan struct{})
			drvr.munge = func(record.Record) error { panic("bug") }
			drvr.insert = func(ctx context.Context, _ <-chan []any) error {
				<-ctx.Done()
				return ctx.Err()
			}
			drvr.cleanup = func(sqlz.DB) error {
				<-release
				return nil
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := libsq.NewDBWriter("test", grip, noTxTbl, 1)
			w.SetPanicWait(stuckWait)
			recCh, err := openWithin(ctx, t, w, cancel)
			require.NoError(t, err)
			recCh <- noTxRecord(0)

			_, err = waitWithin(t, w, 10*time.Second)
			require.ErrorContains(t, err, "write records: panic: bug")
			require.ErrorContains(t, err, "stop batch insert: did not return within")
			require.Zero(t, sdb.rollbacks.Load(), "the tx must not end while the inserter uses it")
			require.Equal(t, 1, grip.db.Stats().InUse)

			close(release)
			require.Eventually(t, func() bool { return grip.db.Stats().InUse == 0 }, 10*time.Second, time.Millisecond)
			require.Equal(t, txSupport == dialect.TxFull, sdb.rollbacks.Load() == 1)
			require.Zero(t, sdb.commits.Load())
		})
	}
}

// TestDBWriter_PanicSlowRollback verifies that the connection is released if the
// rollback after a panic returns, but only after the limit.
func TestDBWriter_PanicSlowRollback(t *testing.T) {
	t.Parallel()
	grip, sdb, drvr := newScripted(t, dialect.TxFull)
	release := make(chan struct{})
	sdb.rollback = func() { <-release }
	drvr.munge = func(record.Record) error { panic("bug") }

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := libsq.NewDBWriter("test", grip, noTxTbl, 1)
	w.SetPanicWait(stuckWait)
	recCh, err := openWithin(ctx, t, w, cancel)
	require.NoError(t, err)
	recCh <- noTxRecord(0)

	_, err = waitWithin(t, w, 10*time.Second)
	require.ErrorContains(t, err, "write records: panic: bug")
	require.ErrorContains(t, err, blockedErr)
	require.Equal(t, 1, grip.db.Stats().InUse)

	close(release)
	require.Eventually(t, func() bool { return grip.db.Stats().InUse == 0 }, 10*time.Second, time.Millisecond)
	require.EqualValues(t, 1, sdb.rollbacks.Load())
}

// TestDBWriter_PanicInCleanup verifies that the write doesn't hang if an insert
// fails without a panic, or is canceled, and the inserter's cleanup then panics in
// the database driver, which leaves the connection locked.
func TestDBWriter_PanicInCleanup(t *testing.T) {
	t.Parallel()
	insertErr := errz.New("insert failed")
	for _, txSupport := range []dialect.TxSupport{dialect.TxFull, dialect.TxNone} {
		for _, wantErr := range []error{insertErr, context.Canceled} {
			t.Run(txSupport.String()+"/"+wantErr.Error(), func(t *testing.T) {
				t.Parallel()
				grip, sdb, drvr := newScripted(t, txSupport)
				sdb.query = func() error { panic("bug") }
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				drvr.insert = func(ctx context.Context, recCh <-chan []any) error {
					<-recCh
					if wantErr == insertErr { //nolint:errorlint
						return insertErr
					}
					cancel()
					<-ctx.Done()
					return ctx.Err()
				}
				drvr.cleanup = func(db sqlz.DB) error {
					_, err := db.QueryContext(context.Background(), "SELECT 1") //nolint:sqlclosecheck,rowserrcheck
					return err
				}

				w := libsq.NewDBWriter("test", grip, noTxTbl, 1)
				w.SetPanicWait(stuckWait)
				recCh, err := openWithin(ctx, t, w, cancel)
				require.NoError(t, err)
				recCh <- noTxRecord(0)

				_, err = waitWithin(t, w, 10*time.Second)
				require.ErrorIs(t, err, wantErr)
				require.ErrorContains(t, err, "batch insert: clean up: panic: bug")
				require.Zero(t, sdb.commits.Load())
			})
		}
	}
}

// TestDBWriter_PanicSlowInserterCounts verifies the counts of a write without
// transactions if the writer panics while a batch is executing, and the batch
// doesn't end in time. It may still be written.
func TestDBWriter_PanicSlowInserterCounts(t *testing.T) {
	t.Parallel()
	grip, sdb, drvr := newScripted(t, dialect.TxNone)
	entered, release := make(chan struct{}), make(chan struct{})
	var execs, munges int
	sdb.exec = func() error { // Each batch has one row.
		if execs++; execs == 2 {
			close(entered)
			<-release
		}
		return nil
	}
	drvr.munge = func(record.Record) error {
		if munges++; munges == 3 {
			<-entered
			panic("bug")
		}
		return nil
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := libsq.NewDBWriter("test", grip, noTxTbl, 3)
	w.SetPanicWait(stuckWait)
	recCh, err := openWithin(ctx, t, w, cancel)
	require.NoError(t, err)
	for i := range 3 {
		recCh <- noTxRecord(i)
	}

	check := func() {
		written, err := waitWithin(t, w, 10*time.Second)
		require.ErrorContains(t, err, "write records: panic: bug")
		require.ErrorContains(t, err, "stop batch insert: did not return within")
		partial, ok := errz.As[*libsq.PartialWriteError](err)
		require.True(t, ok)
		require.EqualValues(t, 1, partial.Written)
		require.EqualValues(t, 1, partial.Unconfirmed)
		require.EqualValues(t, 1, written)
	}
	check()

	// The batch is then written, but what Wait returns must stay consistent.
	close(release)
	require.Eventually(t, func() bool { return grip.db.Stats().InUse == 0 }, 10*time.Second, time.Millisecond)
	check()
}

// TestDBWriter_PanicBlocksCleanup verifies that the write fails if the inserter
// panics and its cleanup then blocks, whatever the writer is doing at the time,
// and that the tx isn't rolled back until the cleanup returns. The inserter's
// counts are final once it has panicked.
func TestDBWriter_PanicBlocksCleanup(t *testing.T) {
	t.Parallel()
	mungeErr := errz.New("munge failed")
	for _, txSupport := range []dialect.TxSupport{dialect.TxFull, dialect.TxNone} {
		for _, when := range []string{"writing", "sending", "flushing", "stopping", "panicking"} {
			t.Run(txSupport.String()+"/"+when, func(t *testing.T) {
				t.Parallel()
				grip, sdb, drvr := newScripted(t, txSupport)
				release, munging := make(chan struct{}), make(chan struct{})
				drvr.insert = func(ctx context.Context, recCh <-chan []any) error {
					<-recCh
					switch when {
					case "sending":
						<-munging // The writer then tries to send the second record.
					case "flushing":
						<-recCh // Closed, once the writer has no more records.
					case "stopping", "panicking":
						<-ctx.Done()
					}
					panic("bug")
				}
				drvr.cleanup = func(sqlz.DB) error {
					<-release
					return nil
				}
				munges := 0
				drvr.munge = func(record.Record) error {
					if munges++; munges == 1 {
						return nil
					}
					close(munging)
					switch when {
					case "stopping":
						return mungeErr
					case "panicking":
						panic("munge bug")
					}
					return nil
				}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				w := libsq.NewDBWriter("test", grip, noTxTbl, 2)
				w.SetPanicWait(stuckWait)
				recCh, err := openWithin(ctx, t, w, cancel)
				require.NoError(t, err)
				recCh <- noTxRecord(0)
				switch when {
				case "flushing":
					close(recCh)
				case "sending", "stopping", "panicking":
					recCh <- noTxRecord(1)
				}

				_, err = waitWithin(t, w, 10*time.Second)
				require.ErrorContains(t, err, "batch insert: panic: bug")
				require.ErrorContains(t, err, "stop batch insert: did not return within")
				require.Equal(t, when == "stopping", errors.Is(err, mungeErr))
				require.Equal(t, when == "panicking", strings.Contains(err.Error(), "write records: panic: munge bug"))
				require.Zero(t, sdb.rollbacks.Load(), "the tx must not end while the inserter uses it")
				if partial, ok := errz.As[*libsq.PartialWriteError](err); ok {
					require.Zero(t, partial.Unconfirmed)
				}

				close(release)
				require.Eventually(t, func() bool { return grip.db.Stats().InUse == 0 }, 10*time.Second, time.Millisecond)
				require.Equal(t, txSupport == dialect.TxFull, sdb.rollbacks.Load() == 1)
				require.Zero(t, sdb.commits.Load())
			})
		}
	}
}

// TestDBWriter_PanicReadyAtLimit verifies that if the inserter's panic is ready to
// receive when the time limit expires, it's in the error, and the counts are the
// inserter's own.
func TestDBWriter_PanicReadyAtLimit(t *testing.T) {
	for range 20 { // The writer could choose either at random.
		grip, _, drvr := newScripted(t, dialect.TxNone)
		munging, sent, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		drvr.insert = func(_ context.Context, recCh <-chan []any) error {
			<-recCh
			<-munging
			panic("bug")
		}
		drvr.cleanup = func(sqlz.DB) error { // Called once the panic has been sent.
			close(sent)
			<-release
			return nil
		}
		munges := 0
		drvr.munge = func(record.Record) error {
			if munges++; munges == 1 {
				return nil
			}
			close(munging)
			<-sent
			panic("munge bug")
		}

		ctx, cancel := context.WithCancel(t.Context())
		w := libsq.NewDBWriter("test", grip, noTxTbl, 2)
		w.SetPanicWait(0) // It has expired from the start.
		recCh, err := openWithin(ctx, t, w, cancel)
		require.NoError(t, err)
		recCh <- noTxRecord(0)
		recCh <- noTxRecord(1)

		_, err = waitWithin(t, w, 10*time.Second)
		cancel()
		close(release)
		require.ErrorContains(t, err, "write records: panic: munge bug")
		require.ErrorContains(t, err, "batch insert: panic: bug")
		partial, ok := errz.As[*libsq.PartialWriteError](err)
		require.True(t, ok)
		require.Zero(t, partial.Unconfirmed)
	}
}

// TestWriteIngestRecords_ReadErrorThenPanic verifies that if reading the input
// fails, and the batch inserter panics when it's then stopped, the error has both.
// It must not match the cancellation that stopped the inserter, because the CLI
// prints only "canceled" for that.
func TestWriteIngestRecords_ReadErrorThenPanic(t *testing.T) {
	for _, txSupport := range []dialect.TxSupport{dialect.TxFull, dialect.TxNone} {
		t.Run(txSupport.String(), func(t *testing.T) {
			grip, sdb, drvr := newScripted(t, txSupport)
			received := make(chan struct{})
			drvr.insert = func(ctx context.Context, recCh <-chan []any) error {
				<-recCh
				close(received)
				<-ctx.Done()
				panic("bug")
			}
			drvr.cleanup = func(sqlz.DB) error { return nil }

			readErr := errz.New("malformed input")
			tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
			w := libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tbl, libsq.IngestOptions{})
			_, err := libsq.WriteIngestRecords(t.Context(), w, tbl, nil,
				func(_ context.Context, send func(record.Record) error) error {
					if err := send(record.Record{"1"}); err != nil {
						return err
					}
					<-received
					return readErr
				})
			require.ErrorIs(t, err, readErr)
			require.EqualError(t, err, "malformed input; batch insert: panic: bug")
			require.NotErrorIs(t, err, context.Canceled)
			require.True(t, errz.Has[*errz.PanicError](err))
			require.Zero(t, sdb.commits.Load())
			require.Zero(t, grip.db.Stats().InUse)
		})
	}
}
