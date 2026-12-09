package dbxfixture

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	testToken = "dapiSECRET0123456789"
	testHost  = "dbc-test.cloud.databricks.com"
	testCreds = "token:" + testToken + "@" + testHost
	testWH    = "/sql/1.0/warehouses/abc123"
	testLoc   = "databricks://" + testCreds + ":443" + testWH
)

func TestParseLocation(t *testing.T) {
	testCases := []struct {
		name        string
		loc         string
		wantErr     bool
		wantCatalog string
		wantWH      string
	}{
		{name: "form_a", loc: testLoc, wantWH: "abc123"},
		{
			name: "pinned_catalog", loc: testLoc + "?catalog=sq_test_dev_x",
			wantWH: "abc123", wantCatalog: "sq_test_dev_x",
		},
		{name: "legacy_endpoints", loc: "databricks://" + testCreds + ":443/sql/1.0/endpoints/e1", wantWH: "e1"},
		{name: "fragment", loc: testLoc + "#x", wantErr: true},
		{name: "wrong_scheme", loc: "postgres://" + testCreds + ":443" + testWH, wantErr: true},
		{name: "user_not_token", loc: "databricks://bob:" + testToken + "@" + testHost + ":443" + testWH, wantErr: true},
		{name: "empty_token", loc: "databricks://token:@" + testHost + ":443" + testWH, wantErr: true},
		{name: "no_port", loc: "databricks://" + testCreds + testWH, wantErr: true},
		{name: "short_path", loc: "databricks://" + testCreds + ":443/abc123", wantErr: true},
		{name: "cluster_path", loc: "databricks://" + testCreds + ":443/sql/protocolv1/o/1/c1", wantErr: true},
		{name: "catalog_workspace", loc: testLoc + "?catalog=workspace", wantErr: true},
		{name: "catalog_upper", loc: testLoc + "?catalog=SQ_TEST_X", wantErr: true},
		{name: "not_url", loc: "databricks://" + testCreds + ":443/%zz", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseLocation(tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				require.NotContains(t, err.Error(), testToken)
				return
			}
			require.NoError(t, err)
			require.Equal(t, testHost, cfg.Host)
			require.Equal(t, testToken, cfg.Token)
			require.Equal(t, tc.wantWH, cfg.WarehouseID)
			require.Equal(t, tc.wantCatalog, cfg.Catalog)
			require.NotContains(t, cfg.String(), testToken)
		})
	}
}

func TestLoadConfig(t *testing.T) {
	for _, val := range []string{"", "  "} {
		t.Setenv(EnvVar, val)
		cfg, skip, err := LoadConfig()
		require.NoError(t, err)
		require.Nil(t, cfg)
		require.NotEmpty(t, skip)
	}

	t.Setenv(EnvVar, "databricks://token:"+testToken+"@"+testHost+"/x")
	cfg, skip, err := LoadConfig()
	require.Error(t, err)
	require.Nil(t, cfg)
	require.Empty(t, skip)
	require.NotContains(t, err.Error(), testToken)

	t.Setenv(EnvVar, testLoc)
	cfg, skip, err = LoadConfig()
	require.NoError(t, err)
	require.Empty(t, skip)
	require.Equal(t, "abc123", cfg.WarehouseID)
}

func TestDriverDSN(t *testing.T) {
	cfg, err := ParseLocation(testLoc + "?catalog=sq_test_dev_a&schema=b&timeout=5")
	require.NoError(t, err)
	require.True(t, cfg.HasQuery())

	dsn := cfg.DriverDSN("sq_test_run_x", Schema)
	require.False(t, strings.HasPrefix(dsn, "databricks://"))
	require.True(t, strings.HasPrefix(dsn, "token:"+testToken+"@"+testHost+":443/sql/1.0/warehouses/abc123?"))

	u, err := url.Parse("https://" + dsn)
	require.NoError(t, err)
	q := u.Query()
	require.Equal(t, []string{"sq_test_run_x"}, q["catalog"])
	require.Equal(t, []string{Schema}, q["schema"])
	require.Equal(t, []string{"5"}, q["timeout"])

	cfg, err = ParseLocation(testLoc)
	require.NoError(t, err)
	require.False(t, cfg.HasQuery())

	cfg, err = ParseLocation(testLoc + "?")
	require.NoError(t, err)
	require.True(t, cfg.HasQuery())
}

func TestValidateCatalogName(t *testing.T) {
	require.NoError(t, ValidateCatalogName("sq_test_run_ab12cd34_123"))
	require.NoError(t, ValidateCatalogName("sq_test_dev_neil"))
	for _, name := range []string{
		"workspace", "sq_test_", "sq_test_A", "sq_test_a-b", "sq_test_a;drop", "sq_test_a b",
		"sq_test_" + strings.Repeat("a", 101), "",
	} {
		require.Error(t, ValidateCatalogName(name), name)
	}
}

func TestRunCatalogName(t *testing.T) {
	testCases := []struct {
		exe  string
		want string
	}{
		{"/var/folders/x/T/go-build2393949020/b001/a.test", "sq_test_run_ab12cd34_2393949020"},
		{`C:\Users\x\AppData\Local\Temp\go-build777\b001\a.test.exe`, "sq_test_run_ab12cd34_777"},
		{"/tmp/a.test", "sq_test_run_ab12cd34_42"},
	}
	for _, tc := range testCases {
		got := runCatalogName("ab12cd34", tc.exe, 42)
		require.Equal(t, tc.want, got)
		require.NoError(t, ValidateCatalogName(got))
	}

	got := RunCatalogName()
	require.NoError(t, ValidateCatalogName(got))
	require.True(t, strings.HasPrefix(got, "sq_test_run_"+hostHash()+"_"))
}

func TestRedact(t *testing.T) {
	cfg, err := ParseLocation(testLoc)
	require.NoError(t, err)
	require.Equal(t, "a xxxxx b", cfg.Redact("a "+testToken+" b"))

	t.Setenv(EnvVar, testLoc)
	sentinel := errors.New("sentinel")
	wrapped := Redact(errorWrap(sentinel, "failed with "+testToken))
	require.NotContains(t, wrapped.Error(), testToken)
	require.ErrorIs(t, wrapped, sentinel)
	require.Nil(t, Redact(nil))

	t.Setenv(EnvVar, "")
	plain := errors.New("has " + testToken)
	require.Equal(t, plain, Redact(plain))
}

// errorWrap wraps err with msg, for tests.
func errorWrap(err error, msg string) error {
	return &wrappedError{err: err, msg: msg}
}

type wrappedError struct {
	err error
	msg string
}

func (e *wrappedError) Error() string { return e.msg + ": " + e.err.Error() }

func (e *wrappedError) Unwrap() error { return e.err }
