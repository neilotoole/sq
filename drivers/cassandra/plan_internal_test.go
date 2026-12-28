package cassandra

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestReadPlanner_render_keyspace checks that the CQL to read a table has the
// table's keyspace. See TestVirtualKeyspace, which queries a server.
func TestReadPlanner_render_keyspace(t *testing.T) {
	for _, tc := range []struct {
		tbl  tablefq.T
		want string
	}{
		{tbl: tablefq.New("actor"), want: `SELECT * FROM "actor"`},
		{tbl: tablefq.T{Schema: "ks", Table: "actor"}, want: `SELECT * FROM "ks"."actor"`},
	} {
		p := &readPlanner{read: &driver.TableRead{Table: tc.tbl, Limit: -1}}
		query, args := p.render(&readStmt{}, false)
		require.Equal(t, tc.want, query)
		require.Empty(t, args)
	}
}
