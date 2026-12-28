package sqlserver

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

func TestKindUUID_CreateTable(t *testing.T) {
	require.Equal(t, "UNIQUEIDENTIFIER", dbTypeNameFromKind(kind.UUID))

	stmt := buildCreateTableStmt(tablefq.New("t"), &schema.Table{
		Name: "t",
		Cols: []*schema.Column{{Name: "id", Kind: kind.UUID, NotNull: true, HasDefault: false}},
	})
	require.Contains(t, stmt, "UNIQUEIDENTIFIER DEFAULT '00000000-0000-0000-0000-000000000000' NOT NULL")
}
