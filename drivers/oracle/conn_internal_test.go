package oracle

import (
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
