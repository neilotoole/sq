package cli_test

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
)

func TestDriverShape_Postgres(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.Pg)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.Pg, shape.Type)
	require.Equal(t, []string{"postgres"}, shape.Schemes)
	require.Len(t, shape.Segments, 4)
	require.Equal(t, driver.SegCredentials, shape.Segments[0].Kind)
	require.True(t, shape.Segments[0].Optional)
	require.Equal(t, driver.SegAuthority, shape.Segments[1].Kind)
	require.False(t, shape.Segments[1].Optional)
	require.Equal(t, driver.SegPathName, shape.Segments[2].Kind)
	require.True(t, shape.Segments[2].Optional)
	require.Equal(t, "db", shape.Segments[2].Placeholder)
	require.Equal(t, driver.SegConnParams, shape.Segments[3].Kind)
	require.True(t, shape.Segments[3].Optional)
}

func TestDriverShape_MySQL(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.MySQL)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.MySQL, shape.Type)
	require.Equal(t, []string{"mysql"}, shape.Schemes)
	require.Len(t, shape.Segments, 4)
	require.Equal(t, driver.SegCredentials, shape.Segments[0].Kind)
	require.Equal(t, driver.SegAuthority, shape.Segments[1].Kind)
	require.Equal(t, driver.SegPathName, shape.Segments[2].Kind)
	require.Equal(t, "db", shape.Segments[2].Placeholder)
	require.Equal(t, driver.SegConnParams, shape.Segments[3].Kind)
}

func TestDriverShape_SQLServer(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.MSSQL)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.MSSQL, shape.Type)
	require.Equal(t, []string{"sqlserver"}, shape.Schemes)
	require.Len(t, shape.Segments, 4)
	require.Equal(t, driver.SegCredentials, shape.Segments[0].Kind)
	require.Equal(t, driver.SegAuthority, shape.Segments[1].Kind)
	require.Equal(t, driver.SegPathName, shape.Segments[2].Kind)
	require.Equal(t, "instance", shape.Segments[2].Placeholder)
	require.Equal(t, driver.SegConnParams, shape.Segments[3].Kind)
	require.Equal(t, "database", shape.Segments[3].LeadingKey)
}

func TestDriverShape_SQLite3(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.SQLite)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.SQLite, shape.Type)
	require.Equal(t, []string{"sqlite3"}, shape.Schemes)
	require.Len(t, shape.Segments, 2)
	require.Equal(t, driver.SegPathFile, shape.Segments[0].Kind)
	require.False(t, shape.Segments[0].Optional)
	require.Equal(t, driver.SegConnParams, shape.Segments[1].Kind)
	require.True(t, shape.Segments[1].Optional)
}

func TestDriverShape_DuckDB(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.DuckDB)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.DuckDB, shape.Type)
	require.Equal(t, []string{"duckdb"}, shape.Schemes)
	require.Len(t, shape.Segments, 2)
	require.Equal(t, driver.SegPathFile, shape.Segments[0].Kind)
	require.True(t, shape.Segments[0].Optional) // allows duckdb:// for stdin
	require.Equal(t, driver.SegConnParams, shape.Segments[1].Kind)
}

func TestDriverShape_ClickHouse(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.ClickHouse)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.ClickHouse, shape.Type)
	require.Equal(t, []string{"clickhouse"}, shape.Schemes)
	require.Len(t, shape.Segments, 4)
	require.Equal(t, driver.SegCredentials, shape.Segments[0].Kind)
	require.Equal(t, driver.SegAuthority, shape.Segments[1].Kind)
	require.Equal(t, driver.SegPathName, shape.Segments[2].Kind)
	require.Equal(t, "db", shape.Segments[2].Placeholder)
	require.Equal(t, driver.SegConnParams, shape.Segments[3].Kind)
}

func TestDriverShape_Cassandra(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.Cassandra)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.Cassandra, shape.Type)
	require.Equal(t, []string{"cassandra"}, shape.Schemes)
	require.Len(t, shape.Segments, 4)
	require.Equal(t, driver.SegCredentials, shape.Segments[0].Kind)
	require.Equal(t, driver.SegAuthority, shape.Segments[1].Kind)
	require.Equal(t, driver.SegPathName, shape.Segments[2].Kind)
	require.Equal(t, "keyspace", shape.Segments[2].Placeholder)
	require.Equal(t, driver.SegConnParams, shape.Segments[3].Kind)
}

func TestDriverShape_Oracle(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.Oracle)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.Oracle, shape.Type)
	require.Equal(t, []string{"oracle"}, shape.Schemes)
	require.Len(t, shape.Segments, 4)
	require.Equal(t, "service", shape.Segments[2].Placeholder)
}

func TestDriverShape_Rqlite(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.Rqlite)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.Rqlite, shape.Type)
	require.Equal(t, []string{"rqlite"}, shape.Schemes)
	require.Len(t, shape.Segments, 3)
	require.Equal(t, driver.SegCredentials, shape.Segments[0].Kind)
	require.Equal(t, driver.SegAuthority, shape.Segments[1].Kind)
	require.Equal(t, driver.SegConnParams, shape.Segments[2].Kind)
}

func TestDriverShape_Databricks(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.Databricks)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.Databricks, shape.Type)
	require.Equal(t, []string{"databricks"}, shape.Schemes)
	require.Len(t, shape.Segments, 4)
	require.Equal(t, driver.SegCredentials, shape.Segments[0].Kind)
	require.True(t, shape.Segments[0].Optional) // no credentials, for -p
	require.Equal(t, driver.SegAuthority, shape.Segments[1].Kind)
	require.False(t, shape.Segments[1].Optional)
	require.True(t, shape.Segments[1].NoLocalhost)
	require.Equal(t, driver.SegPathName, shape.Segments[2].Kind)
	require.False(t, shape.Segments[2].Optional) // the HTTP path is required
	require.Equal(t, "sql/1.0/warehouses/id", shape.Segments[2].Placeholder)
	require.Equal(t, driver.SegConnParams, shape.Segments[3].Kind)
	require.True(t, shape.Segments[3].Optional)
	require.NotEmpty(t, drvr.ConnParams())
}

func TestDriverShape_BigQuery(t *testing.T) {
	th := testh.New(t)
	drvr, err := th.Registry().SQLDriverFor(drivertype.BigQuery)
	require.NoError(t, err)
	shape := drvr.LocationShape()
	require.NoError(t, shape.Validate())
	require.Equal(t, drivertype.BigQuery, shape.Type)
	require.Equal(t, []string{"bigquery"}, shape.Schemes)
	require.Len(t, shape.Segments, 3) // The login isn't in the location.
	require.Equal(t, driver.SegAuthority, shape.Segments[0].Kind)
	require.False(t, shape.Segments[0].Optional)
	require.True(t, shape.Segments[0].NoLocalhost)
	require.Equal(t, driver.SegPathName, shape.Segments[1].Kind)
	require.False(t, shape.Segments[1].Optional)
	require.Equal(t, "dataset", shape.Segments[1].Placeholder)
	require.Equal(t, driver.SegConnParams, shape.Segments[2].Kind)
	require.True(t, shape.Segments[2].Optional)
	require.ElementsMatch(t, []string{"billing_project", "credentials_file"}, lo.Keys(drvr.ConnParams()))
}
