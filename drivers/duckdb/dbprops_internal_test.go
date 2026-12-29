package duckdb

import (
	"database/sql"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSettingValue(t *testing.T) {
	for _, tc := range []struct {
		name, typ, value string
		want             any
	}{
		{"password", "VARCHAR", "synthetic", "xxxxx"},
		{"http_proxy", "VARCHAR", "http://proxy.invalid:3128", "xxxxx"},
		{"http_proxy", "VARCHAR", "", ""},
		{"azure_http_proxy", "VARCHAR", "http://proxy.invalid:3128", "xxxxx"},
		{"s3_secret_access_key", "VARCHAR", "synthetic", "xxxxx"},
		{"azure_storage_connection_string", "VARCHAR", "synthetic", "xxxxx"},
		{"custom_extension_repository", "VARCHAR", "https://sample@example.invalid/repo", "xxxxx"},
		{"autoinstall_extension_repository", "VARCHAR", "https://example.invalid/repo?token=sample", "xxxxx"},
		{"custom_extension_repository", "VARCHAR", "https://example.invalid/repo", "https://example.invalid/repo"},
		{"http_proxy_password", "VARCHAR", "", ""},
		{"some_secret", "VARCHAR", "synthetic", "xxxxx"},
		{"some_token", "VARCHAR", "synthetic", "xxxxx"},
		{"secret_directory", "VARCHAR", "/tmp", "/tmp"},
		{"threads", "BIGINT", "8", int64(8)},
		{"enabled", "BOOLEAN", "false", false},
		{"limit", "UBIGINT", "18446744073709551615", uint64(math.MaxUint64)},
		{"limit", "UHUGEINT", "340282366920938463463374607431768211455", "340282366920938463463374607431768211455"},
		{"value", "DOUBLE", "0.5", 0.5},
		{"value", "DOUBLE", "nan", "nan"},
		{"value", "DOUBLE", "-inf", "-inf"},
		{"value", "VARCHAR[]", "[]", "[]"},
	} {
		t.Run(tc.name+"/"+tc.typ+"/"+tc.value, func(t *testing.T) {
			require.Equal(t, tc.want, settingValue(tc.name, tc.typ, sql.NullString{String: tc.value, Valid: true}))
		})
	}
	require.Nil(t, settingValue("value", "BIGINT", sql.NullString{}))
}
