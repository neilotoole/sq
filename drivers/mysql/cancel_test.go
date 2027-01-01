package mysql_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCancel verifies that canceling a write stops it on the server, that nothing is
// saved, and that the error doesn't say otherwise.
func TestCancel(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	exec := func(stmt string) func(context.Context, *scriptTest, sqlz.DB) error {
		return func(ctx context.Context, st *scriptTest, db sqlz.DB) error {
			_, err := libsq.ExecSQL(ctx, st.grip, db, stmt)
			return err
		}
	}

	// Table t is empty, and each write waits for a lock on table locked.
	testCases := []struct {
		write func(ctx context.Context, st *scriptTest, db sqlz.DB) error
		name  string

		// mariaVer is the version of MariaDB that has the statement, if MySQL doesn't.
		mariaVer string

		// wantRows is the number of rows in table t afterwards.
		wantRows    int64
		wantUnknown bool
	}{
		{name: "insert", write: exec("INSERT INTO t SELECT a FROM locked FOR UPDATE")},
		{name: "update", write: exec("UPDATE locked SET a = 2")},
		{name: "alter_table", write: exec("ALTER TABLE locked ADD b INT")},
		{name: "call", write: exec("CALL p()"), wantRows: 1, wantUnknown: true},
		{
			name: "block", mariaVer: "v10.3.0",
			write:    exec("BEGIN NOT ATOMIC INSERT INTO t VALUES (1); UPDATE locked SET a = 2; END"),
			wantRows: 1, wantUnknown: true,
		},
		{
			name: "returning", mariaVer: "v10.5.0",
			write: func(ctx context.Context, st *scriptTest, db sqlz.DB) error {
				recw := output.NewRecordWriterAdapter(ctx, &testh.RecordSink{})
				return libsq.QuerySQL(ctx, st.grip, db, recw, nil,
					"INSERT INTO t SELECT a FROM locked FOR UPDATE RETURNING a")
			},
			// The server sends the columns of the result before it runs the statement.
			wantUnknown: true,
		},
		{
			name: "prepared",
			write: func(ctx context.Context, _ *scriptTest, db sqlz.DB) error {
				_, err := db.ExecContext(ctx, "INSERT INTO t SELECT a FROM locked WHERE a > ? FOR UPDATE", 0)
				return err
			},
		},
		{
			name: "drop_table",
			write: func(ctx context.Context, st *scriptTest, db sqlz.DB) error {
				return st.grip.SQLDriver().DropTable(ctx, db, tablefq.New("locked"), false)
			},
		},
		{
			name: "truncate",
			write: func(ctx context.Context, _ *scriptTest, db sqlz.DB) error {
				_, err := db.ExecContext(ctx, "TRUNCATE TABLE locked")
				return err
			},
		},
	}

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					st := newScriptTest(t, handle)
					if tc.mariaVer != "" && (handle != sakila.Maria || !st.th.DBSemverAtLeast(handle, tc.mariaVer)) {
						t.Skipf("Requires MariaDB %s", tc.mariaVer)
					}
					_, err := st.exec("CREATE TABLE t (a INT); CREATE TABLE locked (a INT);\n" +
						"INSERT INTO locked VALUES (1);\n" +
						"DELIMITER //\nCREATE PROCEDURE p() BEGIN\n" +
						"INSERT INTO t VALUES (1); UPDATE locked SET a = 2; END//")
					require.NoError(t, err)

					db, err := st.grip.DB(st.th.Context)
					require.NoError(t, err)
					tx, err := db.BeginTx(st.th.Context, nil)
					require.NoError(t, err)
					defer func() { _ = tx.Rollback() }()
					var one int64
					require.NoError(t, tx.QueryRowContext(st.th.Context,
						"SELECT a FROM "+st.schema+".locked FOR UPDATE").Scan(&one))

					conn, err := db.Conn(st.th.Context)
					require.NoError(t, err)
					defer func() { _ = conn.Close() }()
					_, err = conn.ExecContext(st.th.Context, "USE "+st.schema)
					require.NoError(t, err)
					id := connID(t, st.th, conn)
					processIs := func(cond string) bool {
						var n int
						require.NoError(t, db.QueryRowContext(st.th.Context,
							"SELECT count(*) FROM information_schema.processlist WHERE id = ? AND command "+cond,
							id).Scan(&n))
						return n > 0
					}

					// The command is "Prepare" while the server prepares a statement. If that's canceled,
					// go-sql-driver closes the connection.
					isRunning := func() bool { return processIs("IN ('Query', 'Execute')") }

					// The server answers a statement just before its process list shows the
					// connection as idle.
					waitIdle := func() {
						t.Helper()
						for deadline := time.Now().Add(10 * time.Second); processIs("<> 'Sleep'"); {
							require.True(t, time.Now().Before(deadline), "statement didn't stop")
							time.Sleep(20 * time.Millisecond)
						}
					}

					// Otherwise, the query of connID could be taken for the write.
					waitIdle()

					ctx, cancel := context.WithCancel(st.th.Context)
					defer cancel()
					errCh := make(chan error, 1)
					go func() { errCh <- tc.write(ctx, st, conn) }()
					for deadline := time.Now().Add(20 * time.Second); !isRunning() || st.rowCount(t, "t") != tc.wantRows; {
						require.True(t, time.Now().Before(deadline), "statement didn't start")
						time.Sleep(20 * time.Millisecond)
					}

					cancel()
					select {
					case err = <-errCh:
					case <-time.After(20 * time.Second):
						require.Fail(t, "statement not canceled")
					}
					require.ErrorIs(t, err, context.Canceled)
					require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)

					// If the statement hadn't stopped, it would still be waiting for the lock.
					waitIdle()

					// Without the lock, the statement would complete now, if it hadn't stopped.
					require.NoError(t, tx.Rollback())
					require.Equal(t, tc.wantRows, st.rowCount(t, "t"))
					require.Equal(t, int64(1), st.rowCount(t, "locked WHERE a = 1"))

					// It can't be used if the statement had started to return rows.
					if tc.name != "returning" {
						require.Equal(t, id, connID(t, st.th, conn))
						cols, err := st.grip.SQLDriver().TableColumnTypes(st.th.Context, conn, "locked", nil)
						require.NoError(t, err)
						require.Len(t, cols, 1)
					}
				})
			}
		})
	}
}

// TestCancel_KillIdle verifies that a KILL QUERY for a connection that's idle stops at most
// its next statement, which MySQL 5.6 does. The driver relies on that if a statement ends
// just before the server gets the KILL.
func TestCancel_KillIdle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			db := th.OpenDB(th.Source(handle))
			conn, err := db.Conn(th.Context)
			require.NoError(t, err)
			defer func() { require.NoError(t, conn.Close()) }()
			id := connID(t, th, conn)
			for range 20 {
				_, err = db.ExecContext(th.Context, "KILL QUERY "+strconv.FormatInt(id, 10))
				require.NoError(t, err)
				_, _ = conn.ExecContext(th.Context, "DO 0")
				var n int
				require.NoError(t, conn.QueryRowContext(th.Context, "SELECT count(*) FROM actor").Scan(&n))
			}
		})
	}
}

func connID(t *testing.T, th *testh.Helper, db sqlz.DB) (id int64) {
	t.Helper()
	require.NoError(t, db.QueryRowContext(th.Context, "SELECT CONNECTION_ID()").Scan(&id))
	return id
}

// TestCancel_ServerSession verifies that if a query is canceled after it has returned
// rows, the server ends its connection. Here, a procedure still sleeps.
func TestCancel_ServerSession(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			db := th.OpenDB(th.Source(handle))
			schema := stringz.UniqSuffix("test_session")
			_, err := db.ExecContext(th.Context, "CREATE DATABASE "+schema)
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := db.ExecContext(context.WithoutCancel(th.Context), "DROP DATABASE "+schema)
				require.NoError(t, err)
			})
			_, err = db.ExecContext(th.Context,
				"CREATE PROCEDURE "+schema+".p() BEGIN SELECT CONNECTION_ID(); SELECT SLEEP(60); END")
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(th.Context)
			defer cancel()
			rows, err := db.QueryContext(ctx, "CALL "+schema+".p()")
			require.NoError(t, err)
			var id int64
			for rows.Next() {
				require.NoError(t, rows.Scan(&id))
			}
			require.NotZero(t, id)
			cancel()
			_ = rows.Close()
			require.ErrorIs(t, rows.Err(), context.Canceled)

			require.Eventually(t, func() bool {
				var n int
				err := db.QueryRowContext(th.Context,
					"SELECT count(*) FROM information_schema.processlist WHERE id = ?", id).Scan(&n)
				return err == nil && n == 0
			}, 30*time.Second, 250*time.Millisecond)
		})
	}
}
