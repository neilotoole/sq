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
	fields, err := location.ParseFields(dbxLoc)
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

func TestParse_DatabricksRawSemicolonCatalog(t *testing.T) {
	fields, err := location.ParseFields("databricks://token:dapiSECRET@dbc-1a2b3c4d-5e6f.cloud.databricks.com:443" +
		"/sql/1.0/warehouses/0123456789abcdef?catalog=qa;east&schema=s")
	require.NoError(t, err)
	require.Equal(t, "qa;east", fields.Name)
}

func TestParse_DatabricksEscapedCatalogKey(t *testing.T) {
	fields, err := location.ParseFields("databricks://token:dapiSECRET@dbc-1a2b3c4d-5e6f.cloud.databricks.com:443" +
		"/sql/1.0/warehouses/0123456789abcdef?%63atalog=qa;east&%73chema=a=b")
	require.NoError(t, err)
	require.Equal(t, "qa;east", fields.Name)
}

func TestParse_DatabricksMalformedRedaction(t *testing.T) {
	_, err := location.ParseFields("databricks://token:dapiSECRET@ho st/x")
	require.Error(t, err)
	require.NotContains(t, err.Error(), dbxSecret)
}

func TestRedact_Databricks(t *testing.T) {
	got := location.Parse(drivertype.None, dbxLoc).Display()
	require.NotContains(t, got, dbxSecret)
	require.Contains(t, got, "token:xxxxx@")
}

func TestShort_Databricks(t *testing.T) {
	const (
		ws   = "dbc-1a2b3c4d-5e6f"
		host = ws + ".cloud.databricks.com"
		wh   = "/sql/1.0/warehouses/0123456789abcdef"
	)

	testCases := []struct {
		name string
		loc  string
		want string
	}{
		{name: "catalog_schema", loc: dbxLoc, want: ws + "/cat1.sakila"},
		{
			name: "catalog_only",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=cat1",
			want: ws + "/cat1",
		},
		{
			name: "schema_only",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?schema=sakila",
			want: ws + "/?schema=sakila",
		},
		{
			name: "no_catalog_no_schema",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh,
			want: ws,
		},
		{
			name: "no_creds",
			loc:  "databricks://" + host + ":443" + wh + "?catalog=cat1",
			want: ws + "/cat1",
		},
		{
			name: "non_default_port",
			loc:  "databricks://token:dapiSECRET@" + host + ":8443" + wh + "?catalog=cat1",
			want: ws + ":8443/cat1",
		},
		{
			name: "non_token_user",
			loc:  "databricks://alice:dapiSECRET@" + host + ":443" + wh + "?catalog=cat1",
			want: "alice@" + ws + "/cat1",
		},
		{
			name: "endpoints_path",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/endpoints/0123456789abcdef",
			want: ws,
		},
		{
			name: "cluster_path",
			loc: "databricks://token:dapiSECRET@" + host +
				":443/sql/protocolv1/o/7474651956624955/0123-456789-abcdefgh?catalog=cat1",
			want: ws + "/cat1",
		},
		{
			name: "workspace_suffix",
			loc: "databricks://token:dapiSECRET@" + host + ":443" + wh +
				"%3Fo%3D7474651956624955?catalog=cat1",
			want: ws + "/cat1",
		},
		{
			name: "schema_before_catalog",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?schema=sakila&catalog=cat1",
			want: ws + "/cat1.sakila",
		},
		{
			name: "other_params_hidden",
			loc: "databricks://token:dapiSECRET@" + host + ":443" + wh +
				"?catalog=cat1&maxRows=1000&schema=sakila&timeout=60",
			want: ws + "/cat1.sakila",
		},
		{
			name: "workspace_suffix_catalog_schema",
			loc: "databricks://token:dapiSECRET@" + host + ":443" + wh +
				"%3Fo%3D7474651956624955?catalog=cat1&schema=sakila",
			want: ws + "/cat1.sakila",
		},
		{
			name: "id_newline",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/warehouses/abc%0Adef?catalog=c",
			want: ws + "/c",
		},
		{
			name: "id_space",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/warehouses/abc%20def?catalog=c",
			want: ws + "/c",
		},
		{
			name: "id_encoded_slash",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/warehouses/abc%2Fdef?catalog=c",
			want: ws + "/c",
		},
		{
			name: "id_encoded_question",
			loc: "databricks://token:dapiSECRET@" + host +
				":443/sql/1.0/warehouses/abc%3Fcatalog%3Devil?schema=s",
			want: ws + "/?schema=s",
		},
		{
			name: "encoded_question_earlier_segment",
			loc: "databricks://token:dapiSECRET@" + host +
				":443/sql/1.0/warehouses%3Fproxy/wh1%3Fo%3D123?catalog=main",
			want: ws + "/main",
		},
		{
			name: "workspace_suffix_lowercase",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "%3fo%3d123?catalog=c",
			want: ws + "/c",
		},
		{
			name: "ipv6_default_port",
			loc:  "databricks://token:dapiSECRET@[2001:db8::1]:443" + wh + "?catalog=c",
			want: "[2001:db8::1]/c",
		},
		{
			name: "ipv6_other_port",
			loc:  "databricks://token:dapiSECRET@[2001:db8::1]:8443" + wh + "?catalog=c",
			want: "[2001:db8::1]:8443/c",
		},
		{
			name: "leading_zero_port",
			loc:  "databricks://token:dapiSECRET@" + host + ":0443" + wh + "?catalog=c",
			want: ws + ":0443/c",
		},
		{
			name: "placeholder_path",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/warehouses/${env:WH}?catalog=c",
			want: ws + "/c",
		},
		{
			name: "trailing_slash_workspace_suffix",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "/%3Fo%3D123?catalog=c",
			want: ws + "/c",
		},
		{
			name: "placeholder_id_trailing_slash_workspace_suffix",
			loc: "databricks://token:dapiSECRET@" + host +
				":443/sql/1.0/warehouses/${env:WH}/%3Fo%3D123?catalog=c",
			want: ws + "/c",
		},
		{
			name: "uppercase_o_not_workspace_suffix",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/warehouses/abc%3FO%3D123?catalog=c",
			want: ws + "/c",
		},
		{
			name: "workspace_suffix_partly_encoded",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "%3Fo=123?catalog=c",
			want: "databricks://xxxxx",
		},
		{
			name: "workspace_suffix_fully_encoded",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "%3F%6F%3D123?catalog=c",
			want: ws + "/c",
		},
		{
			name: "workspace_suffix_placeholder",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "%3Fo=${env:WS}?catalog=c",
			want: "databricks://xxxxx",
		},
		{
			name: "id_ampersand_equals",
			loc:  "databricks://token:dapiSECRET@" + host + ":443/sql/1.0/warehouses/abc&catalog=evil",
			want: "databricks://xxxxx",
		},
		{
			name: "escaped_keys_raw_equals_in_value",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?%63atalog=qa;east&%73chema=a=b",
			want: ws + "/qa%3Beast.xxxxx",
		},
		{
			name: "placeholder_host",
			loc:  "databricks://token:dapiSECRET@${env:H}:443" + wh + "?catalog=c",
			want: "${env:H}/c",
		},
		{
			name: "placeholder_host_no_port",
			loc:  "databricks://token:dapiSECRET@${env:H}" + wh + "?catalog=c",
			want: "${env:H}/c",
		},
		{
			name: "placeholder_password",
			loc:  "databricks://token:${keyring:dbx}@" + host + ":443" + wh + "?catalog=cat1",
			want: ws + "/cat1",
		},
		{
			name: "escaped_catalog_keeps_literal_digits",
			loc:  "databricks://token:${env:PAT}@h.example:443/sql/1.0/warehouses/wh?catalog=)99900000000009999",
			want: "h.example/%2999900000000009999",
		},
		{
			name: "escaped_catalog_with_invalid_schema",
			loc:  "databricks://token:${env:PAT}@h.example:443/sql/1.0/warehouses/wh?catalog=)99%3900000000009999&schema=%zz",
			want: "h.example/%2999900000000009999",
		},
		{
			name: "catalog_placeholder",
			loc:  "databricks://token:${env:PAT}@h.example:443/sql/1.0/warehouses/wh?catalog=qa)${env:CATALOG}",
			want: "h.example/qa%29${env:CATALOG}",
		},
		{
			name: "raw_semicolon",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=main&schema=qa;east",
			want: ws + "/main.qa%3Beast",
		},
		{
			name: "reserved_chars_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=r%26d&schema=a%3Db",
			want: ws + "/r%26d.xxxxx",
		},
		{
			name: "newline_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=x%0A%40fake&schema=s",
			want: ws + "/x%0A%40fake.s",
		},
		{
			name: "space_and_plus",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=a+b&schema=c%2Bd",
			want: ws + "/a%20b.c%2Bd",
		},
		{
			name: "underscore_hyphen_unchanged",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=sq_test-1&schema=sakila_dev",
			want: ws + "/sq_test-1.sakila_dev",
		},
		{
			name: "needless_escape_decoded",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=m%61in&schema=qa%5Feast",
			want: ws + "/main.qa_east",
		},
		{
			name: "duplicate_key_first_wins",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=c1&catalog=c2",
			want: ws + "/c1",
		},
		{
			name: "trailing_slash_warehouse",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "/?catalog=c",
			want: ws + "/c",
		},
		{
			name: "trailing_slash_cluster",
			loc: "databricks://token:dapiSECRET@" + host +
				":443/sql/protocolv1/o/7474651956624955/0123-456789-abcdefgh/?catalog=c",
			want: ws + "/c",
		},
		{
			name: "gcp_domain",
			loc:  "databricks://token:dapiSECRET@1234567890123456.7.gcp.databricks.com:443" + wh + "?catalog=c",
			want: "1234567890123456.7/c",
		},
		{
			name: "azure_domain",
			loc:  "databricks://token:dapiSECRET@adb-1234567890123456.7.azuredatabricks.net:443" + wh + "?catalog=c",
			want: "adb-1234567890123456.7/c",
		},
		{
			name: "domain_case_insensitive",
			loc:  "databricks://token:dapiSECRET@DBC-1A2B3C4D-5E6F.Cloud.Databricks.COM:443" + wh + "?catalog=c",
			want: "DBC-1A2B3C4D-5E6F/c",
		},
		{
			name: "custom_host_kept",
			loc:  "databricks://token:dapiSECRET@data.example.com:443" + wh + "?catalog=c",
			want: "data.example.com/c",
		},
		{
			name: "domain_only_host_kept",
			loc:  "databricks://token:dapiSECRET@cloud.databricks.com:443" + wh + "?catalog=c",
			want: "cloud.databricks.com/c",
		},
		{
			name: "domain_lookalike_kept",
			loc:  "databricks://token:dapiSECRET@" + host + ".evil.example:443" + wh + "?catalog=c",
			want: host + ".evil.example/c",
		},
		{
			name: "no_port",
			loc:  "databricks://token:dapiSECRET@" + host + wh + "?catalog=c",
			want: "databricks://xxxxx",
		},
		{
			name: "dot_in_names_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=a.b&schema=c.d",
			want: ws + "/a%2Eb.c%2Ed",
		},
		{
			name: "schema_only_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?schema=a%26b",
			want: ws + "/?schema=a%26b",
		},
		{
			name: "placeholder_schema",
			loc:  "databricks://token:${env:PAT}@" + host + ":443" + wh + "?catalog=c&schema=${env:SCHEMA}",
			want: ws + "/c.${env:SCHEMA}",
		},
		{
			name: "empty_port",
			loc:  "databricks://token:dapiSECRET@" + host + ":" + wh + "?catalog=c",
			want: ws + "/c",
		},
		{
			name: "ipv6_empty_port",
			loc:  "databricks://token:dapiSECRET@[2001:db8::1]:" + wh + "?catalog=c",
			want: "[2001:db8::1]/c",
		},
		{
			name: "fqdn_trailing_dot",
			loc:  "databricks://token:dapiSECRET@" + host + ".:443" + wh + "?catalog=c",
			want: ws + "/c",
		},
		{
			name: "fqdn_trailing_dot_other_port",
			loc:  "databricks://token:dapiSECRET@" + host + ".:8443" + wh + "?catalog=c",
			want: ws + ":8443/c",
		},
		{
			name: "user_escaped",
			loc:  "databricks://ali%0Ace%40team:dapiSECRET@" + host + ":443" + wh + "?catalog=c",
			want: "ali%0Ace%40team@" + ws + "/c",
		},
		{
			name: "placeholder_user",
			loc:  "databricks://${env:U}:dapiSECRET@" + host + ":443" + wh + "?catalog=c",
			want: "${env:U}@" + ws + "/c",
		},
		{
			name: "slash_in_names_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?catalog=a%2Fb&schema=c%2Fd",
			want: ws + "/a%2Fb.c%2Fd",
		},
		{
			name: "schema_only_dot_space_escaped",
			loc:  "databricks://token:dapiSECRET@" + host + ":443" + wh + "?schema=a+b.c",
			want: ws + "/?schema=a%20b%2Ec",
		},
		{
			name: "user_dot_kept",
			loc:  "databricks://alice%40example.com:dapiSECRET@" + host + ":443" + wh + "?catalog=c",
			want: "alice%40example.com@" + ws + "/c",
		},
		{
			name: "user_no_password", // It's probably the token.
			loc:  "databricks://dapiSECRET@" + host + ":443" + wh + "?catalog=c",
			want: "xxxxx@" + ws + "/c",
		},
		{
			name: "user_empty_password",
			loc:  "databricks://dapiSECRET:@" + host + ":443" + wh + "?catalog=c",
			want: "xxxxx@" + ws + "/c",
		},
		{
			name: "dot_only_host",
			loc:  "databricks://token:dapiSECRET@.:443" + wh + "?catalog=c",
			want: "./c",
		},
		{
			name: "ipv6_unbracketed_double_colon",
			loc:  "databricks://token:dapiSECRET@2001:db8::" + wh + "?catalog=c",
			want: "databricks://xxxxx",
		},
		{
			name: "host_line_separator_escaped",
			loc:  "databricks://token:dapiSECRET@x%E2%80%A8y.cloud.databricks.com:443" + wh + "?catalog=c",
			want: "x%E2%80%A8y/c",
		},
		{
			name: "host_nel_escaped",
			loc:  "databricks://token:dapiSECRET@x%C2%85y.example:443" + wh + "?catalog=c",
			want: "x%C2%85y.example/c",
		},
		{
			name: "host_invalid_utf8_escaped",
			loc:  "databricks://token:dapiSECRET@x%FFy.example:443" + wh + "?catalog=c",
			want: "x%FFy.example/c",
		},
		{
			name: "host_percent_escaped",
			loc:  "databricks://token:dapiSECRET@x%25FFy.example:443" + wh + "?catalog=c",
			want: "x%25FFy.example/c",
		},
		{
			name: "host_bidi_escaped",
			loc:  "databricks://token:dapiSECRET@x%E2%80%AEy.example:443" + wh + "?catalog=c",
			want: "x%E2%80%AEy.example/c",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := location.Parse(drivertype.None, tc.loc).Short()
			require.NotContains(t, got, dbxSecret)
			require.Equal(t, tc.want, got)
		})
	}
}
