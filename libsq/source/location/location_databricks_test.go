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
	const (
		host = "dbc-1a2b3c4d-5e6f.cloud.databricks.com"
		wh   = "/sql/1.0/warehouses/0123456789abcdef"
	)

	testCases := []struct {
		name string
		loc  string
		want string
	}{
		{name: "catalog_schema", loc: dbxLoc, want: host + "/0123456789abcdef?catalog=cat1&schema=sakila"},
		{
			name: "catalog_only",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=cat1",
			want: host + "/0123456789abcdef?catalog=cat1",
		},
		{
			name: "schema_only",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?schema=sakila",
			want: host + "/0123456789abcdef?schema=sakila",
		},
		{
			name: "no_catalog_no_schema",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh,
			want: host + "/0123456789abcdef",
		},
		{
			name: "no_creds",
			loc:  "databricks://" + host + ":443" + wh + "?catalog=cat1",
			want: host + "/0123456789abcdef?catalog=cat1",
		},
		{
			name: "non_default_port",
			loc:  "databricks://token:dapiSECRET@" + host + ":8443" + wh + "?catalog=cat1",
			want: host + ":8443/0123456789abcdef?catalog=cat1",
		},
		{
			name: "non_token_user",
			loc:  "databricks://alice:dapiSECRET@" + host + ":443" + wh + "?catalog=cat1",
			want: "alice@" + host + "/0123456789abcdef?catalog=cat1",
		},
		{
			name: "endpoints_path",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/endpoints/0123456789abcdef",
			want: host + "/0123456789abcdef",
		},
		{
			name: "cluster_path",
			loc: "databricks://token:dapiSECRET@" + host +
				":443/sql/protocolv1/o/7474651956624955/0123-456789-abcdefgh?catalog=cat1",
			want: host + "/0123-456789-abcdefgh?catalog=cat1",
		},
		{
			name: "workspace_suffix",
			loc: "databricks://token:dapiSECRET@" + host + ":443" + wh +
				"%3Fo%3D7474651956624955?catalog=cat1",
			want: host + "/0123456789abcdef?catalog=cat1",
		},
		{
			name: "schema_before_catalog",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?schema=sakila&catalog=cat1",
			want: host + "/0123456789abcdef?catalog=cat1&schema=sakila",
		},
		{
			name: "other_params_hidden",
			loc: "databricks://token:dapiSECRET@" + host + ":443" + wh +
				"?catalog=cat1&maxRows=1000&schema=sakila&timeout=60",
			want: host + "/0123456789abcdef?catalog=cat1&schema=sakila",
		},
		{
			name: "workspace_suffix_catalog_schema",
			loc: "databricks://token:dapiSECRET@" + host + ":443" + wh +
				"%3Fo%3D7474651956624955?catalog=cat1&schema=sakila",
			want: host + "/0123456789abcdef?catalog=cat1&schema=sakila",
		},
		{
			name: "placeholder_password",
			loc:  "databricks://token:${keyring:dbx}@" + host + ":443" + wh + "?catalog=cat1",
			want: host + "/0123456789abcdef?catalog=cat1",
		},
		{
			name: "raw_semicolon",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=main&schema=qa;east",
			want: host + "/0123456789abcdef?catalog=main&schema=qa%3Beast",
		},
		{
			name: "reserved_chars_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=r%26d&schema=a%3Db",
			want: host + "/0123456789abcdef?catalog=r%26d&schema=a%3Db",
		},
		{
			name: "newline_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=x%0A%40fake&schema=s",
			want: host + "/0123456789abcdef?catalog=x%0A%40fake&schema=s",
		},
		{
			name: "space_and_plus",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=a+b&schema=c%2Bd",
			want: host + "/0123456789abcdef?catalog=a+b&schema=c%2Bd",
		},
		{
			name: "underscore_hyphen_unchanged",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=sq_test-1&schema=sakila_dev",
			want: host + "/0123456789abcdef?catalog=sq_test-1&schema=sakila_dev",
		},
		{
			name: "needless_escape_decoded",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=m%61in&schema=qa%5Feast",
			want: host + "/0123456789abcdef?catalog=main&schema=qa_east",
		},
		{
			name: "duplicate_key_first_wins",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=c1&catalog=c2",
			want: host + "/0123456789abcdef?catalog=c1",
		},
		{
			name: "trailing_slash_warehouse",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "/?catalog=c",
			want: host + "/0123456789abcdef?catalog=c",
		},
		{
			name: "trailing_slash_cluster",
			loc: "databricks://token:dapiSECRET@" + host +
				":443/sql/protocolv1/o/7474651956624955/0123-456789-abcdefgh/?catalog=c",
			want: host + "/0123-456789-abcdefgh?catalog=c",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := location.Short(tc.loc)
			require.NotContains(t, got, dbxSecret)
			require.Equal(t, tc.want, got)
		})
	}
}
