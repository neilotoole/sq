package oracle

import (
	"context"
	"errors"
	"net"
	"os"
	"reflect"
	"syscall"
	"testing"
	"time"

	goora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/network"
	"github.com/stretchr/testify/require"
)

// TestConn_LastOracleError verifies that go-ora still has the fields that
// conn.lastOracleError reads. TestExecScript_BadConn tests it with a server.
func TestConn_LastOracleError(t *testing.T) {
	session, ok := reflect.TypeFor[goora.Connection]().FieldByName("session")
	require.True(t, ok)
	require.Equal(t, reflect.TypeFor[*network.Session](), session.Type)
	summary, ok := session.Type.Elem().FieldByName("Summary")
	require.True(t, ok)
	require.Equal(t, reflect.TypeFor[*network.SummaryObject](), summary.Type)
	require.IsType(t, 0, network.SummaryObject{}.RetCode)
	require.IsType(t, []byte{}, network.SummaryObject{}.ErrorMessage)

	require.NoError(t, (&conn{Connection: &goora.Connection{}}).lastOracleError())
}

// TestConnectErr verifies the error if go-ora can't connect. It doesn't have go-ora
// connect with a context that's done, because go-ora then has a data race.
func TestConnectErr(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	closed := &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	dialTimeout := &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}

	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want string
	}{
		{"canceled", canceled, closed, "context canceled"},
		{"canceled_dial", canceled, dialTimeout, "context canceled"},
		{"no_answer", expired, closed, "timeout waiting for the server to respond"},
		{
			"no_answer_no_conn", expired, errors.New("attempt to set timeout on closed connection"),
			"timeout waiting for the server to respond",
		},
		{"oracle", expired, network.NewOracleError(12514), network.NewOracleError(12514).Error()},
		{"unreachable", expired, dialTimeout, "dial tcp: i/o timeout"},
		{"refused", t.Context(), refused, refused.Error()},
		{"closed", t.Context(), closed, closed.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.EqualError(t, connectErr(tc.ctx, tc.err), tc.want)
		})
	}
}

func TestIsSelect(t *testing.T) {
	for query, want := range map[string]bool{
		"SELECT 1 FROM dual":                     true,
		"\n select/**/1 FROM dual":               true,
		"/* a */ -- b\nSELECT 1 FROM dual":       true,
		"( /* a */ (SELECT 1 FROM dual))":        true,
		"SELECT 'it''s' FROM dual":               true,
		"":                                       false,
		"-- SELECT":                              false,
		"selected":                               false,
		"CALL p()":                               false,
		"WITH a AS (SELECT 1 FROM dual) SELECT":  false,
		"(WITH a AS (SELECT 1 FROM dual) SELECT": false,
		"BEGIN SELECT 1 INTO a FROM dual; END;":  false,
	} {
		require.Equal(t, want, isSelect(query), query)
	}
}
