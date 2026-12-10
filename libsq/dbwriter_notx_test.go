package libsq_test

import (
	"bytes"
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	msqlite3 "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// noTxTbl is the destination table of the no-transaction DBWriter tests.
const noTxTbl = "notx"

// noTxConnector is a database/sql Connector over SQLite whose connections
// refuse to begin a transaction, as Databricks' do. A DBWriter for a TxNone
// destination must never try: BeginTx counts the attempt and fails the test.
type noTxConnector struct {
	t      *testing.T
	dsn    string
	begins *atomic.Int64
}

func (c *noTxConnector) Connect(context.Context) (sqldriver.Conn, error) {
	conn, err := (&msqlite3.SQLiteDriver{}).Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &noTxConn{SQLiteConn: conn.(*msqlite3.SQLiteConn), c: c}, nil
}

func (c *noTxConnector) Driver() sqldriver.Driver { return &msqlite3.SQLiteDriver{} }

// noTxConn is a SQLite connection whose Begin and BeginTx fail.
type noTxConn struct {
	*msqlite3.SQLiteConn
	c *noTxConnector
}

func (c *noTxConn) Begin() (sqldriver.Tx, error) {
	return c.BeginTx(context.Background(), sqldriver.TxOptions{})
}

func (c *noTxConn) BeginTx(context.Context, sqldriver.TxOptions) (sqldriver.Tx, error) {
	c.c.begins.Inc()
	c.c.t.Error("BeginTx called on a connection without transactions")
	return nil, errors.New("not implemented")
}

// fakeSQLDriver wraps the SQLite SQLDriver. Its dialect reports txSupport,
// and its insert statements apply a munge func that can fail on a given
// record, and an exec func that can stall until released.
type fakeSQLDriver struct {
	driver.SQLDriver

	// mungeErr, if non-nil, is returned by the munge func for record
	// number mungeFailAt (1-based).
	mungeErr    error
	stall       chan struct{} // If non-nil, Exec blocks until it is closed or ctx is done.
	execEntered chan struct{} // Receives a value each time Exec stalls.
	munged      *atomic.Int64
	execsDone   *atomic.Int64

	txSupport      dialect.TxSupport
	maxBatchValues int
	mungeFailAt    int64
}

func newFakeSQLDriver(t *testing.T, txSupport dialect.TxSupport, maxBatchValues int) *fakeSQLDriver {
	t.Helper()
	drvr, err := (&sqlite3.Provider{Log: lg.Discard()}).DriverFor(drivertype.SQLite)
	require.NoError(t, err)
	return &fakeSQLDriver{
		SQLDriver:      drvr.(driver.SQLDriver),
		txSupport:      txSupport,
		maxBatchValues: maxBatchValues,
		munged:         atomic.NewInt64(0),
		execsDone:      atomic.NewInt64(0),
	}
}

func (d *fakeSQLDriver) Dialect() dialect.Dialect {
	dl := d.SQLDriver.Dialect()
	dl.TxSupport = d.txSupport
	dl.MaxBatchValues = d.maxBatchValues
	return dl
}

func (d *fakeSQLDriver) NewBatchInsert(ctx context.Context, msg string, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	return driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
}

func (d *fakeSQLDriver) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string,
	destColNames []string, numRows int,
) (*driver.StmtExecer, error) {
	stmt, err := driver.PrepareInsertStmt(ctx, d, db, destTbl, destColNames, numRows)
	if err != nil {
		return nil, err
	}

	munge := func(record.Record) error {
		if n := d.munged.Inc(); d.mungeErr != nil && n == d.mungeFailAt {
			return d.mungeErr
		}
		return nil
	}

	exec := func(ctx context.Context, args ...any) (int64, error) {
		if d.stall != nil {
			select {
			case d.execEntered <- struct{}{}:
			default:
			}
			select {
			case <-d.stall:
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		res, err := stmt.ExecContext(ctx, args...)
		if err != nil {
			return 0, err
		}
		affected, err := res.RowsAffected()
		d.execsDone.Inc()
		return affected, err
	}

	return driver.NewStmtExecer(stmt, munge, exec, nil), nil
}

// newNoTxGrip returns a stubGrip over a SQLite DB whose connections refuse
// transactions, and whose SQLDriver is a fakeSQLDriver reporting TxNone with
// the given MaxBatchValues. The returned counter holds the number of
// BeginTx calls.
func newNoTxGrip(t *testing.T, maxBatchValues int) (*stubGrip, *fakeSQLDriver, *atomic.Int64) {
	t.Helper()
	begins := atomic.NewInt64(0)
	dsn := filepath.Join(tu.TempDir(t), "notx.sqlite")
	db := sql.OpenDB(&noTxConnector{t: t, dsn: dsn, begins: begins})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	drvr := newFakeSQLDriver(t, dialect.TxNone, maxBatchValues)
	return &stubGrip{db: db, sqlDriver: drvr}, drvr, begins
}

// noTxRecMeta returns the record.Meta of the test records: an integer id
// and a text value.
func noTxRecMeta() record.Meta {
	return record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "id", Kind: kind.Int}, "id"),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "v", Kind: kind.Text}, "v"),
	}
}

// noTxRecord returns the test record with the given id.
func noTxRecord(id int) record.Record {
	return record.Record{int64(id), fmt.Sprintf("val_%d", id)}
}

// createNoTxTable creates the destination table of the no-transaction tests.
func createNoTxTable(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `CREATE TABLE `+noTxTbl+` (id INTEGER, v TEXT)`)
	require.NoError(t, err)
}

// rowCount returns the number of rows in the destination table of the
// no-transaction tests.
func rowCount(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+noTxTbl).Scan(&n))
	return n
}

// syncBuffer is a bytes.Buffer that is safe for concurrent writes.
type syncBuffer struct {
	buf bytes.Buffer
	mu  sync.Mutex
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// logCapture returns a ctx whose logger writes to the returned buffer.
func logCapture(ctx context.Context) (context.Context, *syncBuffer) {
	buf := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return lg.NewContext(ctx, log), buf
}

// waitWithin calls w.Wait, failing the test if it doesn't return within d.
func waitWithin(t *testing.T, w *libsq.DBWriter, d time.Duration) (int64, error) {
	t.Helper()
	type result struct {
		err     error
		written int64
	}
	done := make(chan result, 1)
	go func() {
		written, err := w.Wait()
		done <- result{written: written, err: err}
	}()
	select {
	case res := <-done:
		return res.written, res.err
	case <-time.After(d):
		t.Fatalf("Wait did not return within %s", d)
		return 0, nil
	}
}

// TestDBWriter_NoTx_Success verifies that a DBWriter for a destination
// without transactions writes every record, including a final short batch,
// without beginning a transaction. The create hook runs on the pinned
// connection: the pool holds only one connection, so a hook that used the
// pool would wait for a connection until ctx expired.
func TestDBWriter_NoTx_Success(t *testing.T) {
	const numRecs = 2501
	// 2 columns and 200 values: batches of 100 rows, the last one short.
	grip, _, begins := newNoTxGrip(t, 200)
	grip.db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	ctx, logBuf := logCapture(ctx)

	w := libsq.NewDBWriter("test", grip, noTxTbl, 16, libsq.DBWriterCreateTableIfNotExistsHook(noTxTbl))
	recCh, _, err := w.Open(ctx, cancel, noTxRecMeta())
	require.NoError(t, err)
	for i := range numRecs {
		recCh <- noTxRecord(i)
	}
	close(recCh)

	written, err := waitWithin(t, w, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, int64(numRecs), written)
	require.Equal(t, int64(numRecs), rowCount(t, grip.db))
	require.Zero(t, begins.Load(), "BeginTx must not be called")
	require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")
	require.NotContains(t, strings.ToLower(logBuf.String()), "rollback")
}

// TestDBWriter_NoTx_FailureBeforeSubmission verifies that a record that
// fails to munge before any batch is submitted ends the write: Wait returns
// the munge error, nothing is written, and nothing claims a rollback.
func TestDBWriter_NoTx_FailureBeforeSubmission(t *testing.T) {
	grip, drvr, begins := newNoTxGrip(t, 200)
	createNoTxTable(t, grip.db)
	mungeErr := errz.New("munge failed")
	drvr.mungeErr, drvr.mungeFailAt = mungeErr, 10

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ctx, logBuf := logCapture(ctx)

	w := libsq.NewDBWriter("test", grip, noTxTbl, 16)
	recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
	require.NoError(t, err)

	// Send records until the writer reports the munge error, as QuerySQL
	// does.
sendLoop:
	for i := range 50 {
		select {
		case recCh <- noTxRecord(i):
		case chErr := <-errCh:
			require.ErrorIs(t, chErr, mungeErr)
			break sendLoop
		}
	}
	close(recCh)

	written, err := waitWithin(t, w, 5*time.Second)
	require.Error(t, err)
	require.ErrorIs(t, err, mungeErr)
	require.Zero(t, written)
	require.Zero(t, rowCount(t, grip.db))
	require.Zero(t, begins.Load(), "BeginTx must not be called")
	require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")
	require.NotContains(t, strings.ToLower(logBuf.String()), "rollback")
}

// TestDBWriter_NoTx_LateSourceFailure verifies that when the source fails
// after some batches are written, the writer stops without flushing the
// pending records, and the written count matches the rows in the table.
func TestDBWriter_NoTx_LateSourceFailure(t *testing.T) {
	const (
		numRecs   = 1500
		batchRows = 200 // 1500 records: 7 full batches, 100 records pending.
		wantRows  = 1400
	)
	grip, drvr, begins := newNoTxGrip(t, 2*batchRows)
	createNoTxTable(t, grip.db)

	ctx, cancelCause := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancelCause(nil) })
	ctx, logBuf := logCapture(ctx)
	srcErr := errz.New("source read failed")

	w := libsq.NewDBWriter("test", grip, noTxTbl, 16)
	recCh, _, err := w.Open(ctx, func() { cancelCause(nil) }, noTxRecMeta())
	require.NoError(t, err)
	for i := range numRecs {
		recCh <- noTxRecord(i)
	}

	// Cancel only once the full batches are written, so that no batch is
	// in flight: an Exec interrupted by the cancel may or may not have
	// written its rows.
	require.Eventually(t, func() bool { return drvr.execsDone.Load() == numRecs/batchRows },
		5*time.Second, time.Millisecond)
	cancelCause(srcErr)
	close(recCh)

	written, err := waitWithin(t, w, 5*time.Second)
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, int64(wantRows), written)
	require.Equal(t, written, rowCount(t, grip.db))
	require.Zero(t, begins.Load(), "BeginTx must not be called")
	require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")
	require.NotContains(t, strings.ToLower(logBuf.String()), "rollback")
}

// TestDBWriter_NoTx_Cancel verifies that when the write fails while a batch's
// Exec is stalled, the writer cancels the batch inserter and Wait returns
// promptly. The first case cancels the DBWriter's ctx; the second fails a
// record's munge, which leaves ctx alone, so only the writer's own cancel
// of the inserter can end the stalled Exec.
func TestDBWriter_NoTx_Cancel(t *testing.T) {
	testCases := []struct {
		name      string
		cancelCtx bool
	}{
		{name: "ctx_cancel", cancelCtx: true},
		{name: "munge_error", cancelCtx: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// 2 columns and 20 values: batches of 10 rows.
			grip, drvr, begins := newNoTxGrip(t, 20)
			createNoTxTable(t, grip.db)
			drvr.stall = make(chan struct{})
			t.Cleanup(func() { close(drvr.stall) })
			drvr.execEntered = make(chan struct{}, 1)
			mungeErr := errz.New("munge failed")
			if !tc.cancelCtx {
				drvr.mungeErr, drvr.mungeFailAt = mungeErr, 12
			}

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			ctx, logBuf := logCapture(ctx)

			w := libsq.NewDBWriter("test", grip, noTxTbl, 16)
			recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
			require.NoError(t, err)

			// The first 10 records fill a batch, whose Exec stalls.
			for i := range 10 {
				recCh <- noTxRecord(i)
			}
			select {
			case <-drvr.execEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("Exec did not start")
			}

			if tc.cancelCtx {
				cancel()
			} else {
				// Records 11 and 12: the munge of record 12 fails.
				for i := 10; i < 12; i++ {
					select {
					case recCh <- noTxRecord(i):
					case chErr := <-errCh:
						require.ErrorIs(t, chErr, mungeErr)
					}
				}
			}
			close(recCh)

			written, err := waitWithin(t, w, 5*time.Second)
			require.Error(t, err)
			if tc.cancelCtx {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.ErrorIs(t, err, mungeErr)
			}
			require.Zero(t, written)
			require.Zero(t, begins.Load(), "BeginTx must not be called")
			require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")
			require.NotContains(t, strings.ToLower(logBuf.String()), "rollback")
		})
	}
}

// TestDBWriter_TxFull_Unchanged verifies that a destination with full
// transactions still writes in a transaction: a successful write commits
// every record, and a failed write rolls back the batches already written.
func TestDBWriter_TxFull_Unchanged(t *testing.T) {
	const numRecs = 2501

	newGrip := func(t *testing.T) (*stubGrip, *fakeSQLDriver) {
		t.Helper()
		grip := newStubGrip(t)
		createNoTxTable(t, grip.db)
		drvr := newFakeSQLDriver(t, dialect.TxFull, 200) // Batches of 100 rows.
		grip.sqlDriver = drvr
		return grip, drvr
	}

	t.Run("success", func(t *testing.T) {
		grip, _ := newGrip(t)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		ctx, logBuf := logCapture(ctx)

		w := libsq.NewDBWriter("test", grip, noTxTbl, 16)
		recCh, _, err := w.Open(ctx, cancel, noTxRecMeta())
		require.NoError(t, err)
		for i := range numRecs {
			recCh <- noTxRecord(i)
		}
		close(recCh)

		written, err := waitWithin(t, w, 10*time.Second)
		require.NoError(t, err)
		require.Equal(t, int64(numRecs), written)
		require.Equal(t, int64(numRecs), rowCount(t, grip.db))
		require.Contains(t, logBuf.String(), "Tx commit success")
	})

	t.Run("munge_failure_rolls_back", func(t *testing.T) {
		grip, drvr := newGrip(t)
		mungeErr := errz.New("munge failed")
		// Record 350 fails, after three batches have been written.
		drvr.mungeErr, drvr.mungeFailAt = mungeErr, 350

		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		ctx, logBuf := logCapture(ctx)

		w := libsq.NewDBWriter("test", grip, noTxTbl, 16)
		recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
		require.NoError(t, err)
	sendLoop:
		for i := range numRecs {
			select {
			case recCh <- noTxRecord(i):
			case chErr := <-errCh:
				require.ErrorIs(t, chErr, mungeErr)
				break sendLoop
			}
		}
		close(recCh)

		_, err = waitWithin(t, w, 10*time.Second)
		require.ErrorIs(t, err, mungeErr)
		require.Zero(t, rowCount(t, grip.db), "the tx must be rolled back")
		require.Contains(t, logBuf.String(), "tx will rollback")
	})
}

// TestDBWriter_NoOpPartialFailure verifies, against the engines whose client
// fakes transactions (ClickHouse and rqlite), that a write whose third batch
// the server rejects keeps the first two batches, reports them as written,
// and doesn't claim a rollback. A CHECK constraint rejects the batch: a NULL
// in a NOT NULL column doesn't, because the default munge func replaces it
// with the column's zero value.
func TestDBWriter_NoOpPartialFailure(t *testing.T) {
	testCases := []struct {
		handle string
		ddl    string
	}{
		{
			handle: sakila.CH,
			ddl: `CREATE TABLE %s (id Int64, v String, CONSTRAINT chk_v CHECK v != 'bad')
ENGINE = MergeTree ORDER BY id`,
		},
		{
			handle: sakila.RQ,
			ddl:    `CREATE TABLE %s (id INTEGER NOT NULL, v TEXT NOT NULL CHECK (v <> 'bad'))`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(tc.handle)
			grip := th.Open(src)

			dl := grip.SQLDriver().Dialect()
			require.Equal(t, dialect.TxNoOp, dl.TxSupport)
			// ClickHouse's native batch API counts MaxBatchValues in rows;
			// the default batch insert counts it in values.
			batchRows := dl.MaxBatchValues
			if src.Type != drivertype.ClickHouse {
				batchRows = dl.MaxBatchValues / 2
			}

			tbl := stringz.UniqTableName("notx_partial")
			th.ExecSQL(src, fmt.Sprintf(tc.ddl, dl.Enquote(tbl)))
			t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })

			ctx, cancel := context.WithCancel(th.Context)
			t.Cleanup(cancel)
			ctx, logBuf := logCapture(ctx)

			w := libsq.NewDBWriter("test", grip, tbl, 16)
			recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
			require.NoError(t, err)

			// Batches 1 and 2 are full and valid. Batch 3 is short, and its
			// last record breaks the CHECK constraint.
			numRecs := 2*batchRows + 5
		sendLoop:
			for i := range numRecs {
				rec := noTxRecord(i)
				if i == numRecs-1 {
					rec[1] = "bad"
				}
				select {
				case recCh <- rec:
				case chErr := <-errCh:
					require.Error(t, chErr)
					break sendLoop
				}
			}
			close(recCh)

			written, err := waitWithin(t, w, time.Minute)
			require.Error(t, err)
			require.Equal(t, int64(2*batchRows), written)
			require.Equal(t, int64(2*batchRows), th.RowCount(src, tbl))
			require.NotContains(t, strings.ToLower(logBuf.String()), "rollback")
		})
	}
}
