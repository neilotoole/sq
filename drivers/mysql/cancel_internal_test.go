package mysql

import (
	"bufio"
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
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

const (
	// longLimit is a cancel limit that no test should reach.
	longLimit = time.Minute

	// shortLimit is for a server that doesn't answer.
	shortLimit = 200 * time.Millisecond

	insert = "INSERT INTO a SELECT 1"
)

// TestCancel_Outcome verifies that the error of a statement that was canceled says
// whether its changes may have been saved.
func TestCancel_Outcome(t *testing.T) {
	t.Parallel()
	const returning = insert + " RETURNING b"

	testCases := []struct {
		name string
		sql  string
		on   onCancel

		// params are those of the location.
		params string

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
		{name: "exec_completes_first", sql: insert, on: completesFirst, wantAffected: 3},
		{name: "exec_no_answer", sql: insert, on: ignores, wantErr: true, wantUnknown: true},
		{name: "exec_conn_lost", sql: insert, on: hangsUp, wantErr: true, wantUnknown: true},
		{name: "exec_session_ended", sql: insert, on: shutsDown, wantErr: true, wantUnknown: true},
		{name: "exec_kill_refused", sql: insert, on: refuses, wantErr: true, wantUnknown: true},
		{name: "exec_no_id", sql: insert, on: hasNoID, wantErr: true, wantUnknown: true},
		{name: "exec_other_server", sql: insert, on: isOther, wantErr: true, wantUnknown: true},
		{name: "exec_proxy", sql: insert, on: isProxy, wantErr: true, wantUnknown: true},
		{name: "exec_replace_stopped", sql: "CREATE OR REPLACE TABLE a (b INT)", on: stops, wantErr: true, wantUnknown: true},
		{name: "exec_read_only", sql: insert, params: "?rejectReadOnly=true", on: isReadOnly, wantErr: true},
		{
			name: "exec_several_read_only", sql: insert + "; " + insert, params: "?rejectReadOnly=true&multiStatements=true",
			on: isReadOnly, wantErr: true, wantUnknown: true,
		},
		{name: "exec_call_stopped", sql: "CALL a()", on: stops, wantErr: true, wantUnknown: true},
		{
			name: "exec_several_stopped", sql: insert + "; SELECT 1", params: "?multiStatements=true",
			on: stops, wantErr: true, wantUnknown: true,
		},
		{
			name: "exec_body_stopped", sql: "CREATE PROCEDURE a() BEGIN SELECT 1; SELECT 2; END",
			on: stops, wantErr: true,
		},
		{name: "query_stopped", sql: returning, query: true, on: stops, wantErr: true},
		{name: "query_no_answer", sql: returning, query: true, on: ignores, wantErr: true, wantUnknown: true},
		{
			name: "query_started", sql: returning, query: true, started: true, on: stops,
			wantErr: true, wantUnknown: true,
		},
		{name: "select_stopped", sql: "SELECT 1", query: true, on: stops, wantErr: true},
		{name: "select_no_answer", sql: "SELECT 1", query: true, on: ignores, wantErr: true},
		{name: "select_started", sql: "SELECT 1", query: true, started: true, on: stops, wantErr: true},
		{name: "select_started_no_answer", sql: "SELECT 1", query: true, started: true, on: ignores, wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			limit := longLimit
			if tc.on == ignores {
				limit = shortLimit
			}
			srvr, _, g := openCancel(t, tc.on, limit, tc.params)
			srvr.sendRow = tc.started
			ctx := srvr.cancelWhenRunning(t)

			start := time.Now()
			var affected int64
			var err error
			if tc.query {
				err = libsq.QuerySQL(ctx, g, g.db, &discardWriter{}, nil, tc.sql)
			} else {
				affected, err = libsq.ExecSQL(ctx, g, g.db, tc.sql)
			}
			require.Less(t, time.Since(start), longLimit/2)

			require.Equal(t, tc.wantAffected, affected)
			wantKills := int64(1)
			if tc.on == hasNoID || tc.on == isOther || tc.on == isProxy || tc.on == completesFirst {
				wantKills = 0
			}
			require.Equal(t, wantKills, srvr.kills.Load())
			require.Equal(t, tc.on == completes, srvr.absorbs.Load() == 1)
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
		})
	}
}

// TestCancel_Prepared verifies the outcome of a prepared statement.
func TestCancel_Prepared(t *testing.T) {
	t.Parallel()
	for _, on := range []onCancel{stops, ignores} {
		t.Run(string(on), func(t *testing.T) {
			t.Parallel()
			srvr, _, g := openCancel(t, on, shortLimit, "")
			stmt, err := g.db.PrepareContext(t.Context(), insert)
			require.NoError(t, err)
			defer func() { _ = stmt.Close() }()

			_, err = stmt.ExecContext(srvr.cancelWhenRunning(t))
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, on == ignores, errz.Has[*driver.CanceledWriteError](err))
			_, err = stmt.QueryContext(srvr.cancelWhenRunning(t))
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, on == ignores, errz.Has[*driver.CanceledWriteError](err))
		})
	}
}

// TestCancel_NotSent verifies that a statement that isn't sent, because its context was
// canceled before, isn't reported as one that may have been saved. It calls the driver's
// connection, because database/sql checks the context too.
func TestCancel_NotSent(t *testing.T) {
	srvr, _, g := openCancel(t, ignores, longLimit, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	withConn(t, g, func(c *cancelConn) {
		_, err := c.ExecContext(ctx, insert, nil)
		require.Equal(t, context.Canceled, err)
		_, err = c.QueryContext(ctx, insert, nil)
		require.Equal(t, context.Canceled, err)
		require.True(t, c.IsValid())
	})
	require.Empty(t, srvr.running)
	require.Zero(t, srvr.kills.Load())
}

// TestCancel_ConnUsable verifies that a connection can be used after a statement on it
// was canceled, and that nothing is left of the request for more time.
func TestCancel_ConnUsable(t *testing.T) {
	t.Parallel()
	srvr, grace, g := openCancel(t, stops, longLimit, "")
	withConn(t, g, func(c *cancelConn) {
		for range 3 {
			_, err := c.ExecContext(srvr.cancelWhenRunning(t), insert, nil)
			require.ErrorIs(t, err, context.Canceled)
			_, err = c.ExecContext(t.Context(), "SET a = 1", nil)
			require.NoError(t, err)
		}
	})
	start := time.Now()
	require.Error(t, grace.Wait(nil))
	require.Less(t, time.Since(start), shutdown.HoldLimit/2)
}

// TestCancel_KillNotConfirmed verifies that a connection isn't used again if the server
// didn't confirm the request to stop a statement, because it could stop the next one.
func TestCancel_KillNotConfirmed(t *testing.T) {
	srvr, _, g := openCancel(t, completesSilently, shortLimit, "")
	withConn(t, g, func(c *cancelConn) {
		res, err := c.ExecContext(srvr.cancelWhenRunning(t), insert, nil)
		require.NoError(t, err)
		affected, err := res.RowsAffected()
		require.NoError(t, err)
		require.Equal(t, int64(3), affected)
		require.False(t, c.IsValid())
	})
}

// TestCancel_Rows verifies the errors of a query that's canceled while its rows are read,
// and that its connection is closed, so that closing the rows doesn't wait for the rest
// of them. In database/sql, the error of the context usually hides that of NextRow.
func TestCancel_Rows(t *testing.T) {
	t.Parallel()
	for _, on := range []onCancel{stops, ignores, refuses} {
		for _, read := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s_%v", on, read), func(t *testing.T) {
				t.Parallel()
				srvr, _, g := openCancel(t, on, longLimit, "")
				srvr.sendRow = true
				withConn(t, g, func(c *cancelConn) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					rows, err := c.QueryContext(ctx, "SELECT 1", nil)
					require.NoError(t, err)
					scanner, ok := rows.(sqldriver.RowsColumnScanner)
					require.True(t, ok)
					require.NoError(t, scanner.NextRow())
					<-srvr.running
					cancel()
					if read {
						require.ErrorIs(t, scanner.NextRow(), context.Canceled)
					}
					require.ErrorIs(t, rows.Close(), context.Canceled)
					require.False(t, c.IsValid())
				})
				require.Equal(t, int64(1), srvr.kills.Load())
				if on == stops {
					require.False(t, <-srvr.ended)
				}
			})
		}
	}
}

// TestCancel_Resend verifies that the driver asks again if the server loses the request to stop a
// statement, and that the connection can then be used.
func TestCancel_Resend(t *testing.T) {
	t.Parallel()
	srvr, _, g := openCancel(t, losesFirst, longLimit, "")
	withConn(t, g, func(c *cancelConn) {
		start := time.Now()
		_, err := c.ExecContext(srvr.cancelWhenRunning(t), insert, nil)
		require.Less(t, time.Since(start), longLimit/2)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, errz.Has[*driver.CanceledWriteError](err))

		// The server may have got the last request after the statement had ended.
		require.Equal(t, int64(1), srvr.absorbs.Load())
		require.True(t, c.IsValid())
		_, err = c.ExecContext(t.Context(), "SET a = 1", nil)
		require.NoError(t, err)
	})
	require.GreaterOrEqual(t, srvr.kills.Load(), int64(2))
}

// TestCancel_Deadline verifies that the driver doesn't wait for the server when the
// context's deadline passes.
func TestCancel_Deadline(t *testing.T) {
	srvr, _, g := openCancel(t, ignores, longLimit, "")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := g.db.ExecContext(ctx, insert)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, errz.Has[*driver.CanceledWriteError](err))
	require.Less(t, time.Since(start), longLimit/2)
	require.Zero(t, srvr.kills.Load())
}

// TestCancel_Hold verifies that the driver asks for more time while it waits for the
// server, and says so.
func TestCancel_Hold(t *testing.T) {
	t.Parallel()
	for _, product := range []string{"MySQL", "MariaDB"} {
		t.Run(product, func(t *testing.T) {
			t.Parallel()
			srvr, grace, g := openCancel(t, ignores, shutdown.BaseLimit+time.Second, "")
			srvr.version = "12.0.0-" + product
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

			_, err := g.db.ExecContext(ctx, insert)
			require.True(t, errz.Has[*driver.CanceledWriteError](err))
			require.Equal(t, "Waiting for "+product+" to cancel the statement", <-shown)
			select {
			case err = <-hardStop:
				require.Fail(t, "sq would have exited", "%v", err)
			default:
			}
		})
	}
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
				srvr, _, g := openCancel(t, on, shortLimit, "")
				err := write(srvr.cancelWhenRunning(t), g.drvr, g.db)
				require.ErrorIs(t, err, context.Canceled)
				require.Equal(t, on == ignores, errz.Has[*driver.CanceledWriteError](err))
			})
		}
	}
}

// TestCancel_Truncate verifies the outcome of a Truncate that's canceled during its TRUNCATE, which
// commits by itself.
func TestCancel_Truncate(t *testing.T) {
	t.Parallel()
	for _, on := range []onCancel{completes, stops, ignores} {
		t.Run(string(on), func(t *testing.T) {
			t.Parallel()
			srvr, _, g := openCancel(t, on, shortLimit, "")
			affected, err := g.drvr.Truncate(srvr.cancelWhenRunning(t), g.src, "a", true)
			if on == completes {
				require.NoError(t, err)
				require.Equal(t, int64(3), affected) // A real server has 0, and Truncate then counts the rows.
				return
			}
			require.ErrorIs(t, err, context.Canceled)
			require.NotContains(t, err.Error(), "transaction has already")
			require.Equal(t, on == ignores, errz.Has[*driver.CanceledWriteError](err))
		})
	}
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

		// runTime is how long the commit runs if it isn't stopped. If it's zero, the commit
		// doesn't end by itself.
		runTime time.Duration

		// before is true if sq is interrupted before the commit starts.
		before bool

		readOnly    bool
		wantErr     bool
		wantUnknown bool
	}{
		{name: "stops", on: stops, limit: longLimit, wantErr: true},
		{name: "completes", on: completes, limit: longLimit},
		// Without the request for more time, sq would exit before the limit.
		{name: "no_answer", on: ignores, limit: shutdown.BaseLimit + time.Second, wantErr: true, wantUnknown: true},
		{name: "conn_lost", on: hangsUp, limit: longLimit, wantErr: true, wantUnknown: true},
		{name: "session_ended", on: shutsDown, limit: longLimit, wantErr: true, wantUnknown: true},
		// The server can't be asked to stop the commit, but it still answers.
		{name: "proxy", on: isProxy, limit: longLimit, runTime: short},
		{name: "refused", on: refuses, limit: longLimit, runTime: short},
		{name: "proxy_no_answer", on: isProxy, limit: short, wantErr: true, wantUnknown: true},
		{name: "read_only", on: ignores, limit: short, readOnly: true, wantErr: true},
		{name: "not_sent", on: ignores, limit: longLimit, before: true, wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srvr, grace, g := openCancel(t, tc.on, tc.limit, "")
			srvr.slowCommit, srvr.runTime = true, tc.runTime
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
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			if tc.before {
				require.Empty(t, srvr.running)
			}
			// The connection is closed, so nothing is left of the transaction.
			require.Zero(t, g.db.Stats().OpenConnections)
		})
	}
}

// TestCancel_CommitConnLost verifies the error if the connection is lost just when the user
// interrupts sq, before the driver has begun to cancel the commit.
func TestCancel_CommitConnLost(t *testing.T) {
	t.Parallel()
	_, _, g := openCancel(t, stops, longLimit, "")
	for range 200 {
		grace := shutdown.New()
		withConn(t, g, func(c *cancelConn) {
			connector := *c.connector
			connector.grace = grace
			lost := *c
			lost.connector, lost.implConn = &connector, lostConn{implConn: c.implConn, grace: grace}
			err := (&cancelTx{conn: &lost, ctx: t.Context()}).Commit()
			require.True(t, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
		})
	}
}

// lostConn is a connection that's lost during a statement, just after the user has interrupted sq.
type lostConn struct {
	implConn
	grace *shutdown.Grace
}

// ExecContext implements sqldriver.ExecerContext.
func (c lostConn) ExecContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Result, error) {
	force := make(chan os.Signal)
	go func() { _ = c.grace.Wait(force) }()
	<-c.grace.Interrupted()
	close(force)
	return nil, mysql.ErrInvalidConn
}

// TestCancel_CommitNotInterrupted verifies that a commit isn't cut short if the user doesn't
// interrupt sq, and that later statements on the connection are canceled as usual.
func TestCancel_CommitNotInterrupted(t *testing.T) {
	t.Parallel()
	srvr, _, g := openCancel(t, isProxy, longLimit, "")
	srvr.slowCommit, srvr.runTime = true, 200*time.Millisecond
	conn, err := g.db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	<-srvr.running

	srvr.runTime = 0
	start := time.Now()
	_, err = conn.ExecContext(srvr.cancelWhenRunning(t), insert)
	require.True(t, errz.Has[*driver.CanceledWriteError](err))
	require.Less(t, time.Since(start), longLimit/2)
}

// TestCancel_Rollback verifies that a slow rollback doesn't keep sq from exiting once the user
// has interrupted it, and that it's waited for otherwise.
func TestCancel_Rollback(t *testing.T) {
	t.Parallel()
	const rollbackTime = 2 * rollbackLimit
	for _, interrupted := range []bool{true, false} {
		t.Run(strconv.FormatBool(interrupted), func(t *testing.T) {
			t.Parallel()
			srvr, grace, g := openCancel(t, stops, longLimit, "")
			srvr.rollbackTime = rollbackTime
			hardStop := make(chan error, 1)
			tx, err := g.db.BeginTx(t.Context(), nil) // As DBWriter does, its context isn't canceled.
			require.NoError(t, err)
			_, err = tx.ExecContext(srvr.cancelWhenRunning(t), insert)
			require.ErrorIs(t, err, context.Canceled)
			if interrupted {
				go func() { hardStop <- grace.Wait(nil) }()
			}

			start := time.Now()
			require.NoError(t, tx.Rollback())
			took := time.Since(start)
			<-srvr.rollbacks
			if !interrupted {
				require.GreaterOrEqual(t, took, rollbackTime)
				return
			}
			require.Less(t, took, rollbackTime)
			select {
			case err = <-hardStop:
				require.Fail(t, "sq would have exited", "%v", err)
			default:
			}
		})
	}
}

// TestCancel_Limit verifies that the driver waits no longer than its limit, although the server
// stops answering at an awkward time.
func TestCancel_Limit(t *testing.T) {
	t.Parallel()
	const limit = time.Second

	t.Run("after_statement", func(t *testing.T) {
		t.Parallel()
		srvr, _, g := openCancel(t, stallsAfter, limit, "")
		withConn(t, g, func(c *cancelConn) {
			start := time.Now()
			res, err := c.ExecContext(srvr.cancelWhenRunning(t), insert, nil)
			require.NoError(t, err)
			affected, err := res.RowsAffected()
			require.NoError(t, err)
			require.Equal(t, int64(3), affected)
			require.Less(t, time.Since(start), 2*limit)
			require.False(t, c.IsValid())
		})
	})

	t.Run("session", func(t *testing.T) {
		t.Parallel()
		srvr, _, g := openCancel(t, stops, limit, "")
		srvr.stallSession = true
		start := time.Now()
		_, err := g.db.ExecContext(srvr.cancelWhenRunning(t), insert)
		require.True(t, errz.Has[*driver.CanceledWriteError](err))
		require.Less(t, time.Since(start), 3*limit)
	})

	t.Run("closing_rows", func(t *testing.T) {
		t.Parallel()
		srvr, _, g := openCancel(t, ignores, limit, "")
		srvr.sendRow = true
		withConn(t, g, func(c *cancelConn) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rows, err := c.QueryContext(ctx, "SELECT 1", nil)
			require.NoError(t, err)
			<-srvr.running
			time.AfterFunc(200*time.Millisecond, cancel)
			start := time.Now()
			require.ErrorIs(t, rows.Close(), context.Canceled) // It reads the rest of the rows.
			require.Less(t, time.Since(start), 2*limit)
		})
	})
}

func TestGreetingID(t *testing.T) {
	greeting := append([]byte{0, 0, 0, 0, 10}, "9.0\x00\x01\x02\x03\x04salt"...)
	id, ok := greetingID(greeting)
	require.True(t, ok)
	require.Equal(t, uint32(0x04030201), id)
	for n := range len(greeting) - len("salt") {
		_, ok = greetingID(greeting[:n])
		require.False(t, ok, n)
	}
}

// TestStmtEffect tests mayWrite and commitsPartway.
func TestStmtEffect(t *testing.T) {
	testCases := []struct {
		sql      string
		mayWrite bool
		partway  bool
	}{
		{sql: ""},
		{sql: "-- nothing"},
		{sql: "SELECT 1"},
		{sql: "select 'DELETE', `into` from t"},
		{sql: "SELECT REPLACE(a, 'b', 'c'), INSERT(a, 1, 1, 'b') FROM t"},
		{sql: "(SELECT 1) UNION (SELECT 2)"},
		{sql: "TABLE a"},
		{sql: "VALUES ROW(1)"},
		{sql: "SHOW TABLES"},
		{sql: "DESC a"},
		{sql: "DO SLEEP(1)"},
		{sql: "SELECT a FROM t FOR UPDATE"},
		{sql: "SELECT a.delete, 1a.update FROM a"},
		{sql: "SELECT 1. INTO OUTFILE 'a'", mayWrite: true},
		{sql: "SELECT @a. INTO OUTFILE 'a'", mayWrite: true},
		{sql: "WITH t AS (SELECT 1) SELECT * FROM t"},
		{sql: "EXPLAIN SELECT 1"},
		{sql: "EXPLAIN UPDATE a SET b = 1"},
		{sql: "desc DELETE FROM a"},
		{sql: "EXPLAIN ANALYZE DELETE a FROM a JOIN b", mayWrite: true},
		{sql: "SET STATEMENT max_statement_time=1 FOR SELECT 1"},
		{sql: "SET STATEMENT max_statement_time=1 FOR INSERT INTO a VALUES (1)", mayWrite: true},
		{sql: "SET STATEMENT max_statement_time=1 FOR CALL a()", mayWrite: true, partway: true},
		{sql: "SET a = 1", mayWrite: true},
		{sql: "WITH t AS (SELECT 1) DELETE FROM a", mayWrite: true},
		{sql: "WITH t AS (SELECT 1) UPDATE a SET b = 1", mayWrite: true},
		{sql: "SELECT a FROM b INTO OUTFILE 'c'", mayWrite: true},
		{sql: "/* x */ insert into a values (1)", mayWrite: true},
		{sql: "REPLACE INTO a VALUES (1)", mayWrite: true},
		{sql: "LOAD DATA INFILE 'a' INTO TABLE b", mayWrite: true},
		{sql: "ANALYZE DELETE FROM a", mayWrite: true},
		{sql: "commit", mayWrite: true},
		{sql: "BEGIN", mayWrite: true},
		{sql: "BEGIN NOT ATOMIC DELETE FROM a; END", mayWrite: true, partway: true},
		{sql: "IF 1 THEN DELETE FROM a; END IF", mayWrite: true, partway: true},
		{sql: "call a()", mayWrite: true, partway: true},
		{sql: "EXECUTE a", mayWrite: true, partway: true},
		{sql: "OPTIMIZE TABLE a", mayWrite: true, partway: true},
		{sql: "DROP TABLE a", mayWrite: true},
		{sql: "DROP TABLE a, b", mayWrite: true, partway: true},
		{sql: "drop database a", mayWrite: true, partway: true},
		{sql: "CREATE DATABASE a", mayWrite: true},
		{sql: "CREATE OR REPLACE DATABASE a", mayWrite: true, partway: true},
		{sql: "create or replace table a as select 1", mayWrite: true, partway: true},
		{sql: "CREATE OR REPLACE SEQUENCE a", mayWrite: true, partway: true},
		{sql: "CREATE OR REPLACE VIEW a AS SELECT 1, 2", mayWrite: true},
		{sql: "CREATE OR REPLACE USER a", mayWrite: true},
		{sql: "CREATE OR REPLACE USER a, b", mayWrite: true, partway: true},
		{sql: "CREATE USER a, b", mayWrite: true, partway: true},
		{sql: "CREATE TABLE a (b INT, c INT)", mayWrite: true},
		{sql: "ALTER TABLE a ADD b INT, ADD c INT", mayWrite: true},
		{sql: "RENAME TABLE a TO b, c TO d", mayWrite: true, partway: true},
	}
	for _, tc := range testCases {
		t.Run(tc.sql, func(t *testing.T) {
			toks, err := sqlsplit.Tokens(tc.sql, sqlsplit.MySQL())
			require.NoError(t, err)
			require.Equal(t, tc.mayWrite, mayWrite(toks))
			require.Equal(t, tc.partway, commitsPartway(toks))
		})
	}
}

// onCancel is what a cancelServer does if its statement is canceled.
type onCancel string

const (
	stops     onCancel = "stops"
	completes onCancel = "completes"
	ignores   onCancel = "ignores"
	hangsUp   onCancel = "hangs_up"
	shutsDown onCancel = "shuts_down"
	refuses   onCancel = "refuses"   // It has an error for the KILL.
	hasNoID   onCancel = "has_no_id" // It has an error for the query for the ID.
	isOther   onCancel = "is_other"  // The connection for the KILL is to another server.
	isProxy   onCancel = "is_proxy"  // It has connection IDs of its own.

	// isReadOnly refuses the statement as go-sql-driver's rejectReadOnly expects.
	isReadOnly onCancel = "is_read_only"

	// stallsAfter is like completes, but the server doesn't answer the next statement.
	stallsAfter onCancel = "stalls_after"

	// completesFirst is for a statement that completes while the client still connects to
	// send the KILL.
	completesFirst onCancel = "completes_first"

	// losesFirst is like stops, but the first KILL has no effect, although the server confirms it.
	losesFirst onCancel = "loses_first"

	// completesSilently is like completes, but the KILL gets no response.
	completesSilently onCancel = "completes_silently"
)

// cancelServer is a fake MySQL server. A SET completes at once, and any other statement
// runs until it's canceled.
type cancelServer struct {
	// running gets a value when a statement starts to run.
	running chan struct{}

	// killed gets a value for a request to cancel the statement.
	killed chan struct{}

	on      onCancel
	version string

	conns atomic.Int64
	kills atomic.Int64

	// absorbs counts the statements that use up a KILL that may have come too late.
	absorbs atomic.Int64

	// ended gets a value when the first connection ends. The value is true if the client
	// said goodbye.
	ended chan bool

	// sendRow is true if the server sends a row before the statement is canceled.
	sendRow bool

	// rollbackTime is how long a ROLLBACK takes. The rollbacks channel gets a value for each.
	rollbackTime time.Duration
	rollbacks    chan struct{}

	// slowCommit is true if a COMMIT runs until it's stopped too.
	slowCommit bool

	// runTime is how long a statement runs if it isn't stopped. If it's zero, the statement
	// doesn't end by itself.
	runTime time.Duration

	// stallSession is true if the server doesn't end its answer to the query for the ID, except on
	// the first connection.
	stallSession bool
}

// openCancel returns a new cancelServer, and a grip for it with the given limit.
func openCancel(t *testing.T, on onCancel, limit time.Duration, params string) (
	*cancelServer, *shutdown.Grace, *grip,
) {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := &cancelServer{
		running: make(chan struct{}, 1), killed: make(chan struct{}, 1), ended: make(chan bool, 1),
		on: on, version: "9.0.0", rollbacks: make(chan struct{}, 10),
	}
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
				s.serve(t.Context(), &packetConn{Conn: conn, r: bufio.NewReader(conn)})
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
		Handle:   "@my",
		Location: location.Parse(drivertype.MySQL, "mysql://alice@"+lis.Addr().String()+"/db"+params),
	}
	db, _, err := d.doOpen(t.Context(), src)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return s, grace, &grip{log: d.log, db: db, src: src, drvr: d}
}

// cancelWhenRunning returns a context that's canceled when a statement starts to run.
func (s *cancelServer) cancelWhenRunning(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		defer cancel()
		select {
		case <-s.running:
		case <-ctx.Done():
		}
	}()
	return ctx
}

// withConn calls fn with a connection of g.
func withConn(t *testing.T, g *grip, fn func(c *cancelConn)) {
	t.Helper()
	conn, err := g.db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }() // The driver can have closed it.
	require.NoError(t, conn.Raw(func(raw any) error {
		c, ok := raw.(*cancelConn)
		require.True(t, ok)
		fn(c)
		return nil
	}))
}

// serve answers conn's commands until either side closes the connection.
func (s *cancelServer) serve(ctx context.Context, conn *packetConn) {
	const comQuit, comQuery, comPrepare, comExecute, comClose = 1, 3, 0x16, 0x17, 0x19

	connID := s.conns.Add(1)
	if connID > 1 && s.on == completesFirst {
		s.killed <- struct{}{}
		<-ctx.Done()
		return
	}
	greetingID := connID
	if s.on == isProxy {
		greetingID += 100
	}
	conn.send(s.greeting(greetingID))
	if conn.receive() == nil {
		return
	}
	conn.send(okPacket(0))

	quit := false
	defer func() {
		if connID == 1 {
			s.ended <- quit
		}
	}()
	for {
		conn.seq = 0
		cmd := conn.receive()
		if len(cmd) == 0 {
			return
		}
		switch query := string(cmd[1:]); {
		case cmd[0] == comQuit:
			quit = true
			return
		case cmd[0] == comClose:
		case cmd[0] == comPrepare:
			conn.send([]byte{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
		case cmd[0] == comExecute:
			if !s.run(ctx, conn) {
				return
			}
		case cmd[0] != comQuery:
			return
		case strings.HasPrefix(query, "SET "), strings.HasPrefix(query, "START TRANSACTION"),
			query == "COMMIT" && !s.slowCommit:
			conn.send(okPacket(0))
		case query == "ROLLBACK":
			s.rollbacks <- struct{}{}
			select {
			case <-time.After(s.rollbackTime):
			case <-ctx.Done():
			}
			conn.send(okPacket(0))
		case strings.HasPrefix(query, "SELECT COUNT("):
			conn.sendHeader(1)
			conn.send(rowPacket("7"))
			conn.send(eofPacket())
		case query == "DO 0":
			s.absorbs.Add(1)
			if s.on == stallsAfter {
				<-ctx.Done()
				return
			}
			conn.send(okPacket(0))
		case strings.HasPrefix(query, "SELECT CONNECTION_ID()"):
			if s.on == hasNoID {
				conn.send(errPacket(errNumUnknownSysVar, "HY000", "Unknown system variable"))
				continue
			}
			host := "a:1"
			if connID > 1 && s.on == isOther {
				host = "b:1"
			}
			conn.sendHeader(3)
			conn.send(rowPacket(strconv.FormatInt(connID, 10), host, s.version))
			if connID > 1 && s.stallSession {
				<-ctx.Done()
				return
			}
			conn.send(eofPacket())
		case strings.HasPrefix(query, "KILL QUERY "):
			s.kills.Add(1)
			if s.on == refuses || query != "KILL QUERY 1" {
				conn.send(errPacket(1095, "HY000", "You are not owner of thread"))
				continue
			}
			if s.on == losesFirst && s.kills.Load() == 1 {
				conn.send(okPacket(0))
				continue
			}
			select {
			case s.killed <- struct{}{}:
			default: // There's a request already.
			}
			if s.on == completesSilently {
				<-ctx.Done()
				return
			}
			conn.send(okPacket(0))
		default:
			if !s.run(ctx, conn) {
				return
			}
		}
	}
}

// run runs a statement until it's canceled. It returns false to close the connection.
func (s *cancelServer) run(ctx context.Context, conn *packetConn) bool {
	if s.sendRow {
		conn.sendHeader(1)
		conn.send(rowPacket("1"))
	}
	s.running <- struct{}{}
	var ended <-chan time.Time
	if s.runTime > 0 {
		ended = time.After(s.runTime)
	}
	select {
	case <-s.killed:
	case <-ended:
		conn.send(okPacket(0))
		return true
	case <-ctx.Done():
		return false
	}
	switch s.on {
	case completes, completesFirst, completesSilently, stallsAfter:
		conn.send(okPacket(3))
	case hangsUp:
		return false
	case shutsDown:
		conn.send(errPacket(1053, "08S01", "Server shutdown in progress"))
		return false
	case ignores:
		<-ctx.Done()
		return false
	case isReadOnly:
		conn.send(errPacket(1290, "HY000", "The server is running with the --read-only option"))
	case stops, losesFirst, refuses, hasNoID, isOther, isProxy: // The last four don't get here.
		conn.send(errPacket(errNumQueryInterrupted, "70100", "Query execution was interrupted"))
	}
	return true
}

// greeting returns the first packet that the server sends.
func (s *cancelServer) greeting(connID int64) []byte {
	const (
		protocol41, secureConn, pluginAuth = 0x200, 0x8000, 0x80000
		multiStatements                    = 0x10000
		capabilities                       = uint32(protocol41 | secureConn | pluginAuth | multiStatements)
		plugin                             = "mysql_native_password"
	)
	b := append([]byte{10}, s.version+"\x00"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(connID))
	b = append(b, "12345678\x00"...)
	b = binary.LittleEndian.AppendUint16(b, uint16(capabilities&0xffff))
	b = append(b, 45, 2, 0) // The character set, and the status.
	b = binary.LittleEndian.AppendUint16(b, uint16(capabilities>>16))
	b = append(b, 21)
	b = append(b, make([]byte, 10)...)
	return append(b, "123456789012\x00"+plugin+"\x00"...)
}

// packetConn sends and receives packets of the MySQL protocol. An error shows in the
// next call of receive.
type packetConn struct {
	net.Conn
	r   *bufio.Reader
	seq byte
}

func (c *packetConn) send(payload []byte) {
	n := len(payload)
	_, _ = c.Write(append([]byte{byte(n), byte(n >> 8), byte(n >> 16), c.seq}, payload...))
	c.seq++
}

// sendHeader sends what comes before the rows of a result.
func (c *packetConn) sendHeader(cols int) {
	c.send([]byte{byte(cols)})
	for range cols {
		b := rowPacket("def", "", "", "", "b", "")
		// The character set, the length, the type (VARCHAR), the flags, and the decimals.
		c.send(append(b, 12, 45, 0, 255, 0, 0, 0, 0xfd, 0, 0, 0, 0, 0))
	}
	c.send(eofPacket())
}

// receive returns nil if the connection is closed.
func (c *packetConn) receive() []byte {
	var header [4]byte
	if _, err := io.ReadFull(c.r, header[:]); err != nil {
		return nil
	}
	payload := make([]byte, int(header[0])|int(header[1])<<8|int(header[2])<<16)
	if _, err := io.ReadFull(c.r, payload); err != nil {
		return nil
	}
	c.seq = header[3] + 1
	return payload
}

func okPacket(affected byte) []byte { return []byte{0, affected, 0, 2, 0, 0, 0} }

func eofPacket() []byte { return []byte{0xfe, 0, 0, 2, 0} }

func errPacket(code uint16, state, msg string) []byte {
	return append(binary.LittleEndian.AppendUint16([]byte{0xff}, code), "#"+state+msg...)
}

// rowPacket returns a packet with vals, each of which is shorter than 251 bytes.
func rowPacket(vals ...string) (b []byte) {
	for _, val := range vals {
		b = append(append(b, byte(len(val))), val...)
	}
	return b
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
