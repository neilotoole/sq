package postgres_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestCancel verifies that canceling a write stops it on the server, that nothing is
// saved, and that the error doesn't say otherwise.
func TestCancel(t *testing.T) {
	// slow is longer than the test waits for the statement to stop.
	const slow = "pg_sleep(60)"

	exec := func(stmt string) func(context.Context, *scriptTest, sqlz.DB) error {
		return func(ctx context.Context, st *scriptTest, db sqlz.DB) error {
			_, err := libsq.ExecSQL(ctx, st.grip, db, stmt)
			return err
		}
	}

	testCases := []struct {
		write func(ctx context.Context, st *scriptTest, db sqlz.DB) error
		name  string

		// setup is an additional statement to run first.
		setup string

		// running is the query to wait for, if write has others before it.
		running string

		// minVersion is the version of Postgres that has the statement, if it's new.
		minVersion string

		// wantRows is the number of rows in table t afterwards.
		wantRows    int64
		wantUnknown bool
	}{
		{name: "insert", write: exec("INSERT INTO t SELECT 'x' FROM (SELECT " + slow + ") s")},
		{name: "create_table_as", write: exec("CREATE TABLE u AS SELECT 'x' FROM (SELECT " + slow + ") s")},
		{
			name: "call", minVersion: "v11.0.0",
			setup: "CREATE PROCEDURE p() LANGUAGE plpgsql AS $$ BEGIN\n" +
				"INSERT INTO t VALUES ('x'); COMMIT; PERFORM " + slow + "; END $$;",
			write: exec("CALL p()"), wantRows: 1, wantUnknown: true,
		},
		{
			name: "returning",
			write: func(ctx context.Context, st *scriptTest, db sqlz.DB) error {
				recw := output.NewRecordWriterAdapter(ctx, &testh.RecordSink{})
				return libsq.QuerySQL(ctx, st.grip, db, recw, nil,
					"INSERT INTO t SELECT 'x' FROM (SELECT "+slow+") s RETURNING a")
			},
		},
		{
			name: "copy_table",
			write: func(ctx context.Context, st *scriptTest, db sqlz.DB) error {
				_, err := st.grip.SQLDriver().CopyTable(ctx, db,
					tablefq.New("slow_view"), tablefq.New("u"), true)
				return err
			},
		},
		{
			// The trigger runs when the transaction is committed.
			name: "commit", running: "commit",
			setup: "CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN\n" +
				"PERFORM " + slow + "; RETURN NULL; END $$;\n" +
				"CREATE CONSTRAINT TRIGGER tr AFTER INSERT ON t DEFERRABLE INITIALLY DEFERRED\n" +
				"FOR EACH ROW EXECUTE PROCEDURE f();",
			write: func(ctx context.Context, _ *scriptTest, db sqlz.DB) error {
				conn, ok := db.(*sql.Conn)
				if !ok {
					return errz.Errorf("unexpected type %T", db)
				}
				tx, err := conn.BeginTx(ctx, nil)
				if err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "INSERT INTO t VALUES ('x')"); err != nil {
					return errz.Append(err, tx.Rollback())
				}
				return tx.Commit()
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			if tc.minVersion != "" && !st.th.DBSemverAtLeast(sakila.Pg, tc.minVersion) {
				t.Skipf("Requires Postgres %s", tc.minVersion)
			}
			_, err := st.exec("CREATE TABLE t (a text);\n" +
				"CREATE VIEW slow_view AS SELECT 'x'::text AS a FROM (SELECT " + slow + ") s;")
			require.NoError(t, err)
			if tc.setup != "" {
				_, err = st.exec(tc.setup)
				require.NoError(t, err)
			}

			db, err := st.grip.DB(st.th.Context)
			require.NoError(t, err)
			conn, err := db.Conn(st.th.Context)
			require.NoError(t, err)
			defer func() { require.NoError(t, conn.Close()) }()
			_, err = conn.ExecContext(st.th.Context, "SET search_path TO "+st.schema)
			require.NoError(t, err)
			var pid int
			require.NoError(t, conn.QueryRowContext(st.th.Context, "SELECT pg_backend_pid()").Scan(&pid))
			isRunning := func() bool {
				var n int
				require.NoError(t, db.QueryRowContext(st.th.Context,
					"SELECT count(*) FROM pg_stat_activity WHERE pid = $1 AND state = 'active' AND $2::text IN ('', query)",
					pid, tc.running).Scan(&n))
				return n > 0
			}

			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			errCh := make(chan error, 1)
			go func() { errCh <- tc.write(ctx, st, conn) }()
			for deadline := time.Now().Add(30 * time.Second); !isRunning() || st.rowCount(t) != tc.wantRows; {
				require.True(t, time.Now().Before(deadline), "statement didn't start")
				time.Sleep(20 * time.Millisecond)
			}

			cancel()
			select {
			case err = <-errCh:
			case <-time.After(30 * time.Second):
				require.Fail(t, "statement not canceled")
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			require.False(t, isRunning())
			require.Equal(t, tc.wantRows, st.rowCount(t))
			// Some of the statements create it.
			hasU, err := st.grip.SQLDriver().TableExists(st.th.Context, conn, "u")
			require.NoError(t, err)
			require.False(t, hasU)

			// The connection is still usable.
			var one int
			require.NoError(t, conn.QueryRowContext(st.th.Context, "SELECT 1").Scan(&one))
		})
	}
}
