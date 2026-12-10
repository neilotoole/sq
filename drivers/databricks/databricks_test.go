package databricks_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/libsq/core/kind"
)

func TestKindFromDBTypeName(t *testing.T) {
	testCases := []struct {
		want      kind.Kind
		typeNames []string
	}{
		{kind.Int, []string{"TINYINT", "SMALLINT", "INT", "BIGINT", "BYTE", "SHORT", "LONG", "int"}},
		{kind.Float, []string{"FLOAT", "DOUBLE"}},
		{kind.Decimal, []string{"DECIMAL", "decimal(5,2)"}},
		{kind.Text, []string{"STRING", "VARCHAR", "varchar(45)", "CHAR", "char(5)"}},
		{kind.Bool, []string{"BOOLEAN"}},
		{kind.Date, []string{"DATE"}},
		{kind.Datetime, []string{"TIMESTAMP", "TIMESTAMP_NTZ", "timestamp_ntz"}},
		{kind.Bytes, []string{"BINARY"}},
		{kind.Text, []string{"ARRAY", "array<string>", "MAP", "STRUCT", "VARIANT", "INTERVAL", "VOID"}},
		{kind.Unknown, []string{"GEOMETRY", "nonsense"}},
	}

	ctx := context.Background()
	for _, tc := range testCases {
		for _, typeName := range tc.typeNames {
			t.Run(typeName, func(t *testing.T) {
				require.Equal(t, tc.want, databricks.KindFromDBTypeName(ctx, "col", typeName))
			})
		}
	}
}
