package dbxfixture

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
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
		{name: "bare_fragment", loc: testLoc + "#", wantErr: true},
		{name: "opaque", loc: "databricks:" + testCreds + ":443" + testWH, wantErr: true},
		{name: "malformed_query", loc: testLoc + "?catalog=sq_test_dev_%ZZ", wantErr: true},
		{name: "catalog_empty", loc: testLoc + "?catalog=", wantErr: true},
		{name: "catalog_twice", loc: testLoc + "?catalog=sq_test_dev_a&catalog=sq_test_dev_b", wantErr: true},
		{name: "token_as_catalog", loc: testLoc + "?catalog=" + testToken, wantErr: true},
		{name: "raw_dsn_no_prefix", loc: testCreds + ":443" + testWH, wantErr: true},
		{name: "token_as_user", loc: "databricks://" + testToken + "@" + testHost + ":443" + testWH, wantErr: true},
		{name: "wrong_scheme", loc: "postgres://" + testCreds + ":443" + testWH, wantErr: true},
		{name: "user_not_token", loc: "databricks://bob:" + testToken + "@" + testHost + ":443" + testWH, wantErr: true},
		{name: "empty_token", loc: "databricks://token:@" + testHost + ":443" + testWH, wantErr: true},
		{name: "no_port", loc: "databricks://" + testCreds + testWH, wantErr: true},
		{name: "short_path", loc: "databricks://" + testCreds + ":443/abc123", wantErr: true},
		{name: "cluster_path", loc: "databricks://" + testCreds + ":443/sql/protocolv1/o/1/c1", wantErr: true},
		{name: "catalog_workspace", loc: testLoc + "?catalog=workspace", wantErr: true},
		{name: "catalog_upper", loc: testLoc + "?catalog=SQ_TEST_X", wantErr: true},
		{name: "catalog_run_prefix", loc: testLoc + "?catalog=sq_test_run_mine", wantErr: true},
		{
			name: "catalog_ci_run", loc: testLoc + "?catalog=sq_test_run_gh123_1",
			wantWH: "abc123", wantCatalog: "sq_test_run_gh123_1",
		},
		{name: "not_url", loc: "databricks://" + testCreds + ":443/%zz", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseLocation(tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				for _, verb := range []string{"%v", "%+v", "%s"} {
					require.NotContains(t, fmt.Sprintf(verb, err), testToken, verb)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, testHost, cfg.Host)
			require.Equal(t, testToken, cfg.Token)
			require.Equal(t, tc.wantWH, cfg.WarehouseID)
			require.Equal(t, tc.wantCatalog, cfg.Catalog)
			for _, verb := range []string{"%v", "%+v", "%s", "%#v"} {
				require.NotContains(t, fmt.Sprintf(verb, cfg), testToken, verb)
			}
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
		// An enclosing go-build directory (a GOTMPDIR) is the same for every
		// invocation: the innermost one names the run.
		{"/tmp/go-build123/go-build456/b001/a.test", "sq_test_run_ab12cd34_456"},
		{"/tmp/a.test", "sq_test_run_ab12cd34_p42t1796800000"},
		// go run's layout.
		{"/tmp/go-build99/b001/exe/dbxfixture", "sq_test_run_ab12cd34_99"},
		// A binary in a directory that is merely named go-build<N> (go test
		// -c -o) is not a go test run: every launch would share the name.
		{"/tmp/go-build123/dbxfixture.test", "sq_test_run_ab12cd34_p42t1796800000"},
		{"/tmp/go-build123/sub/dbxfixture.test", "sq_test_run_ab12cd34_p42t1796800000"},
		{"/tmp/go-build123/b001/artifacts/dbxfixture.test", "sq_test_run_ab12cd34_p42t1796800000"},
		{"a.test", "sq_test_run_ab12cd34_p42t1796800000"},
	}
	for _, tc := range testCases {
		got := runCatalogName("ab12cd34", tc.exe, 42, time.Unix(1796800000, 0))
		require.Equal(t, tc.want, got)
		require.NoError(t, ValidateCatalogName(got))
	}

	got := RunCatalogName()
	require.NoError(t, ValidateCatalogName(got))
	require.True(t, strings.HasPrefix(got, "sq_test_run_"+hostHash()+"_"))
}

func TestIsRunCatalog(t *testing.T) {
	testCases := []struct {
		catalog string
		want    bool
	}{
		{catalog: "sq_test_run_1a2b3c4d_123", want: true},
		{catalog: "sq_test_run_gh12345_1", want: true},
		{catalog: "sq_test_dev_alice", want: false},
		{catalog: "sq_test_runner", want: false},
		{catalog: "main", want: false},
		{catalog: "", want: false},
	}
	for _, tc := range testCases {
		t.Run(fmt.Sprintf("%s_%v", tc.catalog, tc.want), func(t *testing.T) {
			require.Equal(t, tc.want, IsRunCatalog(tc.catalog))
		})
	}
}

func TestRedact(t *testing.T) {
	cfg, err := ParseLocation(testLoc)
	require.NoError(t, err)
	require.Equal(t, "a xxxxx b", cfg.Redact("a "+testToken+" b"))

	escaped := "dapi/SECRET+x y:a;b"
	cfg = &Config{Token: escaped}
	userinfo := strings.TrimPrefix(url.UserPassword("u", escaped).String(), "u:")
	require.Equal(t, "a xxxxx b xxxxx c xxxxx d xxxxx",
		cfg.Redact("a "+escaped+" b "+url.PathEscape(escaped)+" c "+url.QueryEscape(escaped)+" d "+userinfo))

	t.Setenv(EnvVar, testLoc)
	sentinel := errors.New("sentinel")
	wrapped := Redact(errorWrap(sentinel, "failed with "+testToken))
	require.NotContains(t, wrapped.Error(), testToken)
	require.ErrorIs(t, wrapped, sentinel)
	require.Nil(t, Redact(nil))

	// The token must not appear under any verb, even when the original
	// error is an errz error, whose %+v prints its cause.
	orig := errz.Wrap(errorWrap(sentinel, "driver said "+testToken), "query failed")
	red := Redact(orig)
	for _, verb := range []string{"%v", "%+v", "%s", "%q"} {
		require.NotContains(t, fmt.Sprintf(verb, red), testToken, verb)
	}
	require.ErrorIs(t, red, sentinel)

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

// TestClientPort checks that the client connects to the location's host
// and port, an IPv6 literal host included.
func TestClientPort(t *testing.T) {
	cfg, err := ParseLocation(testLoc)
	require.NoError(t, err)
	require.Equal(t, "443", cfg.Port)
	require.Equal(t, "https://"+testHost+":443", newClient(cfg, nil).baseURL)

	cfg, err = ParseLocation("databricks://" + testCreds + ":8443" + testWH)
	require.NoError(t, err)
	require.Equal(t, "8443", cfg.Port)
	require.Equal(t, "https://"+testHost+":8443", newClient(cfg, nil).baseURL)

	cfg, err = ParseLocation("databricks://token:" + testToken + "@[::1]:443" + testWH)
	require.NoError(t, err)
	require.Equal(t, "https://[::1]:443", newClient(cfg, nil).baseURL)
}

// TestParseLocation_OSuffix verifies that the encoded ?o= routing suffix,
// which sq add writes into the HTTP path, is stripped from the warehouse ID,
// and kept in the driver DSN.
func TestParseLocation_OSuffix(t *testing.T) {
	cfg, err := ParseLocation(testLoc + "%3Fo%3D7474651956624955?catalog=sq_test_dev_a")
	require.NoError(t, err)
	require.Equal(t, "abc123", cfg.WarehouseID)
	require.Equal(t, "sq_test_dev_a", cfg.Catalog)

	dsn := cfg.DriverDSN("sq_test_run_x", Schema)
	require.True(t, strings.HasPrefix(dsn,
		"token:"+testToken+"@"+testHost+":443/sql/1.0/warehouses/abc123%3Fo%3D7474651956624955?"), dsn)
}
