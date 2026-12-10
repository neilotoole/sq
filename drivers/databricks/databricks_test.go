package databricks_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks"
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
