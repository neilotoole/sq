package postgres

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// longLimit is a cancel limit that no test should reach.
const longLimit = time.Minute

// TestCancel_Outcome verifies that the error of a statement that was canceled says
// whether its changes may have been saved.
func TestCancel_Outcome(t *testing.T) {
	t.Parallel()
	const insert, insertReturning = "INSERT INTO a SELECT 1", "INSERT INTO a SELECT 1 RETURNING b"

	testCases := []struct {
		name string
		sql  string
		on   onCancel

		// begin is true if the statement is in a transaction.
		begin bool

		// query is true for QuerySQL instead of ExecSQL.
		query bool

		// started is true if the server sends a row before the cancellation.
		started bool

		wantAffected int64
		wantErr      bool
		wantUnknown  bool
	}{
		{name: "exec_stopped", sql: insert, on: stops, wantErr: true},
		{name: "exec_completes", sql: insert, on: completes, wantAffected: 3},
		{name: "exec_no_answer", sql: insert, on: ignores, wantErr: true, wantUnknown: true},
		{name: "exec_conn_lost", sql: insert, on: hangsUp, wantErr: true, wantUnknown: true},
		{name: "exec_not_supported", sql: insert, on: hasNoKey, wantErr: true, wantUnknown: true},
		{name: "exec_call_stopped", sql: "CALL a()", on: stops, wantErr: true, wantUnknown: true},
		{name: "exec_do_stopped", sql: "DO $$ BEGIN END $$", on: stops, wantErr: true, wantUnknown: true},
		{name: "exec_vacuum_stopped", sql: "VACUUM", on: stops, wantErr: true, wantUnknown: true},
		{name: "exec_session_ended", sql: insert, on: shutsDown, wantErr: true, wantUnknown: true},
		{
			name: "exec_several_stopped", sql: "BEGIN; INSERT INTO a SELECT 1; COMMIT; SELECT 1", on: stops,
			wantErr: true, wantUnknown: true,
		},
		{name: "select_session_ended", sql: "SELECT 1", query: true, on: shutsDown, wantErr: true},
		{name: "tx_no_answer", sql: insert, begin: true, on: ignores, wantErr: true},
		{name: "tx_call_stopped", sql: "CALL a()", begin: true, on: stops, wantErr: true},
		{name: "tx_commit_no_answer", sql: "COMMIT", begin: true, on: ignores, wantErr: true, wantUnknown: true},
		{name: "query_stopped", sql: insertReturning, query: true, on: stops, wantErr: true},
		{
			name: "query_no_answer", sql: insertReturning, query: true, on: ignores,
			wantErr: true, wantUnknown: true,
		},
		{
			name: "query_started", sql: insertReturning, query: true, started: true, on: stops,
			wantErr: true, wantUnknown: true,
		},
		{name: "select_stopped", sql: "SELECT 1", query: true, on: stops, wantErr: true},
		{name: "select_no_answer", sql: "SELECT 1", query: true, on: ignores, wantErr: true},
		{name: "select_started", sql: "SELECT 1", query: true, started: true, on: stops, wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			limit := longLimit
			if tc.on == ignores {
				limit = 200 * time.Millisecond
			}
			srvr, _, g := openCancel(t, tc.on, limit)
			srvr.sendRow = tc.started

			conn, err := g.db.Conn(t.Context())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }() // The driver can have closed it.
			if tc.begin {
				_, err = conn.ExecContext(t.Context(), "BEGIN")
				require.NoError(t, err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				<-srvr.running
				cancel()
			}()

			start := time.Now()
			var affected int64
			if tc.query {
				err = libsq.QuerySQL(ctx, g, conn, &discardWriter{}, nil, tc.sql)
			} else {
				affected, err = libsq.ExecSQL(ctx, g, conn, tc.sql)
			}
			require.Less(t, time.Since(start), longLimit/2)

			require.Equal(t, tc.wantAffected, affected)
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
		})
	}
}

// TestCancel_NotSent verifies that a statement that isn't sent, because its context was
// canceled before, isn't reported as one that may have been saved. It calls the driver's
// connection, because database/sql checks the context too.
func TestCancel_NotSent(t *testing.T) {
	const insert = "INSERT INTO a SELECT 1"
	testCases := map[string]func(ctx context.Context, c *conn) error{
		"exec": func(ctx context.Context, c *conn) error {
			_, err := c.ExecContext(ctx, insert, nil)
			return err
		},
		"query": func(ctx context.Context, c *conn) error {
			_, err := c.QueryContext(ctx, insert+" RETURNING a", nil)
			return err
		},
		"copy": func(ctx context.Context, c *conn) error {
			_, err := c.Conn().PgConn().CopyFrom(ctx, strings.NewReader("1\n"), "COPY a FROM STDIN")
			return canceledErr(ctx, "COPY a FROM STDIN", false, err)
		},
	}
	for name, write := range testCases {
		t.Run(name, func(t *testing.T) {
			srvr, _, g := openCancel(t, ignores, longLimit)
			sqlConn, err := g.db.Conn(t.Context())
			require.NoError(t, err)
			defer func() { _ = sqlConn.Close() }()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err = withConn(sqlConn, func(c *conn) error { return write(ctx, c) })
			require.Error(t, err)
			require.False(t, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			require.Empty(t, srvr.running)
		})
	}
}

// TestCancel_Begin verifies the error of a BEGIN that's canceled.
func TestCancel_Begin(t *testing.T) {
	srvr, _, g := openCancel(t, stops, longLimit)
	srvr.slowBegin = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-srvr.running
		cancel()
	}()
	_, err := g.db.BeginTx(ctx, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, errz.Has[*driver.CanceledWriteError](err))
}

// TestCancel_Commit verifies the outcome of a transaction's commit if the user interrupts sq,
// although the context of the transaction isn't canceled.
func TestCancel_Commit(t *testing.T) {
	t.Parallel()
	const short = 200 * time.Millisecond

	testCases := []struct {
		name  string
		on    onCancel
		limit time.Duration

		// runTime is how long the commit runs if it isn't canceled. If it's zero, the commit
		// doesn't end by itself.
		runTime time.Duration

		// before is true if sq is interrupted before the commit starts.
		before bool

		readOnly     bool
		wantErr      bool
		wantUnknown  bool
		wantRollback bool
	}{
		{name: "stops", on: stops, limit: longLimit, wantErr: true},
		{name: "completes", on: completes, limit: longLimit},
		// Without the request for more time, sq would exit before the limit.
		{name: "no_answer", on: ignores, limit: shutdown.BaseLimit + time.Second, wantErr: true, wantUnknown: true},
		{name: "conn_lost", on: hangsUp, limit: longLimit, wantErr: true, wantUnknown: true},
		{name: "session_ended", on: shutsDown, limit: longLimit, wantErr: true, wantUnknown: true},
		{name: "rolls_back", on: rollsBack, limit: longLimit, wantErr: true, wantRollback: true},
		// The server can't be asked to cancel the commit, but it still answers.
		{name: "not_supported", on: hasNoKey, limit: longLimit, runTime: short},
		{name: "not_supported_no_answer", on: hasNoKey, limit: short, wantErr: true, wantUnknown: true},
		{name: "read_only", on: ignores, limit: short, readOnly: true, wantErr: true},
		{name: "not_sent", on: ignores, limit: longLimit, before: true, wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srvr, grace, g := openCancel(t, tc.on, tc.limit)
			srvr.runTime = tc.runTime
			tx, err := g.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: tc.readOnly})
			require.NoError(t, err)

			hardStop := make(chan error, 1)
			interrupt := func() { hardStop <- grace.Wait(nil) } // As main does.
			if tc.before {
				go interrupt()
				<-grace.Interrupted()
			} else {
				go func() {
					<-srvr.running
					interrupt()
				}()
			}

			start := time.Now()
			err = tx.Commit()
			require.Less(t, time.Since(start), longLimit/2)
			select {
			case stopErr := <-hardStop:
				require.Fail(t, "sq would have exited", "%v", stopErr)
			default:
			}
			if tc.before {
				require.Empty(t, srvr.running)
			}
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Equal(t, tc.wantRollback, errors.Is(err, pgx.ErrTxCommitRollback))
			require.Equal(t, !tc.wantRollback, errors.Is(err, context.Canceled), "%+v", err)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
		})
	}
}

// TestCancel_CommitConnLost verifies the error if the connection is lost just when the user
// interrupts sq, before the driver has begun to cancel the commit.
func TestCancel_CommitConnLost(t *testing.T) {
	t.Parallel()
	_, _, g := openCancel(t, stops, longLimit)
	sqlConn, err := g.db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { _ = sqlConn.Close() }()

	for range 200 {
		grace := shutdown.New()
		require.NoError(t, withConn(sqlConn, func(c *conn) error {
			ctx, cancel := context.WithCancel(t.Context())
			lost := &tx{
				Tx: lostTx{grace: grace}, conn: &conn{stdlibConn: c.stdlibConn, grace: grace}, ctx: ctx, cancel: cancel,
			}
			err := lost.Commit()
			require.True(t, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			return nil
		}))
	}
}

// lostTx is a transaction whose commit fails because the connection is lost, just after the user
// has interrupted sq.
type lostTx struct {
	sqldriver.Tx
	grace *shutdown.Grace
}

// Commit implements [sqldriver.Tx].
func (t lostTx) Commit() error {
	force := make(chan os.Signal)
	go func() { _ = t.grace.Wait(force) }()
	<-t.grace.Interrupted()
	close(force)
	return io.ErrUnexpectedEOF
}

// TestCancel_CommitNotInterrupted verifies that a commit isn't cut short if the user doesn't
// interrupt sq, and that later statements on the connection are canceled as usual.
func TestCancel_CommitNotInterrupted(t *testing.T) {
	t.Parallel()
	srvr, _, g := openCancel(t, hasNoKey, longLimit)
	srvr.runTime = 200 * time.Millisecond
	conn, err := g.db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	<-srvr.running

	srvr.runTime = 0
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-srvr.running
		cancel()
	}()
	start := time.Now()
	_, err = conn.ExecContext(ctx, "INSERT INTO a SELECT 1")
	require.True(t, errz.Has[*driver.CanceledWriteError](err))
	require.Less(t, time.Since(start), longLimit/2)
}

// TestCancel_Released verifies that nothing is left of a cancellation once the statement
// has ended: neither the connection's deadline, nor the request for more time.
func TestCancel_Released(t *testing.T) {
	t.Parallel()
	const limit = time.Second
	srvr, grace, g := openCancel(t, stops, limit)
	sqlConn, err := g.db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { require.NoError(t, sqlConn.Close()) }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-srvr.running
		cancel()
	}()
	_, err = sqlConn.ExecContext(ctx, "INSERT INTO a SELECT 1")
	require.ErrorIs(t, err, context.Canceled)

	// This takes longer than limit.
	start := time.Now()
	require.Error(t, grace.Wait(nil))
	require.Less(t, time.Since(start), shutdown.HoldLimit/2)
	_, err = sqlConn.ExecContext(t.Context(), "SET a = 1")
	require.NoError(t, err)
}

// TestCancel_DriverWrites verifies the errors of the driver's own methods that write.
func TestCancel_DriverWrites(t *testing.T) {
	t.Parallel()
	testCases := map[string]func(ctx context.Context, d *driveri, db sqlz.DB) error{
		"copy_table": func(ctx context.Context, d *driveri, db sqlz.DB) error {
			_, err := d.CopyTable(ctx, db, tablefq.New("a"), tablefq.New("b"), true)
			return err
		},
		"drop_table": func(ctx context.Context, d *driveri, db sqlz.DB) error {
			return d.DropTable(ctx, db, tablefq.New("a"), false)
		},
		"create_schema": func(ctx context.Context, d *driveri, db sqlz.DB) error {
			return d.CreateSchema(ctx, db, "a")
		},
	}
	for name, write := range testCases {
		for _, on := range []onCancel{stops, ignores} {
			t.Run(name+"_"+string(on), func(t *testing.T) {
				t.Parallel()
				srvr, _, g := openCancel(t, on, 200*time.Millisecond)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() {
					<-srvr.running
					cancel()
				}()
				err := write(ctx, g.drvr, g.db)
				require.ErrorIs(t, err, context.Canceled)
				require.Equal(t, on == ignores, errz.Has[*driver.CanceledWriteError](err))
			})
		}
	}
}

// TestCancel_NextRow verifies the error of a query that's canceled while its rows are
// read. In database/sql, the error of the context usually hides it, but not always.
func TestCancel_NextRow(t *testing.T) {
	t.Parallel()
	srvr, _, g := openCancel(t, stops, longLimit)
	srvr.sendRow = true
	sqlConn, err := g.db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { require.NoError(t, sqlConn.Close()) }()

	require.NoError(t, withConn(sqlConn, func(c *conn) error {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		got, err := c.QueryContext(ctx, "SELECT 1", nil)
		require.NoError(t, err)
		scanner, ok := got.(sqldriver.RowsColumnScanner)
		require.True(t, ok)
		require.NoError(t, scanner.NextRow())
		<-srvr.running
		cancel()
		require.ErrorIs(t, scanner.NextRow(), context.Canceled)
		require.ErrorIs(t, got.Close(), context.Canceled)
		return nil
	}))
}

// TestCancel_ConnUsable verifies that a connection can be used after a statement on it
// was canceled.
func TestCancel_ConnUsable(t *testing.T) {
	srvr, _, g := openCancel(t, stops, longLimit)
	conn, err := g.db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	for range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			<-srvr.running
			cancel()
		}()
		_, err = conn.ExecContext(ctx, "INSERT INTO a SELECT 1")
		require.ErrorIs(t, err, context.Canceled)
		_, err = conn.ExecContext(t.Context(), "SET a = 1")
		require.NoError(t, err)
	}
}

// TestCancel_Deadline verifies that the driver doesn't wait for the server when the
// context's deadline passes.
func TestCancel_Deadline(t *testing.T) {
	_, _, g := openCancel(t, ignores, longLimit)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := g.db.ExecContext(ctx, "INSERT INTO a SELECT 1")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), longLimit/2)
}

// TestCancel_Hold verifies that the driver asks for more time while it waits for the
// server, and says so.
func TestCancel_Hold(t *testing.T) {
	const limit = shutdown.BaseLimit + time.Second
	srvr, grace, g := openCancel(t, ignores, limit)
	shown := make(chan string, 1)
	grace.SetNotify(func(msg string) { shown <- msg })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	hardStop := make(chan error, 1)
	go func() {
		<-srvr.running
		cancel()
		hardStop <- grace.Wait(nil) // As main does.
	}()

	_, err := g.db.ExecContext(ctx, "INSERT INTO a SELECT 1")
	require.True(t, errz.Has[*driver.CanceledWriteError](err))
	require.Equal(t, cancelMsg, <-shown)
	select {
	case err = <-hardStop:
		require.Fail(t, "sq would have exited", "%v", err)
	default:
	}
}

// TestCancel_CopyIn verifies the outcome of a COPY ... FROM STDIN.
func TestCancel_CopyIn(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name string
		on   onCancel

		// wait is true if the COPY is waiting for more data when it's canceled.
		wait bool

		limit       time.Duration
		wantUnknown bool
	}{
		{name: "stops", on: stops, limit: longLimit},
		{name: "ignores", on: ignores, limit: 200 * time.Millisecond, wantUnknown: true},
		{name: "wait_stops", on: stops, wait: true, limit: longLimit},
		{name: "wait_ignores", on: ignores, wait: true, limit: 200 * time.Millisecond, wantUnknown: true},
		// Postgres doesn't act on the request while it waits for data.
		{name: "wait_needs_data", on: needsData, wait: true, limit: longLimit},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srvr, _, g := openCancel(t, tc.on, tc.limit)
			conn, err := g.db.Conn(t.Context())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()

			var data io.Reader = strings.NewReader("1\n")
			if tc.wait {
				pr, pw := io.Pipe()
				defer func() { _ = pw.Close() }()
				data = io.MultiReader(data, pr)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				<-srvr.running
				cancel()
			}()
			start := time.Now()
			_, err = copyIn(ctx, conn, "COPY a FROM STDIN", data)
			require.Less(t, time.Since(start), longLimit/2)
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
		})
	}
}

// TestStmtEffect tests mayWrite, commitsPartway and endsTx.
func TestStmtEffect(t *testing.T) {
	testCases := []struct {
		sql      string
		mayWrite bool
		partway  bool
		canEndTx bool
	}{
		{sql: ""},
		{sql: "-- nothing"},
		{sql: "SELECT 1"},
		{sql: "select 'INSERT', \"into\" from t"},
		{sql: "(SELECT 1) UNION (SELECT 2)"},
		{sql: "TABLE a"},
		{sql: "VALUES (1)"},
		{sql: "SHOW a"},
		{sql: "SELECT a FROM t FOR UPDATE"},
		{sql: "SELECT a FROM t FOR NO KEY UPDATE"},
		{sql: "WITH t AS (SELECT 1) SELECT * FROM t"},
		{sql: "EXPLAIN SELECT 1"},
		{sql: "EXPLAIN UPDATE a SET b = 1"},
		{sql: "EXPLAIN (COSTS off) DELETE FROM a"},
		{sql: `EXPLAIN UPDATE a AS "analyze" SET b = 1`},
		{sql: "EXPLAIN (COSTS off) UPDATE a AS analyze SET b = 1"},
		{sql: "SELECT 1 AS delete, 2 AS update"},
		{sql: "SELECT delete FROM a"},
		{sql: "SELECT DISTINCT insert, update, execute FROM a"},
		{sql: "SELECT x.update, x.delete FROM x WHERE (update IS NULL)"},
		{sql: "SELECT max(update) FROM a ORDER BY update"},
		{sql: "EXPLAIN ANALYSE DELETE FROM a", mayWrite: true},
		{sql: "EXPLAIN ANALYZE VERBOSE UPDATE ONLY a SET b = 1", mayWrite: true},
		{sql: "EXPLAIN ANALYZE EXECUTE a", mayWrite: true},
		{sql: "EXPLAIN (ANALYZE) CREATE TABLE a AS SELECT 1", mayWrite: true},
		{sql: "WITH t AS (SELECT 1) UPDATE \"a\" SET b = 1", mayWrite: true},
		{sql: "WITH t AS (SELECT 1) MERGE INTO a USING t ON true WHEN MATCHED THEN DELETE", mayWrite: true},
		{
			sql:      "WITH RECURSIVE t AS (SELECT 1 AS b) SEARCH DEPTH FIRST BY b SET c DELETE FROM a",
			mayWrite: true,
		},
		{sql: "SELECT INTO b FROM t", mayWrite: true},
		{sql: "SELECT 1. INTO b", mayWrite: true},
		{sql: "SELECT 1 AS distinct INTO b", mayWrite: true},
		{sql: "EXPLAIN ANALYZE SELECT x.as INTO b FROM x", mayWrite: true},
		{
			sql:      "WITH RECURSIVE t AS (SELECT 1 AS b) SEARCH DEPTH FIRST BY b SET key UPDATE a SET c = 1",
			mayWrite: true,
		},
		{sql: `EXPLAIN ("analyze") DELETE FROM a`, mayWrite: true},
		{sql: "EXPLAIN (ANALYZE, COSTS off) DELETE FROM a", mayWrite: true},
		{sql: "WITH t AS (DELETE FROM a RETURNING *) SELECT * FROM t", mayWrite: true},
		{sql: "WITH t AS (UPDATE a SET b = 1 RETURNING *) SELECT * FROM t FOR UPDATE", mayWrite: true},
		{sql: "SELECT a INTO b FROM t", mayWrite: true},
		{sql: "EXPLAIN ANALYZE INSERT INTO a VALUES (1)", mayWrite: true},
		{sql: "/* x */ insert into a values (1)", mayWrite: true},
		{sql: "EXECUTE a", mayWrite: true},
		{sql: "COPY a FROM STDIN", mayWrite: true},
		{sql: "call a()", mayWrite: true, partway: true},
		{sql: "DO $$ BEGIN COMMIT; END $$", mayWrite: true, partway: true},
		{sql: "CREATE INDEX CONCURRENTLY a ON b (c)", mayWrite: true, partway: true},
		{sql: "VACUUM a", mayWrite: true, partway: true},
		{sql: "reindex table a", mayWrite: true, partway: true},
		{sql: "DROP DATABASE a", mayWrite: true, partway: true},
		{sql: "DROP TABLE a", mayWrite: true},
		{sql: "ALTER TABLE a ADD b text", mayWrite: true},
		{sql: "commit", mayWrite: true, canEndTx: true},
		{sql: "END", mayWrite: true, canEndTx: true},
		{sql: "PREPARE TRANSACTION 'a'", mayWrite: true, canEndTx: true},
		{sql: "ROLLBACK", mayWrite: true},
	}
	for _, tc := range testCases {
		t.Run(tc.sql, func(t *testing.T) {
			toks, err := sqlsplit.Tokens(tc.sql, sqlsplit.Postgres())
			require.NoError(t, err)
			require.Equal(t, tc.mayWrite, mayWrite(toks))
			require.Equal(t, tc.partway, commitsPartway(toks))
			require.Equal(t, tc.canEndTx, endsTx(toks))
		})
	}
}

// onCancel is what a cancelServer does with a request to cancel its statement.
type onCancel string

const (
	stops     onCancel = "stops"
	completes onCancel = "completes"
	ignores   onCancel = "ignores"
	hangsUp   onCancel = "hangs_up"
	shutsDown onCancel = "shuts_down"
	hasNoKey  onCancel = "has_no_key" // The client can't make a request.
	rollsBack onCancel = "rolls_back" // The answer to a COMMIT is that it rolled back.
	needsData onCancel = "needs_data" // A COPY goes on until the client ends the data.
)

// cancelServer is a fake Postgres server, for the simple protocol. A BEGIN or a SET
// completes at once, and any other statement runs until it's canceled.
type cancelServer struct {
	// running gets a value when a statement starts to run.
	running chan struct{}

	// canceled gets a value for a request to cancel the statement.
	canceled chan struct{}

	on onCancel

	// slowBegin is true if a BEGIN runs until it's canceled too.
	slowBegin bool

	// sendRow is true if the server sends a row before the statement is canceled.
	sendRow bool

	// runTime is how long a statement runs if it isn't canceled. If it's zero, the statement
	// doesn't end by itself.
	runTime time.Duration
}

// openCancel returns a new cancelServer, and a grip for it with the given limit.
func openCancel(t *testing.T, on onCancel, limit time.Duration) (*cancelServer, *shutdown.Grace, *grip) {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := &cancelServer{running: make(chan struct{}, 1), canceled: make(chan struct{}, 1), on: on}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return // The listener is closed.
			}
			wg.Go(func() {
				defer func() { _ = conn.Close() }()
				defer context.AfterFunc(t.Context(), func() { _ = conn.Close() })()
				s.serve(t, conn)
			})
		}
	})
	t.Cleanup(func() {
		_ = lis.Close()
		wg.Wait()
	})

	grace := shutdown.New()
	d := &driveri{log: lg.Discard(), shutdown: grace, cancelLimit: limit}
	src := &source.Source{
		Handle: "@pg",
		Location: location.Parse(drivertype.Pg, "postgres://alice@"+lis.Addr().String()+
			"/db?sslmode=disable&default_query_exec_mode=simple_protocol"),
	}
	db, err := d.doOpen(t.Context(), src)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return s, grace, &grip{log: d.log, db: db, src: src, drvr: d}
}

// serve answers conn's messages until either side closes the connection.
func (s *cancelServer) serve(t *testing.T, conn net.Conn) {
	t.Helper()
	be := pgproto3.NewBackend(conn, conn)
	startup, err := be.ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := startup.(*pgproto3.CancelRequest); ok {
		select {
		case s.canceled <- struct{}{}:
		default:
		}
		return
	}

	be.Send(&pgproto3.AuthenticationOk{})
	be.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	be.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
	if s.on != hasNoKey {
		be.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{1, 2, 3, 4}})
	}
	txStatus := byte('I')
	for {
		be.Send(&pgproto3.ReadyForQuery{TxStatus: txStatus})
		if be.Flush() != nil {
			return
		}
		msg, err := be.Receive()
		for err == nil && isCopyMsg(msg) {
			msg, err = be.Receive()
		}
		if err != nil {
			return
		}
		query, ok := msg.(*pgproto3.Query)
		switch {
		case !ok:
			return // It's a Terminate.
		case strings.HasPrefix(strings.ToUpper(query.String), "BEGIN") && !s.slowBegin &&
			!strings.Contains(query.String, ";"):
			txStatus = 'T'
			be.Send(&pgproto3.CommandComplete{CommandTag: []byte("BEGIN")})
			continue
		case strings.HasPrefix(query.String, "SET "):
			be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
			continue
		case query.String == "commit": // The one of pgx.
			txStatus = 'I'
		}
		if !s.run(t, be, query.String) {
			return
		}
	}
}

func isCopyMsg(msg pgproto3.FrontendMessage) bool {
	switch msg.(type) {
	case *pgproto3.CopyData, *pgproto3.CopyDone, *pgproto3.CopyFail:
		return true
	default:
		return false
	}
}

// run runs query until it's canceled. It returns false to close the connection.
func (s *cancelServer) run(t *testing.T, be *pgproto3.Backend, query string) bool {
	t.Helper()
	switch {
	case strings.HasPrefix(query, "COPY "):
		be.Send(&pgproto3.CopyInResponse{})
	case s.sendRow:
		be.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
			{Name: []byte("b"), DataTypeOID: pgtype.TextOID, DataTypeSize: -1, TypeModifier: -1},
		}})
		be.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("1")}})
	}
	if be.Flush() != nil {
		return false
	}
	s.running <- struct{}{}

	var ended <-chan time.Time
	if s.runTime > 0 {
		ended = time.After(s.runTime)
	}
	select {
	case <-s.canceled:
	case <-ended:
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte("COMMIT")})
		return true
	case <-t.Context().Done():
		return false
	}
	switch s.on {
	case rollsBack:
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte("ROLLBACK")})
	case stops:
		be.Send(&pgproto3.ErrorResponse{
			Severity: "ERROR", Code: errCodeQueryCanceled, Message: "canceling statement due to user request",
		})
	case completes:
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte("INSERT 0 3")})
	case shutsDown:
		be.Send(&pgproto3.ErrorResponse{
			Severity: "FATAL", Code: "57P01", Message: "terminating connection due to administrator command",
		})
		_ = be.Flush()
		return false
	case hangsUp:
		return false
	case needsData:
		for {
			msg, err := be.Receive()
			if err != nil {
				return false
			}
			if fail, ok := msg.(*pgproto3.CopyFail); ok {
				be.Send(&pgproto3.ErrorResponse{
					Severity: "ERROR", Code: errCodeQueryCanceled, Message: "COPY from stdin failed: " + fail.Message,
				})
				return true
			}
		}
	case ignores, hasNoKey:
		<-t.Context().Done()
		return false
	}
	return true
}

// discardWriter is a libsq.RecordWriter that ignores its records.
type discardWriter struct{ cancelFn context.CancelFunc }

// Open implements libsq.RecordWriter.
func (w *discardWriter) Open(_ context.Context, cancelFn context.CancelFunc, _ record.Meta) (
	chan<- record.Record, <-chan error, error,
) {
	w.cancelFn = cancelFn
	recCh := make(chan record.Record)
	go func() {
		for range recCh {
		}
	}()
	return recCh, make(chan error), nil
}

// Wait implements libsq.RecordWriter.
func (w *discardWriter) Wait() (int64, error) {
	w.cancelFn()
	return 0, nil
}
