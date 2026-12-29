package oracle

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"io"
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
		{"other", expired, errors.New("open trace.log: permission denied"), "open trace.log: permission denied"},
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

// TestConn_CallErr verifies which errors of go-ora are for a lost connection.
func TestConn_CallErr(t *testing.T) {
	const lost = "connection to the server was lost"
	readErr := func(err error) error { return &net.OpError{Op: "read", Net: "tcp", Err: err} }
	for _, tc := range []struct {
		name string
		err  error
		want string // Empty for err itself.
	}{
		{"bad_conn", sqldriver.ErrBadConn, lost},
		{"eof", io.EOF, lost},
		{"unexpected_eof", io.ErrUnexpectedEOF, lost + ": unexpected EOF"},
		{"reset", readErr(syscall.ECONNRESET), lost + ": " + readErr(syscall.ECONNRESET).Error()},
		{"tcp_timeout", readErr(syscall.ETIMEDOUT), lost + ": " + readErr(syscall.ETIMEDOUT).Error()},
		{"deadline", readErr(os.ErrDeadlineExceeded), ""},
		{"oracle", network.NewOracleError(942), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer func() { _ = server.Close() }()
			c := &conn{Connection: &goora.Connection{}, netConn: client}
			err := c.callErr(t.Context(), tc.err)
			require.NotErrorIs(t, err, sqldriver.ErrBadConn)
			require.Equal(t, tc.want != "", c.dropped.Load())
			if tc.want == "" {
				require.Equal(t, tc.err, err)
				return
			}
			require.EqualError(t, err, tc.want)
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
