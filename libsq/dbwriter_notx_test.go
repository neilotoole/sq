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
	"github.com/neilotoole/sq/libsq/core/schema"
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
	conn, err := c.Driver().Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &noTxConn{SQLiteConn: conn.(*msqlite3.SQLiteConn), c: c}, nil
}

func (c *noTxConnector) Driver() sqldriver.Driver { return sqlite3.NewDBDriver() }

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

	// execs counts the calls to Exec.
	execs *atomic.Int64

	// execScript, if non-nil, scripts Exec: it is called with the 1-based
	// number of the Exec call, and run, which executes the statement. Exec
	// returns what execScript returns.
	execScript func(n int64, run func() (int64, error)) (int64, error)

	// classifier is returned by ExecErrClassifier. If nil, the batch
	// inserter uses driver.DefaultExecErrClassifier.
	classifier driver.ExecErrClassifier

	// bi is the BatchInsert most recently returned by NewBatchInsert.
	bi *driver.BatchInsert

	txSupport      dialect.TxSupport
	maxBatchValues int
	mungeFailAt    int64

	// createErr, if non-nil, is returned by CreateTable, which then creates
	// nothing.
	createErr error

	// countSubmitted is the dialect's CountSubmittedRows.
	countSubmitted bool
}

// CreateTable implements driver.SQLDriver. It returns d.createErr if set.
func (d *fakeSQLDriver) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	if d.createErr != nil {
		return d.createErr
	}
	return d.SQLDriver.CreateTable(ctx, db, tblDef)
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
		execs:          atomic.NewInt64(0),
	}
}

// ExecErrClassifier implements driver.ExecErrClassifierProvider.
func (d *fakeSQLDriver) ExecErrClassifier() driver.ExecErrClassifier {
	return d.classifier
}

func (d *fakeSQLDriver) Dialect() dialect.Dialect {
	dl := d.SQLDriver.Dialect()
	dl.TxSupport = d.txSupport
	dl.MaxBatchValues = d.maxBatchValues
	dl.CountSubmittedRows = d.countSubmitted
	return dl
}

func (d *fakeSQLDriver) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	bi, err := driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
	d.bi = bi
	return bi, err
}

func (d *fakeSQLDriver) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string,
	destColNames []string, numRows int,
) (*driver.StmtExecer, error) {
	stmt, err := driver.PrepareInsertStmt(ctx, d, db, tablefq.New(destTbl), destColNames, numRows)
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
		n := d.execs.Inc()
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
		run := func() (int64, error) {
			res, err := stmt.ExecContext(ctx, args...)
			if err != nil {
				return 0, err
			}
			affected, err := res.RowsAffected()
			d.execsDone.Inc()
			return affected, err
		}
		if d.execScript != nil {
			return d.execScript(n, run)
		}
		return run()
	}

	return driver.NewStmtExecer(stmt, munge, exec, nil), nil
}

// newNoTxGrip returns a stubGrip over a SQLite DB whose connections refuse
// transactions, and whose SQLDriver is a fakeSQLDriver reporting TxNone with
// the given MaxBatchValues. The returned counter holds the number of
// BeginTx calls.
//
// Without a transaction, each statement commits on its own, and SQLite syncs
// the file on each commit by default. When the disk is busy, as in a full
// go test ./... run, those syncs can take long enough that a test's ctx
// expires before its first batch is written (gh1923). The tests don't depend
// on durability, so the DB is opened with synchronous off, as sq's scratch
// DB is.
func newNoTxGrip(t *testing.T, maxBatchValues int) (*stubGrip, *fakeSQLDriver, *atomic.Int64) {
	t.Helper()
	begins := atomic.NewInt64(0)
	dsn := filepath.Join(tu.TempDir(t), "notx.sqlite") + "?_synchronous=OFF"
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

// sendRecs sends the test records with ids [0, n) on recCh. If the writer
// stops reading recCh, a plain send would block until the test binary times
// out, without saying why. So sendRecs fails the test as soon as the writer
// reports an error on errCh or closes errCh, or if the writer takes no record
// for 10s.
func sendRecs(t *testing.T, recCh chan<- record.Record, errCh <-chan error, n int) {
	t.Helper()
	const d = 10 * time.Second
	failErr := func(i int, err error, ok bool) {
		t.Helper()
		if !ok {
			t.Fatalf("writer stopped before taking record %d of %d", i, n)
		}
		t.Fatalf("writer failed before taking record %d of %d: %v", i, n, err)
	}

	timer := time.NewTimer(d)
	defer timer.Stop()
	for i := range n {
		select {
		case recCh <- noTxRecord(i):
			timer.Reset(d)
		case err, ok := <-errCh:
			failErr(i, err, ok)
		case <-timer.C:
			// The writer may have failed just as the timer fired: select
			// picks at random among ready cases.
			select {
			case err, ok := <-errCh:
				failErr(i, err, ok)
			default:
			}
			t.Fatalf("writer took no record for %s, at record %d of %d", d, i, n)
		}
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
	recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
	require.NoError(t, err)
	sendRecs(t, recCh, errCh, numRecs)
	close(recCh)

	written, err := waitWithin(t, w, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, int64(numRecs), written)
	require.Equal(t, int64(numRecs), rowCount(t, grip.db))
	require.Zero(t, begins.Load(), "BeginTx must not be called")
	require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")
	require.NotContains(t, strings.ToLower(logBuf.String()), "rollback")
}

// TestDBWriter_NoTx_DuplicateColumnNames verifies that a DBWriter for a
// destination without transactions inserts into the munged column names that
// the create hook gave the table, when the records have duplicate column names,
// as from a join (gh1630). SQLite accepts an INSERT that names a column twice,
// and drops the second value, so check the stored values.
func TestDBWriter_NoTx_DuplicateColumnNames(t *testing.T) {
	grip, _, begins := newNoTxGrip(t, 200)
	recMeta := record.Meta{
		record.NewFieldMeta(&record.ColumnTypeData{Name: "id", Kind: kind.Int}, "id"),
		record.NewFieldMeta(&record.ColumnTypeData{Name: "id", Kind: kind.Int}, "id_1"),
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)

	w := libsq.NewDBWriter("test", grip, noTxTbl, 16, libsq.DBWriterCreateTableIfNotExistsHook(noTxTbl))
	recCh, _, err := w.Open(ctx, cancel, recMeta)
	require.NoError(t, err)
	recCh <- record.Record{int64(1), int64(100)} // recCh is buffered.
	close(recCh)

	written, err := waitWithin(t, w, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, int64(1), written)
	require.Zero(t, begins.Load(), "BeginTx must not be called")

	var id, id1 sql.NullInt64
	require.NoError(t, grip.db.QueryRowContext(t.Context(), "SELECT id, id_1 FROM "+noTxTbl).Scan(&id, &id1))
	require.Equal(t, sql.NullInt64{Int64: 1, Valid: true}, id)
	require.Equal(t, sql.NullInt64{Int64: 100, Valid: true}, id1)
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
	require.Equal(t, "insert into notx: 0 rows written: munge failed", err.Error())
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
	recCh, errCh, err := w.Open(ctx, func() { cancelCause(nil) }, noTxRecMeta())
	require.NoError(t, err)
	sendRecs(t, recCh, errCh, numRecs)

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
	// The error wraps the cancellation with the rows written, so it isn't a
	// bare cancellation, which the CLI would drop after a source failure.
	require.Equal(t, "insert into notx: 1400 rows written: context canceled", err.Error())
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
			// The stalled batch was canceled mid-Exec, so its rows are
			// unconfirmed, whatever the cause.
			const prefix = "insert into notx: 0 rows written; 10 rows in an unconfirmed batch: "
			if tc.cancelCtx {
				require.ErrorIs(t, err, context.Canceled)
				require.Equal(t, prefix+"context canceled", err.Error())
			} else {
				require.ErrorIs(t, err, mungeErr)
				require.Equal(t, prefix+"munge failed", err.Error())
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
		recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
		require.NoError(t, err)
		sendRecs(t, recCh, errCh, numRecs)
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
//
// The error states the rows written. ClickHouse's native batch inserter
// counts a failed Send as unconfirmed unless the server rejected the batch
// with an exception, as it does for a CHECK violation, so it reports no
// unconfirmed rows. rqlite
// uses the default batch inserter with the default classifier, which counts
// the failed batch, whose statement was submitted, as unconfirmed.
func TestDBWriter_NoOpPartialFailure(t *testing.T) {
	const lastBatchRows = 5

	testCases := []struct {
		handle string
		ddl    string

		// wantUnconfirmed is the clause, if any, that the error has for the
		// failed batch.
		wantUnconfirmed string
	}{
		{
			handle: sakila.CH,
			ddl: `CREATE TABLE %s (id Int64, v String, CONSTRAINT chk_v CHECK v != 'bad')
ENGINE = MergeTree ORDER BY id`,
		},
		{
			handle:          sakila.RQ,
			ddl:             `CREATE TABLE %s (id INTEGER NOT NULL, v TEXT NOT NULL CHECK (v <> 'bad'))`,
			wantUnconfirmed: fmt.Sprintf("; %d rows in an unconfirmed batch", lastBatchRows),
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
			if src.Type() != drivertype.ClickHouse {
				batchRows = dl.MaxBatchValues / 2
			}

			tbl := stringz.UniqTableName("notx_partial")
			th.ExecSQL(src, fmt.Sprintf(tc.ddl, dl.Enquote(tbl)))
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

			ctx, cancel := context.WithCancel(th.Context)
			t.Cleanup(cancel)
			ctx, logBuf := logCapture(ctx)

			w := libsq.NewDBWriter("test", grip, tbl, 16)
			recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
			require.NoError(t, err)

			// Batches 1 and 2 are full and valid. Batch 3 is short, and its
			// last record breaks the CHECK constraint.
			numRecs := 2*batchRows + lastBatchRows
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
			wantPrefix := fmt.Sprintf("insert into %s: %d rows written%s: ", tbl, 2*batchRows,
				tc.wantUnconfirmed)
			require.True(t, strings.HasPrefix(err.Error(), wantPrefix),
				"want prefix %q, got: %s", wantPrefix, err.Error())
			require.Equal(t, 1, strings.Count(err.Error(), "rows written"), err.Error())
			require.Equal(t, int64(2*batchRows), written)
			require.Equal(t, int64(2*batchRows), th.RowCount(src, tbl))
			require.NotContains(t, strings.ToLower(logBuf.String()), "rollback")
		})
	}
}

// writeNoTx writes numRecs test records through a DBWriter for grip's
// noTxTbl, with hooks, sending until the writer reports an error, as
// QuerySQL does. It returns Wait's results.
func writeNoTx(t *testing.T, grip *stubGrip, numRecs int, hooks ...libsq.DBWriterPreWriteHook,
) (int64, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	w := libsq.NewDBWriter("test", grip, noTxTbl, 16, hooks...)
	recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
	require.NoError(t, err)
sendLoop:
	for i := range numRecs {
		select {
		case recCh <- noTxRecord(i):
		case chErr := <-errCh:
			require.Error(t, chErr)
			break sendLoop
		}
	}
	close(recCh)
	return waitWithin(t, w, 10*time.Second)
}

// failSecondExec returns an execScript whose second Exec fails with
// execErr. If runFirst is true, that Exec executes its statement first, as
// when the server accepted the statement and its status was then lost.
func failSecondExec(execErr error, runFirst bool) func(int64, func() (int64, error)) (int64, error) {
	return func(n int64, run func() (int64, error)) (int64, error) {
		if n != 2 {
			return run()
		}
		if runFirst {
			if _, err := run(); err != nil {
				return 0, err
			}
		}
		return 0, execErr
	}
}

// TestBatchInsert_RejectedSecondBatch verifies that when the second batch's
// Exec fails, and the driver classifies the failure as a rejection, only
// the first batch counts as written, nothing is unconfirmed, and the error
// says so.
func TestBatchInsert_RejectedSecondBatch(t *testing.T) {
	grip, drvr, _ := newNoTxGrip(t, 200) // Batches of 100 rows.
	createNoTxTable(t, grip.db)
	execErr := errz.New("server rejected the statement")
	drvr.execScript = failSecondExec(execErr, false)
	// The classifier runs on the inserter goroutine, so it only records its
	// args; the test asserts on them once the write has finished.
	var (
		gotErrs      []error
		gotSubmitted []bool
	)
	drvr.classifier = func(err error, submitted bool) driver.ExecErrClass {
		gotErrs = append(gotErrs, err)
		gotSubmitted = append(gotSubmitted, submitted)
		return driver.ExecErrRejected
	}

	written, err := writeNoTx(t, grip, 300)
	require.Error(t, err)
	require.ErrorIs(t, err, execErr)
	require.Len(t, gotErrs, 1)
	require.ErrorIs(t, gotErrs[0], execErr)
	require.Equal(t, []bool{true}, gotSubmitted)
	require.Equal(t, int64(100), drvr.bi.Acknowledged())
	require.Zero(t, drvr.bi.Unconfirmed())
	require.False(t, drvr.bi.InFlight())
	require.Equal(t, int64(100), written)
	require.Equal(t, int64(100), rowCount(t, grip.db))
	require.Equal(t, "insert into notx: 100 rows written: server rejected the statement", err.Error())
	require.NotContains(t, err.Error(), "unconfirmed")
}

// TestBatchInsert_LostStatus verifies that when the second batch's
// statement executes but its Exec then fails, which the default classifier
// treats as unconfirmed, the error names that batch's rows as unconfirmed.
func TestBatchInsert_LostStatus(t *testing.T) {
	grip, drvr, _ := newNoTxGrip(t, 200) // Batches of 100 rows.
	createNoTxTable(t, grip.db)
	execErr := errz.New("status lost")
	drvr.execScript = failSecondExec(execErr, true)

	written, err := writeNoTx(t, grip, 300)
	require.Error(t, err)
	require.ErrorIs(t, err, execErr)
	require.Equal(t, int64(100), drvr.bi.Acknowledged())
	require.Equal(t, int64(100), drvr.bi.Unconfirmed())
	require.Equal(t, int64(100), written)
	require.Equal(t, int64(200), rowCount(t, grip.db), "the unconfirmed batch did land")
	require.Equal(t,
		"insert into notx: 100 rows written; 100 rows in an unconfirmed batch: status lost",
		err.Error())
}

// TestBatchInsert_SuccessNoCount verifies how the rows written are counted
// when every Exec succeeds: a driver whose dialect sets CountSubmittedRows
// (as Databricks', which reports a missing count as 0) counts the rows
// submitted, while any other driver, with or without transactions, counts
// the affected rows it reports, even when that is fewer than submitted.
func TestBatchInsert_SuccessNoCount(t *testing.T) {
	const numRecs = 250 // Batches of 100 rows: two full, one short.

	// reportZero and reportOneLess are the affected counts that Exec reports
	// for a batch whose statement affected n rows.
	reportZero := func(int64) int64 { return 0 }
	reportOneLess := func(n int64) int64 { return n - 1 }

	testCases := []struct {
		name           string
		report         func(n int64) int64
		txSupport      dialect.TxSupport
		countSubmitted bool
		wantWritten    int64
	}{
		{
			name: "none_count_submitted", txSupport: dialect.TxNone, countSubmitted: true,
			report: reportZero, wantWritten: numRecs,
		},
		{name: "noop_zero", txSupport: dialect.TxNoOp, report: reportZero, wantWritten: 0},
		{name: "noop_fewer", txSupport: dialect.TxNoOp, report: reportOneLess, wantWritten: numRecs - 3},
		{name: "full_zero", txSupport: dialect.TxFull, report: reportZero, wantWritten: 0},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			grip, drvr, _ := newNoTxGrip(t, 200)
			createNoTxTable(t, grip.db)
			drvr.txSupport = tc.txSupport
			drvr.countSubmitted = tc.countSubmitted
			drvr.execScript = func(_ int64, run func() (int64, error)) (int64, error) {
				n, err := run()
				return tc.report(n), err
			}

			ctx := t.Context()
			conn, err := grip.db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })

			bi, err := drvr.NewBatchInsert(ctx, "test", conn, conn, nil, noTxTbl, noTxRecMeta().Names())
			require.NoError(t, err)
			for i := range numRecs {
				bi.RecordCh <- noTxRecord(i)
			}
			close(bi.RecordCh)
			for err = range bi.ErrCh {
				require.NoError(t, err)
			}

			require.Equal(t, tc.wantWritten, bi.Written())
			require.Equal(t, int64(numRecs), bi.Acknowledged())
			require.Zero(t, bi.Unconfirmed())
			require.Equal(t, int64(numRecs), rowCount(t, grip.db))
		})
	}
}

// TestBatchInsert_CancelInFlight verifies that Cancel, while a batch's Exec
// is blocked, stops the batch inserter promptly, and that InFlight reports
// the blocked Exec.
func TestBatchInsert_CancelInFlight(t *testing.T) {
	grip, drvr, _ := newNoTxGrip(t, 20) // Batches of 10 rows.
	createNoTxTable(t, grip.db)
	drvr.stall = make(chan struct{})
	t.Cleanup(func() { close(drvr.stall) })
	drvr.execEntered = make(chan struct{}, 1)

	ctx := t.Context()
	conn, err := grip.db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	bi, err := drvr.NewBatchInsert(ctx, "test", conn, conn, nil, noTxTbl, noTxRecMeta().Names())
	require.NoError(t, err)
	require.False(t, bi.InFlight())
	for i := range 10 {
		bi.RecordCh <- noTxRecord(i)
	}
	select {
	case <-drvr.execEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Exec did not start")
	}
	require.True(t, bi.InFlight())

	bi.Cancel()
	var errs []error
	done := make(chan struct{})
	go func() {
		defer close(done)
		for err := range bi.ErrCh {
			errs = append(errs, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("batch inserter did not stop after Cancel")
	}

	require.Len(t, errs, 1)
	require.ErrorIs(t, errs[0], context.Canceled)
	require.False(t, bi.InFlight())
	require.Zero(t, bi.Acknowledged())
	require.Zero(t, bi.Written())
	// The default classifier counts a batch canceled mid-Exec as unconfirmed.
	require.Equal(t, int64(10), bi.Unconfirmed())
	require.NoError(t, t.Context().Err(), "Cancel must not cancel the parent ctx")
}

// TestDBWriter_NoTx_CreatedTableNamed verifies that when a write fails after
// the create hook created the destination table, the error says that the
// table may have been created by this command, and that it doesn't say so
// when the table already existed.
func TestDBWriter_NoTx_CreatedTableNamed(t *testing.T) {
	const tblClause = "the table may have been created by this command"

	testCases := []struct {
		name    string
		exists  bool
		wantErr string
	}{
		{
			name:    "created",
			wantErr: "insert into notx: 100 rows written; " + tblClause + ": server rejected the statement",
		},
		{
			name:    "existed",
			exists:  true,
			wantErr: "insert into notx: 100 rows written: server rejected the statement",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			grip, drvr, _ := newNoTxGrip(t, 200) // Batches of 100 rows.
			if tc.exists {
				createNoTxTable(t, grip.db)
			}
			drvr.execScript = failSecondExec(errz.New("server rejected the statement"), false)
			drvr.classifier = func(error, bool) driver.ExecErrClass { return driver.ExecErrRejected }

			written, err := writeNoTx(t, grip, 300, libsq.DBWriterCreateTableIfNotExistsHook(noTxTbl))
			require.Error(t, err)
			require.Equal(t, tc.wantErr, err.Error())
			require.Equal(t, int64(100), written)
			require.Equal(t, int64(100), rowCount(t, grip.db))
		})
	}
}

// TestDBWriter_NoTx_HookSeesEarlierWrite verifies that without real
// transactions, a hook's check sees what an earlier hook wrote: the second hook
// finds the table that the first one created.
func TestDBWriter_NoTx_HookSeesEarlierWrite(t *testing.T) {
	grip, _, _ := newNoTxGrip(t, 200)
	hook := libsq.DBWriterCreateTableIfNotExistsHook(noTxTbl)
	written, err := writeNoTx(t, grip, 3, hook, hook)
	require.NoError(t, err)
	require.Equal(t, int64(3), written)
}

// TestDBWriter_NoTx_CheckOnlyHook verifies that a hook can have no Write.
func TestDBWriter_NoTx_CheckOnlyHook(t *testing.T) {
	grip, _, _ := newNoTxGrip(t, 200)
	createNoTxTable(t, grip.db)
	var checked bool
	hook := libsq.DBWriterPreWriteHook{Check: func(context.Context, driver.Grip, sqlz.DB) (bool, error) {
		checked = true
		return true, nil
	}}
	written, err := writeNoTx(t, grip, 3, hook)
	require.NoError(t, err)
	require.True(t, checked)
	require.Equal(t, int64(3), written)
}

// TestDBWriter_NoTx_RowCountsSingular verifies that a count of 1 in the
// partial-write error is singular: one row written, and a one-row batch
// unconfirmed.
func TestDBWriter_NoTx_RowCountsSingular(t *testing.T) {
	grip, drvr, _ := newNoTxGrip(t, 2) // Batches of 1 row.
	createNoTxTable(t, grip.db)
	execErr := errz.New("status lost")
	drvr.execScript = failSecondExec(execErr, true)

	written, err := writeNoTx(t, grip, 3)
	require.Error(t, err)
	require.Equal(t, int64(1), written)
	require.Equal(t, "insert into notx: 1 row written; 1 row in an unconfirmed batch: status lost",
		err.Error())
}

// TestDBWriter_NoTx_CreateHookFails verifies that when the create hook
// fails after it tried to create the table, Open returns the partial-write
// error, which says that the table may have been created, and Wait returns
// the same error.
func TestDBWriter_NoTx_CreateHookFails(t *testing.T) {
	grip, _, _ := newNoTxGrip(t, 200)
	hookErr := errz.New("create failed")
	hook := func(context.Context, record.Meta, driver.Grip, sqlz.DB) (bool, error) {
		return true, hookErr
	}

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	w := libsq.NewDBWriter("test", grip, noTxTbl, 16, libsq.DBWriterPreWriteHook{Write: hook})
	_, _, openErr := w.Open(ctx, cancel, noTxRecMeta())
	require.Error(t, openErr)
	require.ErrorIs(t, openErr, hookErr)
	require.Equal(t,
		"insert into notx: 0 rows written; the table may have been created by this command: create failed",
		openErr.Error())

	_, waitErr := waitWithin(t, w, 5*time.Second)
	require.ErrorIs(t, waitErr, openErr, "Wait must return the error that Open returned")
	require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")
}

// limitedFakeSQLDriver is a fakeSQLDriver that implements
// driver.BatchByteLimiter: the value oversize counts 1000, and any other
// value 1, against a budget of 500.
type limitedFakeSQLDriver struct {
	*fakeSQLDriver
	oversize any
}

// MaxBatchParamBytes implements driver.BatchByteLimiter.
func (d *limitedFakeSQLDriver) MaxBatchParamBytes() int64 { return 500 }

// ParamSize implements driver.BatchByteLimiter.
func (d *limitedFakeSQLDriver) ParamSize(_ int, v any) int64 {
	if v == d.oversize {
		return 1000
	}
	return 1
}

func (d *limitedFakeSQLDriver) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	bi, err := driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
	d.bi = bi
	return bi, err
}

// TestDBWriter_NoTx_OversizeRow verifies that a row over the driver's
// parameter size budget ends the write before submission: the rows of the
// earlier batch stay written, nothing is unconfirmed, and the error names
// the row without its values.
func TestDBWriter_NoTx_OversizeRow(t *testing.T) {
	grip, fake, _ := newNoTxGrip(t, 200) // Batches of 100 rows.
	drvr := &limitedFakeSQLDriver{fakeSQLDriver: fake, oversize: noTxRecord(150)[1]}
	grip.sqlDriver = drvr
	createNoTxTable(t, grip.db)

	written, err := writeNoTx(t, grip, 300)
	require.Error(t, err)
	require.Equal(t,
		"insert into notx: 100 rows written: row 151 exceeds the server's parameter size limit",
		err.Error())
	require.NotContains(t, err.Error(), "val_150")
	require.Equal(t, int64(100), written)
	require.Equal(t, int64(100), drvr.bi.Acknowledged())
	require.Zero(t, drvr.bi.Unconfirmed())
	require.Equal(t, int64(100), rowCount(t, grip.db))
}

// TestDBWriter_NoTx_CreateHookClassified verifies that when the create hook's
// CREATE fails, the error says that the table may have been created unless
// the driver's ExecErrClassifier reports the failure as a rejection, or as
// local: then the server created nothing.
func TestDBWriter_NoTx_CreateHookClassified(t *testing.T) {
	testCases := []struct {
		classifier  driver.ExecErrClassifier
		name        string
		wantCreated bool
	}{
		{name: "default", classifier: nil, wantCreated: true},
		{
			name:        "rejected",
			classifier:  func(error, bool) driver.ExecErrClass { return driver.ExecErrRejected },
			wantCreated: false,
		},
		{
			name:        "unconfirmed",
			classifier:  func(error, bool) driver.ExecErrClass { return driver.ExecErrUnconfirmed },
			wantCreated: true,
		},
		{
			name:        "local",
			classifier:  func(error, bool) driver.ExecErrClass { return driver.ExecErrLocal },
			wantCreated: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			grip, drvr, _ := newNoTxGrip(t, 200)
			drvr.classifier = tc.classifier
			drvr.createErr = errz.New("create refused")

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			w := libsq.NewDBWriter("test", grip, noTxTbl, 16, libsq.DBWriterCreateTableIfNotExistsHook(noTxTbl))
			_, _, openErr := w.Open(ctx, cancel, noTxRecMeta())
			require.Error(t, openErr)
			require.ErrorIs(t, openErr, drvr.createErr)
			require.Equal(t, tc.wantCreated,
				strings.Contains(openErr.Error(), "the table may have been created by this command"),
				openErr.Error())

			_, waitErr := waitWithin(t, w, 5*time.Second)
			require.ErrorIs(t, waitErr, openErr)
		})
	}
}

// TestDBWriter_NoTx_BatchFailureCancelsSource verifies that on the
// no-transaction path, when a batch fails while the source has no next record
// to send, the writer reports the failure and cancels the source, rather than
// waiting for a record that may never arrive (gh1841).
func TestDBWriter_NoTx_BatchFailureCancelsSource(t *testing.T) {
	const batchRows = 200
	grip, drvr, begins := newNoTxGrip(t, 2*batchRows)
	createNoTxTable(t, grip.db)
	execErr := errz.New("exec failed")
	drvr.execScript = func(int64, func() (int64, error)) (int64, error) { return 0, execErr }

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	w := libsq.NewDBWriter("test", grip, noTxTbl, 16)
	recCh, errCh, err := w.Open(ctx, cancel, noTxRecMeta())
	require.NoError(t, err)

	// Send exactly one batch, then nothing more, and don't close recCh: as a
	// source query blocked waiting for its next row. The batch fails only
	// once all of it is sent, so sendRecs doesn't take the error.
	sendRecs(t, recCh, errCh, batchRows)

	select {
	case chErr := <-errCh:
		require.ErrorIs(t, chErr, execErr)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "writer did not report the failed batch")
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		require.FailNow(t, "writer did not cancel the source")
	}
	close(recCh)

	_, err = waitWithin(t, w, 5*time.Second)
	require.ErrorIs(t, err, execErr)
	// The counts are right after the select took the inserter's error: the
	// failed batch's rows are unconfirmed, and none were written.
	pwe, ok := errors.AsType[*libsq.PartialWriteError](err)
	require.True(t, ok, "want *libsq.PartialWriteError, got: %v", err)
	require.Zero(t, pwe.Written)
	require.Equal(t, int64(batchRows), pwe.Unconfirmed)
	require.Zero(t, begins.Load(), "BeginTx must not be called")
	require.Zero(t, grip.db.Stats().InUse, "conn still in use after Wait returned")
}
