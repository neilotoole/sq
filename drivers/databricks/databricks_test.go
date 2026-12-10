package databricks_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/libsq/core/kind"
)

func TestDSNFromLocation(t *testing.T) {
	const loc = "databricks://token:p@h:443/sql/1.0/warehouses/w?catalog=c"

	dsn, err := databricks.DSNFromLocation(loc)
	require.NoError(t, err)
	require.False(t, strings.HasPrefix(dsn, "databricks://"))
	require.True(t, strings.HasPrefix(dsn, "token:p@h:443/sql/1.0/warehouses/w?"))
	q := dsnQuery(t, dsn)
	require.Equal(t, "false", q.Get("enableTelemetry"))
	require.Equal(t, "c", q.Get("catalog"))

	dsn, err = databricks.DSNFromLocation(loc + "&enableTelemetry=true")
	require.NoError(t, err)
	require.Equal(t, "true", dsnQuery(t, dsn).Get("enableTelemetry"))

	_, err = databricks.DSNFromLocation("token:p@h:443/sql/1.0/warehouses/w")
	require.Error(t, err)
}

func dsnQuery(t *testing.T, dsn string) url.Values {
	t.Helper()
	_, rawQuery, ok := strings.Cut(dsn, "?")
	require.True(t, ok)
	q, err := url.ParseQuery(rawQuery)
	require.NoError(t, err)
	return q
}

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
