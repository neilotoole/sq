package mysql_test

import (
	sqldriver "database/sql/driver"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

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
				return rows.Close()
			}))
		})
	}
}
