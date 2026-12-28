package oracle

import (
	"context"
	"net"
	"reflect"
	"testing"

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

// TestGoConnector_Canceled verifies the error if ctx is canceled while the
// server doesn't answer.
func TestGoConnector_Canceled(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { require.NoError(t, lis.Close()) }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		// go-ora has sent something, so it's waiting for the answer.
		_, _ = conn.Read(make([]byte, 1))
		cancel()
		<-t.Context().Done()
	}()

	_, err = (&goConnector{dsn: "oracle://u:p@" + lis.Addr().String() + "/x"}).Connect(ctx)
	require.ErrorIs(t, err, context.Canceled)
}
