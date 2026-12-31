package sqlserver

import (
	"context"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/require"
)

// TestMayWrite_KeepsTx verifies what the driver makes of a batch that was canceled.
func TestMayWrite_KeepsTx(t *testing.T) {
	testCases := []struct {
		batch     string
		mayWrite  bool
		wantKeeps bool
	}{
		{"", false, false},
		{"SELECT 1", false, true},
		{"select [insert], 'DELETE', \"drop\" from t -- UPDATE", false, true},
		{"WITH c AS (SELECT 1 a) SELECT * FROM c", false, true},
		{"(SELECT 1) UNION (SELECT 2)", false, true},
		{"DECLARE @a INT = 1; SET @a = 2; PRINT @a", false, true},
		{"WAITFOR DELAY '00:00:01'", false, true},
		{"BEGIN TRANSACTION", false, false},
		{"ROLLBACK", false, false},

		{"INSERT INTO t VALUES (1)", true, true},
		{"insert t values (1)", true, true},
		{"; DELETE FROM t", true, true},
		{"MERGE t USING u ON 1 = 1 WHEN MATCHED THEN DELETE;", true, true},
		{"WITH c AS (SELECT 1 a) UPDATE c SET a = 2", true, true},
		{"SELECT * INTO u FROM t", true, true},
		{"CREATE TABLE t (a INT)", true, true},
		{"TRUNCATE TABLE t", true, true},
		{"DBCC CHECKIDENT ('t', RESEED, 1)", true, true},
		{"SELECT 1 DELETE FROM t", true, true},
		{"IF 1 = 1 DROP TABLE t", true, true},

		{"SELECT NEXT VALUE FOR s", true, true},
		{"DECLARE @h INT END CONVERSATION @h", true, true},
		{"DECLARE @h INT; BEGIN DIALOG @h FROM SERVICE a TO SERVICE 'b'", true, false},
		{"SELECT 1RECONFIGURE", true, true},
		{"SELECT 1INSERT INTO t VALUES (1)", true, true},
		{"SELECT 1COMMIT", true, false},
		{"SELECT 1 FROM t ORDER BY a OFFSET 1 ROWS FETCH NEXT 2 ROWS ONLY", false, true},
		{"SELECT 'unterminated", true, false},

		// These words aren't reserved, so they can be names.
		{"SELECT signature, sensitivity, t.dialog, t.conversation FROM t", false, true},
		{"SELECT id, enable, disable FROM t WHERE send = 1 ORDER BY enable", false, true},
		{"SELECT send FROM t JOIN u ON send = b", false, true},
		{"SELECT receive, MAX(receive), receive * 2 FROM t WHERE receive IN (1) AND receive > 0", false, true},
		{"SELECT a, CASE WHEN a = 1 THEN 1 END conversation FROM t", false, true},
		{"SELECT value, next FROM t", false, true},
		{"SELECT * FROM t INNER MERGE JOIN u ON a = b OPTION (MERGE JOIN, MERGE UNION)", false, true},

		{"SELECT 1 ADD SIGNATURE TO p BY CERTIFICATE c", true, true},
		{"SELECT 1 ADD SENSITIVITY CLASSIFICATION TO t.a WITH (LABEL = 'x')", true, true},
		{"SELECT 1 DISABLE TRIGGER trg ON t", true, true},
		{"ENABLE TRIGGER trg ON t", true, true},
		{"DECLARE @h INT; SEND ON CONVERSATION @h ('x')", true, true},
		{"DECLARE @h INT; GET CONVERSATION GROUP @h FROM q", true, true},
		{"DECLARE @h INT; MOVE CONVERSATION @h TO @g", true, true},
		{"DECLARE @h INT; BEGIN CONVERSATION TIMER (@h) TIMEOUT = 1", true, false},
		{"RECEIVE * FROM q", true, true},
		{"SET NOCOUNT ON RECEIVE TOP (1) * FROM q", true, true},
		{"WAITFOR (RECEIVE * FROM q), TIMEOUT 1000", true, true},
		{"SELECT 1RECEIVE a FROM q", true, true},
		{"IF 1 = 1 SELECT 1 ELSE RECEIVE @a = a FROM q", true, true},
		{"SELECT * FROM t MERGE t USING u ON 1 = 1 WHEN MATCHED THEN DELETE;", true, true},

		{"COMMIT", true, false},
		{"DELETE FROM t COMMIT", true, false},
		{"INSERT INTO t VALUES (1) BEGIN TRANSACTION INSERT INTO t VALUES (2)", true, false},
		{"INSERT INTO t VALUES (1) SET IMPLICIT_TRANSACTIONS ON INSERT INTO t VALUES (2)", true, false},
		{"EXEC p", true, false},
		{"INSERT INTO t EXECUTE p", true, false},
		{"p 1, 2", true, false}, // A call of procedure p.
		{"[dbo].[p]", true, false},
	}

	d := &driveri{}
	for _, tc := range testCases {
		t.Run(tc.batch, func(t *testing.T) {
			toks := cancelTokens(tc.batch)
			require.Equal(t, tc.mayWrite, mayWrite(toks))
			require.Equal(t, tc.wantKeeps, keepsTx(toks))
			require.Equal(t, tc.mayWrite, d.QueryMayWrite(tc.batch, true))
			require.False(t, d.QueryMayWrite(tc.batch, false))
		})
	}
}

// TestConn_saved_unconfirmed verifies that the driver sends no query for the state of the
// transaction unless the server has confirmed the cancellation. The query could wait forever.
func TestConn_saved_unconfirmed(t *testing.T) {
	c := &conn{dialer: newNetDialer(0)} // It has no mssql.Conn, so a query would panic.
	toks := cancelTokens("INSERT INTO t VALUES (1)")
	err := mssql.Error{Message: "failed"}
	require.True(t, c.saved(t.Context(), toks, err))
	c.inTx.Store(true)
	require.False(t, c.saved(t.Context(), toks, err))

	c.dialer.close()
	require.False(t, c.saved(t.Context(), toks, context.Canceled))
}

// TestConn_Close_bufferInUse verifies that a connection that the driver has closed isn't closed by
// go-mssqldb too. That would let another connection use the buffer that go-mssqldb may still be
// reading into.
func TestConn_Close_bufferInUse(t *testing.T) {
	c := &conn{dialer: newNetDialer(0)} // It has no mssql.Conn, so mssql.Conn.Close would panic.
	c.dialer.close()
	require.NoError(t, c.Close())
}
