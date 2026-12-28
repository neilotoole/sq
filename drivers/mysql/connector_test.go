package mysql_test

import (
	"context"
	sqldriver "database/sql/driver"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestConnector_Wraps verifies that go-sql-driver's connections and rows have the
// methods that connector needs. If they didn't, connector would return them as they
// are, and TestConnector_CloseRows would still pass.
func TestConnector_Wraps(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			conn, err := th.OpenDB(th.Source(handle)).Conn(th.Context)
			require.NoError(t, err)
			defer func() { require.NoError(t, conn.Close()) }()
			require.NoError(t, conn.Raw(func(raw any) error {
				require.Equal(t, "*mysql.cancelConn", fmt.Sprintf("%T", raw))
				queryer, ok := raw.(sqldriver.QueryerContext)
				require.True(t, ok)
				rows, err := queryer.QueryContext(th.Context, "SELECT 1", nil)
				require.NoError(t, err)
				require.Equal(t, "*mysql.cancelRows", fmt.Sprintf("%T", rows))
				_, ok = rows.(sqldriver.RowsColumnScanner)
				require.True(t, ok)
				return rows.Close()
			}))
		})
	}
}

// TestConnector_ServerSession verifies that the server notices that a query was
// canceled, and ends a procedure that sleeps. It doesn't if the client says goodbye,
// by sending COM_QUIT, before it closes the connection.
func TestConnector_ServerSession(t *testing.T) {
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

			// The server checks for that about every five seconds.
			require.Eventually(t, func() bool {
				var n int
				err := db.QueryRowContext(th.Context,
					"SELECT count(*) FROM information_schema.processlist WHERE id = ?", id).Scan(&n)
				return err == nil && n == 0
			}, 30*time.Second, 250*time.Millisecond)
		})
	}
}
