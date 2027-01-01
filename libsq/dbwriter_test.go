package libsq_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDBWriter_cancelReleasesConnBeforeWait verifies that when a DBWriter's
// ctx is canceled, Wait does not return until the tx is rolled back and its
// connection is released back to the pool (gh1463).
//
// The DBWriter's tx was begun with the cancelable ctx, so database/sql's own
// Tx.awaitDone goroutine also rolled back the tx on cancel, racing the
// DBWriter's explicit rollback. When awaitDone won, the DBWriter's Rollback
// returned ErrTxDone immediately, Wait returned, and the connection was still
// in use (and then closed) by the awaitDone goroutine. On Windows, a cleanup
// that deleted the DB file in that window failed with a sharing violation.
// The race is timing dependent, so the test runs many iterations.
func TestDBWriter_cancelReleasesConnBeforeWait(t *testing.T) {
	tu.SkipShort(t, true)
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)

	qsink, err := th.QuerySQL(src, nil, "SELECT * FROM actor LIMIT 5")
	require.NoError(t, err)
	require.NotEmpty(t, qsink.Recs)

	destGrip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)
	destDB, err := destGrip.DB(ctx)
	require.NoError(t, err)

	const iterations = 200
	for i := range iterations {
		w := libsq.NewDBWriter("test", destGrip, "actor_copy", 16,
			libsq.DBWriterCreateTableIfNotExistsHook("actor_copy"))
		wCtx, wCancel := context.WithCancel(ctx)
		recCh, _, err := w.Open(wCtx, wCancel, qsink.RecMeta)
		require.NoError(t, err)
		for _, rec := range qsink.Recs {
			recCh <- rec
		}

		wCancel()
		_, err = w.Wait()
		require.Error(t, err)
		require.ErrorIs(t, err, context.Canceled)
		require.NotContains(t, err.Error(), "already been committed or rolled back",
			"iteration %d: tx was rolled back by another goroutine", i)
		require.Zero(t, destDB.Stats().InUse,
			"iteration %d: tx conn still in use after Wait returned", i)
	}
}

// TestDBWriter_cancelWhileWaitingForConn verifies that canceling ctx unblocks
// DBWriter.Open while it waits for a pooled connection. The tx itself is begun
// with a non-cancelable ctx (gh1463), so the wait for a connection must not
// depend on the tx ctx.
func TestDBWriter_cancelWhileWaitingForConn(t *testing.T) {
	grip := newStubGrip(t)
	grip.db.SetMaxOpenConns(1)
	held, err := grip.db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	// The hook stops Open before it reaches the stub's batch insert, should
	// Open only get a connection after the cancel (the bug this test catches).
	ctxErrHook := func(ctx context.Context, _ record.Meta, _ driver.Grip, _ sqlz.DB) (bool, error) {
		return false, ctx.Err()
	}
	w := libsq.NewDBWriter("test", grip, "probe", 0, libsq.DBWriterPreWriteHook{Write: ctxErrHook})
	done := make(chan error, 1)
	go func() {
		_, _, openErr := w.Open(ctx, cancel, nil)
		done <- openErr
	}()

	require.Eventually(t, func() bool { return grip.db.Stats().WaitCount > 0 },
		5*time.Second, time.Millisecond, "Open never waited for a connection")
	cancel()

	select {
	case err = <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("Open did not return after ctx was canceled")
	}
}

// TestDBWriter_cancelDuringFinalBatchRollsBack verifies that a cancel that
// arrives after the final batch is written, but before the commit, still rolls
// back the tx. The tx ctx can't be canceled (gh1463), so tx.Commit won't refuse
// on its own; DBWriter must check ctx before committing.
func TestDBWriter_cancelDuringFinalBatchRollsBack(t *testing.T) {
	grip := newStubGrip(t)
	_, err := grip.db.ExecContext(t.Context(), "CREATE TABLE probe (id int)")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	grip.sqlDriver = cancelAfterInsertDriver{cancel: cancel}
	w := libsq.NewDBWriter("test", grip, "probe", 0)
	recCh, _, err := w.Open(ctx, cancel, nil)
	require.NoError(t, err)
	close(recCh)

	_, err = w.Wait()
	require.ErrorIs(t, err, context.Canceled)
	var n int
	require.NoError(t, grip.db.QueryRowContext(t.Context(), "SELECT count(*) FROM probe").Scan(&n))
	require.Zero(t, n, "a canceled DBWriter must not commit")
}

// TestDBWriter_canceledInsertMayBeSaved verifies that if a write is canceled, Wait returns the
// inserter's driver.CanceledWriteError, even though the tx is rolled back. If the write failed for
// another reason, that's the only error.
func TestDBWriter_canceledInsertMayBeSaved(t *testing.T) {
	errMunge := errz.New("munge failed")

	for _, canceled := range []bool{true, false} {
		t.Run(fmt.Sprintf("canceled_%t", canceled), func(t *testing.T) {
			grip := newStubGrip(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			drvr := unknownInsertDriver{started: make(chan struct{})}
			if !canceled {
				drvr.mungeErr = errMunge
			}
			grip.sqlDriver = drvr
			w := libsq.NewDBWriter("test", grip, "probe", 0)
			recCh, _, err := w.Open(ctx, cancel, nil)
			require.NoError(t, err)
			<-drvr.started
			if canceled {
				cancel()
			} else {
				recCh <- record.Record{int64(1)}
			}

			_, err = w.Wait()
			require.Equal(t, canceled, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			if canceled {
				require.ErrorIs(t, err, context.Canceled)
				return
			}
			require.ErrorIs(t, err, errMunge)
			require.NotErrorIs(t, err, context.Canceled)
		})
	}
}

// unknownInsertDriver is a driver.SQLDriver whose BatchInsert runs until it's canceled, and then
// says that the insert may have been saved.
type unknownInsertDriver struct {
	writableSQLDriver
	started  chan struct{}
	mungeErr error
}

func (d unknownInsertDriver) NewBatchInsert(ctx context.Context, _ string, _ *sql.Conn, _ sqlz.DB,
	_ *source.Source, _ string, _ []string,
) (*driver.BatchInsert, error) {
	errCh := make(chan error, 1)
	go func() {
		defer close(errCh)
		close(d.started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // The DBWriter then sees the cancellation before this error.
		errCh <- driver.NewCanceledWriteError(ctx.Err())
	}()
	munge := func(record.Record) error { return d.mungeErr }
	return driver.NewBatchInsert(make(chan []any), errCh, atomic.NewInt64(0), munge), nil
}

// stubGrip is a minimal driver.Grip over a plain SQLite *sql.DB. Only the
// methods that DBWriter uses are implemented.
type stubGrip struct {
	driver.Grip
	sqlDriver driver.SQLDriver
	db        *sql.DB
}

func newStubGrip(t *testing.T) *stubGrip {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(tu.TempDir(t), "stub.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return &stubGrip{db: db, sqlDriver: writableSQLDriver{}}
}

func (g *stubGrip) DB(context.Context) (*sql.DB, error) { return g.db, nil }
func (g *stubGrip) Source() *source.Source              { return &source.Source{Handle: "@stub"} }
func (g *stubGrip) SQLDriver() driver.SQLDriver         { return g.sqlDriver }

// writableSQLDriver is the default stubGrip driver. It supplies only the
// metadata that DBWriter.Open consults, and panics on any other method.
type writableSQLDriver struct {
	driver.SQLDriver
}

func (writableSQLDriver) DriverMetadata() driver.Metadata { return driver.Metadata{IsSQL: true} }

// Dialect returns a dialect with full transactions, the zero TxSupport.
func (writableSQLDriver) Dialect() dialect.Dialect { return dialect.Dialect{} }

// cancelAfterInsertDriver is a driver.SQLDriver whose BatchInsert, once its
// record channel is closed, inserts one row and then cancels the DBWriter's
// ctx before reporting completion.
type cancelAfterInsertDriver struct {
	driver.SQLDriver
	cancel context.CancelFunc
}

func (cancelAfterInsertDriver) DriverMetadata() driver.Metadata { return driver.Metadata{IsSQL: true} }

func (cancelAfterInsertDriver) Dialect() dialect.Dialect { return dialect.Dialect{} }

func (d cancelAfterInsertDriver) NewBatchInsert(ctx context.Context, _ string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, _ string, _ []string,
) (*driver.BatchInsert, error) {
	recCh := make(chan []any)
	errCh := make(chan error, 1)
	go func() {
		defer close(errCh)
		for range recCh { // Drain until DBWriter closes recCh.
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO probe VALUES (1)"); err != nil {
			errCh <- err
			return
		}
		d.cancel()
	}()
	return driver.NewBatchInsert(recCh, errCh, atomic.NewInt64(0), nil), nil
}

// TestDBWriter_batchInsertErrReportedOnce verifies that when the batch inserter
// fails at commit time, the error is reported once: Wait returns it once, and
// it is sent once on the error channel (gh1505).
func TestDBWriter_batchInsertErrReportedOnce(t *testing.T) {
	grip := newStubGrip(t)
	insertErr := errz.New("insert failed")
	grip.sqlDriver = failingBatchInsertDriver{err: insertErr}

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	w := libsq.NewDBWriter("test", grip, "probe", 0)
	recCh, errCh, err := w.Open(ctx, cancel, nil)
	require.NoError(t, err)
	close(recCh)

	_, err = w.Wait()
	require.ErrorIs(t, err, insertErr)
	require.Equal(t, insertErr.Error(), err.Error())

	var gotErrs []error
	for chErr := range errCh {
		gotErrs = append(gotErrs, chErr)
	}
	require.Len(t, gotErrs, 1)
	require.ErrorIs(t, gotErrs[0], insertErr)
}

// failingBatchInsertDriver is a driver.SQLDriver whose BatchInsert, once its
// record channel is closed, reports err.
type failingBatchInsertDriver struct {
	driver.SQLDriver
	err error
}

func (failingBatchInsertDriver) DriverMetadata() driver.Metadata { return driver.Metadata{IsSQL: true} }

func (failingBatchInsertDriver) Dialect() dialect.Dialect { return dialect.Dialect{} }

func (d failingBatchInsertDriver) NewBatchInsert(context.Context, string, *sql.Conn, sqlz.DB,
	*source.Source, string, []string,
) (*driver.BatchInsert, error) {
	recCh := make(chan []any)
	errCh := make(chan error, 1)
	go func() {
		defer close(errCh)
		for range recCh { // Drain until DBWriter closes recCh.
		}
		errCh <- d.err
	}()
	return driver.NewBatchInsert(recCh, errCh, atomic.NewInt64(0), nil), nil
}

// TestLazyDBWriter_opensDestOnlyAfterQuery verifies that a DBWriter from
// NewLazyDBWriter opens the destination only once the source query has run
// without error. Opening a SQLite destination whose file doesn't exist
// creates the file, so a failed query must not open it (gh1599).
func TestLazyDBWriter_opensDestOnlyAfterQuery(t *testing.T) {
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)
	srcGrip := th.Open(src)

	// badSrc has an INTEGER column holding a text value, so a query of it
	// runs, and its first row then fails to scan into an int64. The query
	// fails after it has returned a row, unlike a query of a table that
	// doesn't exist, so this case fails if QuerySQL opens the writer before
	// it scans the first row.
	badSrc := &source.Source{
		Handle:   "@bad_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "bad.db"))),
	}
	_, err := th.OpenDB(badSrc).ExecContext(ctx,
		`CREATE TABLE src (x INTEGER); INSERT INTO src VALUES ('bad_int')`)
	require.NoError(t, err)
	badGrip := th.Open(badSrc)

	testCases := []struct {
		name     string
		grip     driver.Grip
		query    string
		wantErr  bool
		wantRows int64
	}{
		{name: "query_error", grip: srcGrip, query: "SELECT * FROM no_such_table", wantErr: true},
		{name: "first_row_scan_error", grip: badGrip, query: "SELECT x FROM src", wantErr: true},
		{name: "rows", grip: srcGrip, query: "SELECT * FROM actor LIMIT 3", wantRows: 3},
		{name: "no_rows", grip: srcGrip, query: "SELECT * FROM actor WHERE 1 = 0"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			destGrip, err := th.Grips().OpenEphemeral(ctx)
			require.NoError(t, err)

			var opens int
			openDest := func(context.Context) (driver.Grip, error) {
				opens++
				return destGrip, nil
			}

			w := libsq.NewLazyDBWriter("test", destGrip.Source(), destGrip.SQLDriver(), openDest, "actor_copy", 16,
				libsq.DBWriterCreateTableIfNotExistsHook("actor_copy"))
			err = libsq.QuerySQL(ctx, tc.grip, nil, w, nil, tc.query)
			if tc.wantErr {
				require.Error(t, err)
				require.Zero(t, opens, "dest must not be opened when the query fails")
				return
			}

			require.NoError(t, err)
			written, err := w.Wait()
			require.NoError(t, err)
			require.Equal(t, 1, opens)
			require.Equal(t, tc.wantRows, written)
		})
	}
}

// TestDBWriter_waitsForSQLiteWriter verifies that a write waits, up to the busy
// timeout, for another writer of the SQLite file. SQLite waits only if the tx
// takes the write lock before it reads. Otherwise, the write fails at once with
// "database is locked".
//
// By default, the tx takes the lock when it begins, so a write to an existing
// table, which first reads the table's columns, waits (#2259). With
// _txlock=deferred, only a write that creates its table waits, because the check
// for an existing table runs before the tx begins (#2245).
func TestDBWriter_waitsForSQLiteWriter(t *testing.T) {
	for _, journalMode := range []string{"DELETE", "WAL"} {
		for _, tc := range []struct {
			name   string
			exists bool
			params string
		}{
			{name: "existing_table", exists: true},
			{name: "new_table"},
			{name: "new_table_deferred", params: "&_txlock=deferred"},
		} {
			t.Run(journalMode+"/"+tc.name, func(t *testing.T) {
				th := testh.New(t)
				ctx := th.Context
				destGrip := th.Open(&source.Source{
					Handle: "@dest",
					Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "dest.db")+
						"?_busy_timeout=20000&_journal_mode="+journalMode+tc.params),
				})
				destDB, err := destGrip.DB(ctx)
				require.NoError(t, err)
				_, err = destDB.ExecContext(ctx, "CREATE TABLE other (id INTEGER)")
				require.NoError(t, err)
				if tc.exists {
					_, err = destDB.ExecContext(ctx, "CREATE TABLE dest (actor_id INTEGER, first_name TEXT)")
					require.NoError(t, err)
				}

				other, err := destDB.Conn(ctx)
				require.NoError(t, err)
				t.Cleanup(func() { _ = other.Close() })
				_, err = other.ExecContext(ctx, "BEGIN IMMEDIATE; INSERT INTO other VALUES (1)")
				require.NoError(t, err)

				srcGrip := th.Open(th.Source(sakila.SL3))
				hook := libsq.DBWriterCreateTableIfNotExistsHook("dest")
				check := hook.Check
				checked := make(chan struct{})
				hook.Check = func(ctx context.Context, grip driver.Grip, conn sqlz.DB) (bool, error) {
					defer close(checked)
					return check(ctx, grip, conn)
				}
				w := libsq.NewDBWriter("test", destGrip, "dest", 16, hook)
				done := make(chan error, 1)
				go func() {
					queryErr := libsq.QuerySQL(ctx, srcGrip, nil, w, nil,
						"SELECT actor_id, first_name FROM actor LIMIT 5")
					_, waitErr := w.Wait()
					done <- errors.Join(queryErr, waitErr)
				}()

				select {
				case <-checked:
				case err = <-done:
					t.Fatalf("write ended before it checked for the table: %v", err)
				case <-time.After(10 * time.Second):
					t.Fatal("write didn't get to checking for the table")
				}
				// The other writer is still active, so the write must wait.
				select {
				case err = <-done:
					t.Fatalf("write didn't wait for the other writer: %v", err)
				case <-time.After(300 * time.Millisecond):
				}
				_, err = other.ExecContext(ctx, "COMMIT")
				require.NoError(t, err)
				require.NoError(t, <-done)

				var count int
				require.NoError(t, destDB.QueryRowContext(ctx, "SELECT count(*) FROM dest").Scan(&count))
				require.Equal(t, 5, count)
			})
		}
	}
}

// TestLazyDBWriter_nilGrip verifies that DBWriter.Open returns an error,
// rather than panicking, when openDest returns neither a grip nor an error.
func TestLazyDBWriter_nilGrip(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	srcGrip := th.Open(src)

	openDest := func(context.Context) (driver.Grip, error) { return nil, nil } //nolint:nilnil
	w := libsq.NewLazyDBWriter("test", src, th.SQLDriverFor(src), openDest, "actor_copy", 16)
	err := libsq.QuerySQL(th.Context, srcGrip, nil, w, nil, "SELECT * FROM actor LIMIT 1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no destination grip")
	_, err = w.Wait()
	require.NoError(t, err)
}

// TestDBWriter_batchFailureStopsBlockedQuery verifies that when an insert batch
// fails while the source query is waiting for its next row, the DBWriter
// reports the failure and cancels the query, instead of waiting for a row that
// may never arrive (gh1841).
func TestDBWriter_batchFailureStopsBlockedQuery(t *testing.T) {
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)
	srcGrip := th.Open(src)

	destGrip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)
	destDB, err := destGrip.DB(ctx)
	require.NoError(t, err)
	_, err = destDB.ExecContext(ctx, `CREATE TABLE dest (x INTEGER CHECK (x < 0))`)
	require.NoError(t, err)

	// The query returns 500 rows, exactly one SQLite batch for one column
	// (MaxBatchValues is 500), all of which the CHECK constraint rejects. Its
	// next row never arrives: SQLite counts an endless series until the query
	// is canceled. With exactly one batch, no later record is handed to the
	// writer, which could otherwise see the failure while handing it over.
	const query = `SELECT x FROM (WITH RECURSIVE c(x) AS
(SELECT 1 UNION ALL SELECT x+1 FROM c LIMIT 500) SELECT x FROM c)
UNION ALL SELECT count(*) FROM
(WITH RECURSIVE d(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM d) SELECT n FROM d)`

	// The hook inserts a valid row in the writer's tx, so the table is empty
	// afterward only if the tx is rolled back, not committed.
	validRow := func(ctx context.Context, _ record.Meta, _ driver.Grip, tx sqlz.DB) (bool, error) {
		_, err := tx.ExecContext(ctx, `INSERT INTO dest VALUES (-1)`)
		return false, err
	}

	w := libsq.NewDBWriter("test", destGrip, "dest", 16, libsq.DBWriterPreWriteHook{Write: validRow})
	errCh := make(chan error, 1)
	go func() { errCh <- libsq.QuerySQL(ctx, srcGrip, nil, w, nil, query) }()

	select {
	case err = <-errCh:
		require.ErrorContains(t, err, "CHECK constraint failed")
	case <-time.After(time.Minute):
		require.FailNow(t, "query was not stopped after the insert failed")
	}

	_, err = w.Wait()
	require.ErrorContains(t, err, "CHECK constraint failed")

	// The tx was rolled back: the hook's valid row is gone too.
	var count int
	require.NoError(t, destDB.QueryRowContext(ctx, `SELECT count(*) FROM dest`).Scan(&count))
	require.Zero(t, count)
}

// TestDBWriter_duplicateColumnNames verifies that DBWriter creates a destination
// table and inserts rows using MungedNames when a query result contains
// duplicate column names, such as a join on a shared column (gh1630).
func TestDBWriter_duplicateColumnNames(t *testing.T) {
	th := testh.New(t)
	ctx := th.Context
	src := th.Source(sakila.SL3)

	// Join actor and film_actor: both tables have actor_id and last_update.
	qsink, err := th.QuerySQL(src, nil,
		"SELECT * FROM actor JOIN film_actor ON actor.actor_id = film_actor.actor_id LIMIT 5")
	require.NoError(t, err)
	require.Len(t, qsink.Recs, 5)
	wantCols := []string{
		"actor_id", "first_name", "last_name", "last_update",
		"actor_id_1", "film_id", "last_update_1",
	}
	require.Equal(t, wantCols, qsink.RecMeta.MungedNames())

	destGrip, err := th.Grips().OpenEphemeral(ctx)
	require.NoError(t, err)

	writeOnce := func() {
		w := libsq.NewDBWriter("test", destGrip, "joined_actors", 16,
			libsq.DBWriterCreateTableIfNotExistsHook("joined_actors"))
		wCtx, wCancel := context.WithCancel(ctx)
		recCh, _, openErr := w.Open(wCtx, wCancel, qsink.RecMeta)
		require.NoError(t, openErr)
		for _, rec := range qsink.Recs {
			recCh <- rec
		}
		close(recCh)
		affected, waitErr := w.Wait()
		require.NoError(t, waitErr)
		require.Equal(t, int64(len(qsink.Recs)), affected)
	}

	// First insert creates the destination table with munged column names.
	writeOnce()

	// Second insert appends into the existing table with the same munged columns.
	writeOnce()

	destDB, err := destGrip.DB(ctx)
	require.NoError(t, err)
	rows, err := destDB.QueryContext(ctx, "SELECT * FROM joined_actors")
	require.NoError(t, err)
	t.Cleanup(func() { _ = rows.Close() })

	gotCols, err := rows.Columns()
	require.NoError(t, err)
	require.Equal(t, wantCols, gotCols)

	var rowCount int
	for rows.Next() {
		rowCount++
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 10, rowCount)
}
