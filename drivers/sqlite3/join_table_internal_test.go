package sqlite3

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

func TestJoinTableUntypedUnknown(t *testing.T) {
	tbl := schema.NewTable("t", []string{"id", "value"}, []kind.Kind{kind.Int, kind.Unknown})
	require.Equal(t,
		"CREATE TABLE \"t\" (\n\"id\" INTEGER,\n\"value\" TEXT\n)",
		buildCreateTableStmt(tablefq.New(tbl.Name), tbl))
	require.Equal(t,
		"CREATE TABLE \"t\" (\n\"id\" INTEGER,\n\"value\"\n)",
		buildCreateTableStmtWithUntypedUnknown(tablefq.New(tbl.Name), tbl, true))
}
