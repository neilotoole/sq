package driver_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// evLog records, in order, the statement events of a recConn: "prepare n",
// "exec n" and "close n", where n is the statement's row count. It also
// keeps each Exec's args. If failExecAt is positive, the Exec with that
// 1-based number fails with errExecFailed.
type evLog struct {
	evs        []string
	execArgs   [][]any
	execs      int
	failExecAt int
	mu         sync.Mutex
}

// errExecFailed is the error of the Exec that evLog.failExecAt names.
var errExecFailed = errors.New("exec failed")

// execFails counts an Exec, and reports whether it fails.
func (l *evLog) execFails() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.execs++
	return l.execs == l.failExecAt
}

func (l *evLog) add(ev string, args []sqldriver.Value) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evs = append(l.evs, ev)
	if args != nil {
		vals := make([]any, len(args))
		for i, a := range args {
			vals[i] = a
		}
		l.execArgs = append(l.execArgs, vals)
	}
}

func (l *evLog) events() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.evs...)
}

// recConnector is a database/sql Connector whose connections record their
// statement events in log. A statement's query is its row count.
type recConnector struct {
	log *evLog
}

func (c *recConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return &recConn{log: c.log}, nil
}

func (c *recConnector) Driver() sqldriver.Driver { return recDriver{} }

type recDriver struct{}

func (recDriver) Open(string) (sqldriver.Conn, error) { return nil, errors.New("not supported") }

type recConn struct {
	log *evLog
}

func (c *recConn) Prepare(query string) (sqldriver.Stmt, error) {
	c.log.add("prepare "+query, nil)
	return &recStmt{log: c.log, query: query}, nil
}

func (c *recConn) Close() error { return nil }

func (c *recConn) Begin() (sqldriver.Tx, error) { return nil, errors.New("not supported") }

type recStmt struct {
	log   *evLog
	query string
}

func (s *recStmt) Close() error {
	s.log.add("close "+s.query, nil)
	return nil
}

func (s *recStmt) NumInput() int { return -1 }

func (s *recStmt) Exec(args []sqldriver.Value) (sqldriver.Result, error) {
	s.log.add("exec "+s.query, args)
	if s.log.execFails() {
		return nil, errExecFailed
	}
	var n int
	_, _ = fmt.Sscan(s.query, &n)
	return sqldriver.RowsAffected(n), nil
}

func (s *recStmt) Query([]sqldriver.Value) (sqldriver.Rows, error) {
	return nil, errors.New("not supported")
}

// recSQLDriver is a SQLDriver, without transactions, whose insert
// statements run on a recConn. It doesn't implement BatchByteLimiter.
type recSQLDriver struct {
	driver.SQLDriver

	// classified holds the errors passed to its ExecErrClassifier.
	classified []error

	maxBatchValues int
}

func newRecSQLDriver(t *testing.T, maxBatchValues int) *recSQLDriver {
	t.Helper()
	drvr, err := (&sqlite3.Provider{Log: lg.Discard()}).DriverFor(drivertype.SQLite)
	require.NoError(t, err)
	return &recSQLDriver{SQLDriver: drvr.(driver.SQLDriver), maxBatchValues: maxBatchValues}
}

func (d *recSQLDriver) Dialect() dialect.Dialect {
	dl := d.SQLDriver.Dialect()
	dl.TxSupport = dialect.TxNone
	dl.MaxBatchValues = d.maxBatchValues
	return dl
}

// ExecErrClassifier implements driver.ExecErrClassifierProvider.
func (d *recSQLDriver) ExecErrClassifier() driver.ExecErrClassifier {
	return func(err error, _ bool) driver.ExecErrClass {
		d.classified = append(d.classified, err)
		return driver.ExecErrUnconfirmed
	}
}

func (d *recSQLDriver) PrepareInsertStmt(ctx context.Context, db sqlz.DB, _ string, _ []string,
	numRows int,
) (*driver.StmtExecer, error) {
	stmt, err := db.PrepareContext(ctx, strconv.Itoa(numRows))
	if err != nil {
		return nil, err
	}
	exec := func(ctx context.Context, args ...any) (int64, error) {
		res, err := stmt.ExecContext(ctx, args...)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	return driver.NewStmtExecer(stmt, func(record.Record) error { return nil }, exec, nil), nil
}

// limitedSQLDriver is a recSQLDriver that implements BatchByteLimiter: a
// string's size is its length, and any other value's is 0.
type limitedSQLDriver struct {
	*recSQLDriver
	maxBytes int64
}

// MaxBatchParamBytes implements driver.BatchByteLimiter.
func (d *limitedSQLDriver) MaxBatchParamBytes() int64 { return d.maxBytes }

// ParamSize implements driver.BatchByteLimiter.
func (d *limitedSQLDriver) ParamSize(_ int, v any) int64 {
	s, _ := v.(string)
	return int64(len(s))
}

// runBatchInsert inserts recs, rows of an id and a value, through
// DefaultNewBatchInsert with drvr, on a recConn that records its events in
// a new evLog. It returns the BatchInsert, the log, and its error, once the
// inserter is done.
func runBatchInsert(t *testing.T, drvr driver.SQLDriver, recs [][]any) (*driver.BatchInsert, *evLog, error) {
	t.Helper()
	return runBatchInsertLog(t, drvr, recs, &evLog{})
}

// runBatchInsertLog is runBatchInsert, recording the events in log.
func runBatchInsertLog(t *testing.T, drvr driver.SQLDriver, recs [][]any, log *evLog,
) (*driver.BatchInsert, *evLog, error) {
	t.Helper()
	db := sql.OpenDB(&recConnector{log: log})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	bi, err := driver.DefaultNewBatchInsert(t.Context(), "test", drvr, conn, "tbl", []string{"id", "v"})
	require.NoError(t, err)

	var biErr error
send:
	for _, rec := range recs {
		select {
		case bi.RecordCh <- rec:
		case biErr = <-bi.ErrCh:
			break send
		}
	}
	close(bi.RecordCh)
	for err := range bi.ErrCh {
		if biErr == nil {
			biErr = err
		}
	}
	return bi, log, biErr
}

// sizedRows returns a row per size in sizes: an int64 id from 1, and a
// string of that size.
func sizedRows(sizes ...int) [][]any {
	recs := make([][]any, len(sizes))
	for i, n := range sizes {
		recs[i] = []any{int64(i + 1), strings.Repeat("x", n)}
	}
	return recs
}

// flatten returns the values of recs as one slice.
func flatten(recs [][]any) []any {
	var vals []any
	for _, rec := range recs {
		vals = append(vals, rec...)
	}
	return vals
}

// TestDefaultNewBatchInsert_NoLimiterUnchanged checks that for a driver
// without a BatchByteLimiter, the inserter prepares, executes and closes
// statements in the same sequence as before byte-aware batches: a statement
// for the full batch size, and, for a short final batch, a statement for its
// row count, prepared after the full-size statement is closed.
func TestDefaultNewBatchInsert_NoLimiterUnchanged(t *testing.T) {
	testCases := []struct {
		name    string
		numRecs int
		want    []string
	}{
		{"short_final", 7, []string{
			"prepare 3", "exec 3", "exec 3", "close 3", "prepare 1", "exec 1", "close 1",
		}},
		{"exact_multiple", 6, []string{"prepare 3", "exec 3", "exec 3", "close 3"}},
		{"single_short", 2, []string{"prepare 3", "close 3", "prepare 2", "exec 2", "close 2"}},
		{"none", 0, []string{"prepare 3", "close 3"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			drvr := newRecSQLDriver(t, 6) // Batches of 3 rows of 2 values.
			recs := sizedRows(make([]int, tc.numRecs)...)
			bi, log, err := runBatchInsert(t, drvr, recs)
			require.NoError(t, err)
			require.Equal(t, tc.want, log.events())
			require.Equal(t, int64(tc.numRecs), bi.Written())
			require.Equal(t, flatten(recs), flatten(log.execArgs))
		})
	}
}

// TestDefaultNewBatchInsert_ByteLimit checks that with a BatchByteLimiter,
// the pending rows are flushed as a batch before a row that would push them
// over the byte budget, that the inserter keeps the full-size statement and
// at most one short one (reused for the same row count, closed before a
// different count is prepared), and that every statement is closed.
func TestDefaultNewBatchInsert_ByteLimit(t *testing.T) {
	drvr := &limitedSQLDriver{recSQLDriver: newRecSQLDriver(t, 20), maxBytes: 100} // 10 rows per batch.

	// 30+30+30 = 90; a fourth 30 would make 120, so 3 rows go. Then 30+60 =
	// 90; 50 would make 140, so 2 rows go. The final 50+10 = 60 is 2 rows,
	// whose statement is reused.
	recs := sizedRows(30, 30, 30, 30, 60, 50, 10)
	bi, log, err := runBatchInsert(t, drvr, recs)
	require.NoError(t, err)
	require.Equal(t, []string{
		"prepare 10",
		"prepare 3", "exec 3",
		"close 3", "prepare 2", "exec 2",
		"exec 2",
		"close 10", "close 2",
	}, log.events())
	require.Equal(t, int64(len(recs)), bi.Written())
	require.Equal(t, int64(len(recs)), bi.Acknowledged())
	require.Equal(t, flatten(recs), flatten(log.execArgs))
}

// TestDefaultNewBatchInsert_ByteLimitExact checks that a batch whose size
// equals the byte budget is not split.
func TestDefaultNewBatchInsert_ByteLimitExact(t *testing.T) {
	drvr := &limitedSQLDriver{recSQLDriver: newRecSQLDriver(t, 20), maxBytes: 100}
	recs := sizedRows(50, 50, 100)
	bi, log, err := runBatchInsert(t, drvr, recs)
	require.NoError(t, err)
	require.Equal(t, []string{
		"prepare 10",
		"prepare 2", "exec 2",
		"close 10", "close 2", "prepare 1", "exec 1",
		"close 1",
	}, log.events())
	require.Equal(t, int64(3), bi.Written())
}

// TestDefaultNewBatchInsert_ByteLimitCountFlush checks that with a
// BatchByteLimiter whose budget is never reached, batches are still
// flushed at the count-based batch size.
func TestDefaultNewBatchInsert_ByteLimitCountFlush(t *testing.T) {
	drvr := &limitedSQLDriver{recSQLDriver: newRecSQLDriver(t, 20), maxBytes: 1 << 30}
	recs := sizedRows(make([]int, 25)...)
	for i := range recs {
		recs[i][1] = "abcde"
	}
	bi, log, err := runBatchInsert(t, drvr, recs)
	require.NoError(t, err)
	require.Equal(t, []string{
		"prepare 10", "exec 10", "exec 10", "close 10", "prepare 5", "exec 5", "close 5",
	}, log.events())
	require.Equal(t, int64(25), bi.Written())
	require.Equal(t, flatten(recs), flatten(log.execArgs))
}

// TestDefaultNewBatchInsert_OversizeRow checks that a row whose own size
// exceeds the byte budget fails before submission, with an error that names
// the row but not its values: the rows of earlier batches stay written, the
// pending rows aren't submitted, and nothing is unconfirmed.
func TestDefaultNewBatchInsert_OversizeRow(t *testing.T) {
	drvr := &limitedSQLDriver{recSQLDriver: newRecSQLDriver(t, 20), maxBytes: 100}
	recs := sizedRows(40, 40, 40, 0, 40)
	const secret = "SECRET_VALUE"
	recs[3][1] = secret + strings.Repeat("y", 150)

	bi, log, err := runBatchInsert(t, drvr, recs)
	require.Error(t, err)
	require.Equal(t, "row 4 exceeds the server's parameter size limit", err.Error())
	require.NotContains(t, err.Error(), secret)
	require.Equal(t, int64(2), bi.Written())
	require.Equal(t, int64(2), bi.Acknowledged())
	require.Zero(t, bi.Unconfirmed())
	require.False(t, bi.InFlight())
	require.Empty(t, drvr.classified, "a failure before submission isn't classified")
	require.Equal(t, []string{
		"prepare 10",
		"prepare 2", "exec 2",
		"close 10", "close 2",
	}, log.events())
}

// TestDefaultNewBatchInsert_OversizeFirstRow checks that an oversize first
// row writes nothing.
func TestDefaultNewBatchInsert_OversizeFirstRow(t *testing.T) {
	drvr := &limitedSQLDriver{recSQLDriver: newRecSQLDriver(t, 20), maxBytes: 100}
	bi, log, err := runBatchInsert(t, drvr, sizedRows(101))
	require.Error(t, err)
	require.Equal(t, "row 1 exceeds the server's parameter size limit", err.Error())
	require.Zero(t, bi.Written())
	require.Zero(t, bi.Unconfirmed())
	require.Equal(t, []string{"prepare 10", "close 10"}, log.events())
}

// TestDefaultNewBatchInsert_ByteFlushExecFails checks that when the Exec of
// a batch flushed by the byte budget fails, the batch's rows are
// unconfirmed (per the driver's classifier), and the rows of the earlier
// batch stay acknowledged.
func TestDefaultNewBatchInsert_ByteFlushExecFails(t *testing.T) {
	drvr := &limitedSQLDriver{recSQLDriver: newRecSQLDriver(t, 20), maxBytes: 100}
	// Batches of 3 rows and then 2 rows, flushed by the budget (see
	// TestDefaultNewBatchInsert_ByteLimit); the second fails.
	recs := sizedRows(30, 30, 30, 30, 60, 50, 10)
	bi, log, err := runBatchInsertLog(t, drvr, recs, &evLog{failExecAt: 2})
	require.Error(t, err)
	require.ErrorIs(t, err, errExecFailed)
	require.Len(t, drvr.classified, 1)
	require.Equal(t, int64(3), bi.Acknowledged())
	require.Equal(t, int64(3), bi.Written())
	require.Equal(t, int64(2), bi.Unconfirmed())
	require.False(t, bi.InFlight())
	require.Equal(t, []string{
		"prepare 10",
		"prepare 3", "exec 3",
		"close 3", "prepare 2", "exec 2",
		"close 10", "close 2",
	}, log.events())
}

// TestBatchInsert_Counts verifies that Counts never sees a batch in one of the
// counters but not in the other.
func TestBatchInsert_Counts(t *testing.T) {
	db := sql.OpenDB(&recConnector{log: &evLog{}})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	drvr := newRecSQLDriver(t, 2) // Batches of 1 row of 2 values.
	bi, err := driver.DefaultNewBatchInsert(t.Context(), "test", drvr, conn, "tbl", []string{"id", "v"})
	require.NoError(t, err)

	const numRecs = 20_000
	go func() {
		defer close(bi.RecordCh)
		for i := range numRecs {
			bi.RecordCh <- []any{int64(i), ""}
		}
	}()

	for done := false; !done; {
		select {
		case err = <-bi.ErrCh:
			require.NoError(t, err)
			done = true
		default:
		}
		written, acked, unconfirmed := bi.Counts()
		require.Equal(t, written, acked)
		require.Zero(t, unconfirmed)
	}
	written, _, _ := bi.Counts()
	require.EqualValues(t, numRecs, written)
}
