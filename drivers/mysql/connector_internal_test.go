package mysql

import (
	"context"
	sqldriver "database/sql/driver"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeConnector returns connections whose queries have fakeRows.
type fakeConnector struct {
	sqldriver.Connector
	calls *[]string
}

func (c fakeConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return fakeConn{calls: c.calls}, nil
}

type fakeConn struct {
	implConn
	calls *[]string
}

func (c fakeConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return fakeRows{calls: c.calls}, nil
}

func (c fakeConn) PrepareContext(context.Context, string) (sqldriver.Stmt, error) {
	*c.calls = append(*c.calls, "prepare")
	return nil, sqldriver.ErrBadConn
}

func (c fakeConn) Close() error {
	*c.calls = append(*c.calls, "conn")
	return nil
}

type fakeRows struct {
	implRows
	calls *[]string
}

func (r fakeRows) Close() error {
	*r.calls = append(*r.calls, "rows")
	return nil
}

// TestConnector_CloseRows verifies that if a query was canceled, the connection is
// closed before the rows, so that go-sql-driver can't wait for the rest of them.
// Otherwise, the connection stays open.
func TestConnector_CloseRows(t *testing.T) {
	testCases := map[string]struct {
		cancel  bool
		want    []string
		wantErr error
	}{
		"done":     {want: []string{"rows"}},
		"canceled": {cancel: true, want: []string{"prepare", "conn", "rows"}, wantErr: context.Canceled},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			var calls []string
			c := &connector{Connector: fakeConnector{calls: &calls}}
			dbConn, err := c.Connect(t.Context())
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			queryer, ok := dbConn.(sqldriver.QueryerContext)
			require.True(t, ok)
			got, err := queryer.QueryContext(ctx, "SELECT 1", nil)
			require.NoError(t, err)
			if tc.cancel {
				cancel()
			}
			require.ErrorIs(t, got.Close(), tc.wantErr)
			require.Equal(t, tc.want, calls)
		})
	}
}
