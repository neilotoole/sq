package location_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

const (
	dbxLoc    = "databricks://token:dapiSECRET@dbc-1a2b3c4d-5e6f.cloud.databricks.com:443/sql/1.0/warehouses/0123456789abcdef?catalog=cat1&schema=sakila" //nolint:lll
	dbxSecret = "dapiSECRET"
)

func TestParse_Databricks(t *testing.T) {
	fields, err := location.Parse(dbxLoc)
	require.NoError(t, err)
	require.Equal(t, "databricks", fields.Scheme)
	require.Equal(t, drivertype.Databricks, fields.DriverType)
	require.Equal(t, "dbc-1a2b3c4d-5e6f.cloud.databricks.com", fields.Hostname)
	require.Equal(t, 443, fields.Port)
	require.Equal(t, "token", fields.User)
	require.Equal(t, dbxSecret, fields.Pass)
	require.Equal(t, "cat1", fields.Name)
	require.Equal(t, dbxLoc, fields.DSN)
}

func TestParse_DatabricksMalformedRedaction(t *testing.T) {
	_, err := location.Parse("databricks://token:dapiSECRET@ho st/x")
	require.Error(t, err)
	require.NotContains(t, err.Error(), dbxSecret)
}

func TestRedact_Databricks(t *testing.T) {
	got := location.Redact(dbxLoc)
	require.NotContains(t, got, dbxSecret)
	require.Contains(t, got, "token:xxxxx@")
}

func TestShort_Databricks(t *testing.T) {
	got := location.Short(dbxLoc)
	require.NotContains(t, got, dbxSecret)
	require.Contains(t, got, "dbc-1a2b3c4d-5e6f.cloud.databricks.com")
}
