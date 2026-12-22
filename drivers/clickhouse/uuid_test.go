package clickhouse_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/clickhouse"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
)

func TestKindUUID_CreateTable(t *testing.T) {
	require.Equal(t, "UUID", clickhouse.DbTypeNameFromKind(kind.UUID))

	stmt := clickhouse.BuildCreateTableStmt(&schema.Table{
		Name: "t",
		Cols: []*schema.Column{{Name: "id", Kind: kind.UUID, NotNull: true}},
	})
	require.Contains(t, stmt, "`id` UUID")
	require.NotContains(t, stmt, "DEFAULT")
}
